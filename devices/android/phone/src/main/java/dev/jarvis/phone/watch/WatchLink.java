package dev.jarvis.phone.watch;

import android.annotation.SuppressLint;
import android.content.Context;
import android.content.Intent;
import android.os.Handler;
import android.os.HandlerThread;
import android.os.Looper;
import android.os.SystemClock;
import android.util.Log;

import com.google.android.gms.tasks.Tasks;
import com.google.android.gms.wearable.ChannelClient;
import com.google.android.gms.wearable.Node;
import com.google.android.gms.wearable.Wearable;

import dev.jarvis.phone.PhoneCore;
import dev.jarvis.phone.PhoneService;
import dev.jarvis.shared.AudioBridge;
import dev.jarvis.shared.Hud;

import org.json.JSONException;
import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.DataInputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.TimeUnit;

// The watch as the phone's remote (devices/android/wear). The watch says "start" and "end"; the
// phone runs the conversation as its own button or Android Auto's "Sprechen" do (AudioBridge.talk,
// end) and decides where it is heard, in this order:
//   car      Android Auto is connected: the car's microphone and speakers (the call path)
//   headset  earbuds or a headset on the phone: there (AudioBridge's call path)
//   watch    otherwise the watch's microphone and speaker, streamed over a Data Layer channel
// and tells the watch the conversation's state and words. The protocol (the watch's Phone.java has
// the same paths):
//   /jarvis/start, /jarvis/end  watch -> phone, messages without payload
//   /jarvis/state               phone -> watch, {"state": starting|listening|thinking|speaking|
//                               idle|error, "route", "name", "user", "jarvis", "error"}
//   /jarvis/audio               a channel the phone opens for the route "watch", both ways frames
//                               [type][length, 2 bytes big endian][payload], a few per write:
//                               'O' one Opus packet (16 kHz mono, 20 ms, ~24 kbit/s: OpusCodec),
//                               the watch's microphone or Jarvis' voice; without an Opus encoder
//                               a side sends PCM (16 kHz s16le mono) instead: 'M' its microphone,
//                               'A' his voice; the receiver takes either. 'F' phone -> watch:
//                               interrupted, drop what is queued. 'P' watch -> phone, one byte:
//                               his voice is audible on the watch now (1) or no more (0): the
//                               echo gate follows it (AudioBridge.remotePlaying)
public final class WatchLink implements AudioBridge.Remote {
    static final String START = "/jarvis/start", END = "/jarvis/end", STATE = "/jarvis/state", AUDIO = "/jarvis/audio";
    private static final byte VOICE = 'A', MIC = 'M', OPUS = 'O', FLUSH = 'F', PLAYING = 'P';
    private static final long CORE_WAIT_MS = 6000, START_TIMEOUT_MS = 10000, TEXT_EVERY_MS = 800;
    // his voice: up to 10 Opus packets (200 ms) per write, as a write over the Data Layer on
    // Bluetooth costs much the same for 3 packets as for 10 (01.12.2026); the rest of a phrase goes
    // after TAIL_MS without more voice (its last frame filled with silence)
    private static final int BATCH = 10;
    private static final long TAIL_MS = 60, STATS_MS = 10000;

    @SuppressLint("StaticFieldLeak") // it holds the application's context, which lives as long
    private static WatchLink link;

    public static synchronized WatchLink get(Context ctx) {
        if (link == null) link = new WatchLink(ctx.getApplicationContext());
        return link;
    }

    private final Context ctx;
    private final AudioBridge audio;
    private final Handler main = new Handler(Looper.getMainLooper());

    // node: the watch of this conversation; active: a conversation the watch started runs;
    // began: the core said it is up; endWanted: "end" came before the conversation was up
    private volatile String node, route = "", name = "";
    private volatile boolean active, began, endWanted;
    private volatile int session;
    private volatile long startedAt; // the watch's start, for the log's timings
    private final Object channelLock = new Object();
    private ChannelClient.Channel channel;
    private volatile OutputStream out;

    // his voice to the watch: the encoder, the frame being filled and the packets not yet written,
    // all under voiceLock; the thread voice ends phrases and releases old encoders on
    private final Object voiceLock = new Object();
    private final Handler voiceThread;
    private OpusCodec voiceEnc;
    private final short[] voiceFrame = new short[OpusCodec.FRAME];
    private int voiceFill, voicePending, voiceSession;
    private final ByteArrayOutputStream voiceOut = new ByteArrayOutputStream(BATCH * 120);
    private final Runnable voiceTail = this::tail;

    private WatchLink(Context ctx) {
        this.ctx = ctx;
        audio = PhoneCore.audio(ctx);
        audio.onConversationEnd = () -> main.post(() -> finished("idle", ""));
        HandlerThread t = new HandlerThread("jarvis-watch-voice");
        t.start();
        voiceThread = new Handler(t.getLooper());
    }

    void message(String path, String from) {
        if (START.equals(path)) start(from);
        else if (END.equals(path)) main.post(this::end);
    }

    // start: on the listener's thread, which may wait for the Data Layer and the core.
    private synchronized void start(String from) {
        startedAt = SystemClock.uptimeMillis();
        if (!PhoneService.running()) {
            try {
                ctx.startForegroundService(new Intent(ctx, PhoneService.class));
            } catch (Exception e) {
                // Android lets a service in the background start no foreground service
                Log.w(Hud.TAG, "watch: the service cannot start from the background: " + e);
                send(from, state("error", "", "", "app"));
                return;
            }
        }
        for (long until = SystemClock.uptimeMillis() + CORE_WAIT_MS; !audio.connected() && SystemClock.uptimeMillis() < until; ) {
            SystemClock.sleep(100);
        }
        if (!audio.connected()) {
            Log.w(Hud.TAG, "watch: the core is not connected");
            send(from, state("error", "", "", "core"));
            return;
        }
        if (active) close();
        node = from;
        int s;
        synchronized (channelLock) {
            s = ++session;
        }
        active = true;
        began = false;
        endWanted = false;
        route = audio.inCar() ? "car" : audio.headsetBesides(watchNames()) ? "headset" : "watch";
        Log.i(Hud.TAG, "watch: a conversation, heard " + (route.equals("car") ? "in the car"
                : route.equals("headset") ? "on the headset" : "on the watch"));
        send(from, state("starting", "", "", ""));
        if (route.equals("watch")) {
            if (!openChannel(from)) {
                main.post(() -> finished("error", "watch"));
                return;
            }
            audio.setRemote(this);
        }
        if (audio.inConversation()) began = true; // one runs already (the phone's button): it moves
        else audio.talk();
        main.postDelayed(() -> {
            if (session == s && active && !began && !audio.inConversation()) finished("error", "core");
        }, START_TIMEOUT_MS);
    }

    // end: the watch ends the conversation (a tap on it again).
    private void end() {
        if (!active) {
            send(node, state("idle", "", "", ""));
            return;
        }
        if (audio.inConversation()) {
            audio.end();
        } else if (began) {
            finished("idle", "");
        } else {
            endWanted = true; // still starting: ended once it is up
        }
    }

    private void finished(String state, String error) {
        if (!active) return;
        active = false;
        audio.setRemote(null);
        close();
        send(node, state(state, "", "", error));
        Log.i(Hud.TAG, "watch: the conversation is over");
    }

    // status: Jarvis' state and words (the core's status card, PhoneService) to the watch while
    // its conversation runs: each change of state, the words at most every TEXT_EVERY_MS.
    private String lastState = "", lastUser = "", lastJarvis = "";
    private long lastSent;
    private boolean pending;

    public void status(JSONObject card) {
        if (!active) return;
        String s = card.optString("state", "idle");
        name = card.optString("name", name);
        if (!"idle".equals(s) || audio.inConversation()) began = true;
        if (endWanted && audio.inConversation()) {
            endWanted = false;
            audio.end();
        }
        String user = card.optString("user", ""), jarvis = card.optString("jarvis", "");
        if (s.equals(lastState) && user.equals(lastUser) && jarvis.equals(lastJarvis)) return;
        boolean newState = !s.equals(lastState);
        lastState = s;
        lastUser = user;
        lastJarvis = jarvis;
        long now = SystemClock.uptimeMillis();
        if (newState || now - lastSent >= TEXT_EVERY_MS) {
            sendStatus();
        } else if (!pending) {
            pending = true;
            main.postDelayed(this::sendStatus, TEXT_EVERY_MS - (now - lastSent));
        }
    }

    private void sendStatus() {
        pending = false;
        if (!active) return;
        lastSent = SystemClock.uptimeMillis();
        send(node, state(lastState, lastUser, lastJarvis, ""));
    }

    private JSONObject state(String state, String user, String jarvis, String error) {
        JSONObject j = new JSONObject();
        try {
            j.put("state", state);
            j.put("route", route);
            j.put("name", name);
            j.put("user", user);
            j.put("jarvis", jarvis);
            if (!error.isEmpty()) j.put("error", error);
        } catch (JSONException ignored) {
        }
        return j;
    }

    private void send(String to, JSONObject state) {
        if (to == null) return;
        Wearable.getMessageClient(ctx).sendMessage(to, STATE, state.toString().getBytes(StandardCharsets.UTF_8))
                .addOnFailureListener(e -> Log.w(Hud.TAG, "watch: state not sent: " + e));
    }

    // watchNames: the connected watches' names: a watch may offer itself to the phone as a
    // Bluetooth headset for calls, which is not the user's headset.
    private List<String> watchNames() {
        List<String> names = new ArrayList<>();
        try {
            for (Node n : Tasks.await(Wearable.getNodeClient(ctx).getConnectedNodes(), 3, TimeUnit.SECONDS)) {
                names.add(n.getDisplayName());
            }
        } catch (Exception e) {
            Log.w(Hud.TAG, "watch: nodes: " + e);
        }
        return names;
    }

    // --- The route "watch": its microphone and speaker over a channel ---------------------------

    private boolean openChannel(String to) {
        ChannelClient cc = Wearable.getChannelClient(ctx);
        try {
            ChannelClient.Channel ch = Tasks.await(cc.openChannel(to, AUDIO), 5, TimeUnit.SECONDS);
            OutputStream o = Tasks.await(cc.getOutputStream(ch), 5, TimeUnit.SECONDS);
            InputStream in = Tasks.await(cc.getInputStream(ch), 5, TimeUnit.SECONDS);
            OpusCodec enc = OpusCodec.encoder();
            Log.i(Hud.TAG, "watch: audio channel open " + (SystemClock.uptimeMillis() - startedAt)
                    + " ms after the start; his voice to the watch as " + (enc != null ? "Opus, " + OpusCodec.BITRATE / 1000
                    + " kbit/s (" + enc.name() + ")" : "PCM: no Opus encoder on this phone"));
            synchronized (voiceLock) {
                if (voiceEnc != null) voiceEnc.release();
                voiceEnc = enc;
                voiceSession = session;
                voiceFill = 0;
                voicePending = 0;
                voiceOut.reset();
            }
            int s;
            synchronized (channelLock) {
                channel = ch;
                out = o;
                s = session;
            }
            Thread t = new Thread(() -> listen(in, s), "jarvis-watch-mic");
            t.setDaemon(true);
            t.start();
            return true;
        } catch (Exception e) {
            Log.w(Hud.TAG, "watch: no audio channel: " + e);
            return false;
        }
    }

    // listen: the watch's microphone into the core: its frames (Opus packets or PCM) as chunks of
    // AudioBridge.frameSamples() samples.
    private void listen(InputStream in, int s) {
        int samples = AudioBridge.frameSamples();
        byte[] b = new byte[65535];
        short[] chunk = new short[samples];
        int fill = 0, packets = 0, peak = 0, gated = 0, chunks = 0;
        long got = 0, statsAt = 0;
        OpusCodec dec = null;
        boolean told = false, first = true;
        try (DataInputStream d = new DataInputStream(in)) {
            while (session == s) {
                int type = d.readUnsignedByte(), n = d.readUnsignedShort();
                d.readFully(b, 0, n);
                short[] pcm;
                if (first && (type == OPUS || type == MIC)) {
                    first = false;
                    Log.i(Hud.TAG, "watch: its first microphone audio " + (SystemClock.uptimeMillis() - startedAt)
                            + " ms after the start");
                }
                if (type == OPUS) {
                    if (dec == null) {
                        dec = OpusCodec.decoder();
                        if (dec == null) {
                            Log.w(Hud.TAG, "watch: no Opus decoder on this phone: its microphone is lost");
                            continue;
                        }
                        Log.i(Hud.TAG, "watch: its microphone as Opus (" + dec.name() + ")");
                    }
                    pcm = dec.decode(b, 0, n);
                } else if (type == PLAYING) {
                    if (n >= 1) audio.remotePlaying(b[0] != 0);
                    continue;
                } else if (type == MIC) {
                    if (!told) Log.i(Hud.TAG, "watch: its microphone as PCM");
                    told = true;
                    pcm = new short[n / 2];
                    for (int i = 0; i < pcm.length; i++) pcm[i] = (short) ((b[2 * i] & 0xff) | (b[2 * i + 1] << 8));
                } else {
                    continue;
                }
                long now = SystemClock.uptimeMillis();
                if (statsAt == 0) statsAt = now;
                packets++;
                got += pcm.length;
                for (short v : pcm) peak = Math.max(peak, Math.abs(v));
                if (now - statsAt >= STATS_MS) {
                    Log.i(Hud.TAG, String.format(java.util.Locale.ROOT, "watch: microphone link: %d packets, %.1f s of audio "
                            + "in %.1f s, peak %.2f, %d of %d chunks gated (his voice on the watch: %s)", packets,
                            got / (double) OpusCodec.RATE, (now - statsAt) / 1000.0, peak / 32768.0, gated, chunks,
                            audio.remoteIsPlaying()));
                    statsAt = now;
                    packets = 0;
                    got = 0;
                    peak = 0;
                    gated = 0;
                    chunks = 0;
                }
                for (short v : pcm) {
                    chunk[fill++] = v;
                    if (fill == samples) {
                        chunks++;
                        if (audio.gateShut()) gated++;
                        audio.heardRemote(chunk);
                        chunk = new short[samples];
                        fill = 0;
                    }
                }
            }
        } catch (IOException e) {
            if (session == s && active) {
                Log.i(Hud.TAG, "watch: its microphone ended: " + e);
                main.post(this::end); // the watch went away (closed, out of reach)
            }
        } finally {
            if (dec != null) {
                if (dec.lost() > 0) Log.w(Hud.TAG, "watch: the decoder lost " + dec.lost() + " microphone packets");
                dec.release();
            }
        }
    }

    // voice: his voice, often faster than real time; the watch's AudioTrack paces the channel, and
    // a blocked write holds the core's playback here, so the echo gate's timing stays near the
    // watch's. Encoded in 20 ms frames, written BATCH packets at a time.
    @Override
    public void voice(short[] pcm, int n) {
        synchronized (voiceLock) {
            if (voiceEnc == null) {
                byte[] f = new byte[3 + 2 * n];
                f[0] = VOICE;
                f[1] = (byte) (2 * n >> 8);
                f[2] = (byte) (2 * n);
                for (int i = 0; i < n; i++) {
                    f[3 + 2 * i] = (byte) pcm[i];
                    f[4 + 2 * i] = (byte) (pcm[i] >> 8);
                }
                write(f);
                return;
            }
            for (int i = 0; i < n; i++) {
                voiceFrame[voiceFill++] = pcm[i];
                if (voiceFill == voiceFrame.length) encodeFrame();
            }
            if (voicePending >= BATCH) writeVoice();
            voiceThread.removeCallbacks(voiceTail);
            voiceThread.postDelayed(voiceTail, TAIL_MS);
        }
    }

    // tail: no more voice for TAIL_MS: the phrase's last frame and packets go now.
    private void tail() {
        synchronized (voiceLock) {
            if (voiceEnc == null) return;
            if (voiceFill > 0) {
                java.util.Arrays.fill(voiceFrame, voiceFill, voiceFrame.length, (short) 0);
                encodeFrame();
            }
            writeVoice();
        }
    }

    private void encodeFrame() {
        voiceFill = 0;
        try {
            for (byte[] p : voiceEnc.encode(voiceFrame)) {
                voiceOut.write(OPUS);
                voiceOut.write(p.length >> 8);
                voiceOut.write(p.length);
                voiceOut.write(p, 0, p.length);
                voicePending++;
            }
        } catch (RuntimeException e) {
            Log.w(Hud.TAG, "watch: Opus encoder failed, PCM from now on: " + e);
            voiceEnc.release();
            voiceEnc = null;
        }
    }

    private void writeVoice() {
        if (voicePending == 0) return;
        byte[] f = voiceOut.toByteArray();
        voiceOut.reset();
        voicePending = 0;
        write(f);
    }

    @Override
    public void flush() {
        synchronized (voiceLock) {
            voiceThread.removeCallbacks(voiceTail);
            voiceFill = 0;
            voicePending = 0;
            voiceOut.reset();
            write(new byte[]{FLUSH, 0, 0});
        }
    }

    // the voice link's write times since the last stats line (under the stream's lock)
    private int writes;
    private long writeMs, writeMax, statsAt;

    private void write(byte[] f) {
        OutputStream o = out;
        if (o == null) return;
        try {
            synchronized (o) {
                long t = SystemClock.uptimeMillis();
                o.write(f);
                o.flush();
                long now = SystemClock.uptimeMillis(), took = now - t;
                writes++;
                writeMs += took;
                writeMax = Math.max(writeMax, took);
                if (now - statsAt >= STATS_MS) {
                    if (statsAt > 0) Log.i(Hud.TAG, "watch: voice link: " + writes + " writes in "
                            + (now - statsAt) / 1000 + " s, " + writeMs / writes + " ms each, at most " + writeMax + " ms");
                    statsAt = now;
                    writes = 0;
                    writeMs = 0;
                    writeMax = 0;
                }
            }
        } catch (IOException e) {
            Log.w(Hud.TAG, "watch: voice not sent: " + e);
            out = null;
        }
    }

    // close: the channel goes, its threads end (the main thread calls it too: start, waiting for
    // the Data Layer, holds the link's own lock, so the channel has one of its own).
    private void close() {
        OutputStream o;
        ChannelClient.Channel ch;
        int closed;
        synchronized (channelLock) {
            closed = ++session;
            o = out;
            out = null;
            ch = channel;
            channel = null;
        }
        if (o != null) {
            try {
                o.close();
            } catch (IOException ignored) {
            }
        }
        if (ch != null) Wearable.getChannelClient(ctx).close(ch);
        // the encoder goes on the voice thread: a write blocked under voiceLock ends with the
        // stream closed above, and the main thread does not wait for it; a newer session's
        // encoder (opened meanwhile) stays
        voiceThread.post(() -> {
            synchronized (voiceLock) {
                if (voiceSession > closed) return;
                voiceThread.removeCallbacks(voiceTail);
                if (voiceEnc != null) voiceEnc.release();
                voiceEnc = null;
                voiceFill = 0;
                voicePending = 0;
                voiceOut.reset();
            }
        });
    }
}
