package dev.jarvis.wear;

import android.annotation.SuppressLint;
import android.content.Context;
import android.media.AudioAttributes;
import android.media.AudioFormat;
import android.media.AudioManager;
import android.media.AudioRecord;
import android.media.AudioTrack;
import android.media.MediaRecorder;
import android.os.SystemClock;
import android.util.Log;

import com.google.android.gms.tasks.Tasks;
import com.google.android.gms.wearable.ChannelClient;
import com.google.android.gms.wearable.Wearable;

import java.io.ByteArrayOutputStream;
import java.io.DataInputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.util.concurrent.ArrayBlockingQueue;
import java.util.concurrent.TimeUnit;

// The conversation heard on the watch: its microphone to the phone's core and Jarvis' voice from
// it, over the channel the phone opened (Phone.AUDIO; the format: phone watch/WatchLink.java).
// The watch's own echo cancellation (the call path: VOICE_COMMUNICATION, communication mode)
// and the phone's echo gate keep him from hearing himself. Both ways Opus (OpusCodec), PCM where
// the device has no Opus encoder; the receiver takes either.
final class WatchAudio {
    private static final int RATE = OpusCodec.RATE, FRAME = OpusCodec.FRAME; // 20 ms
    private static final int VOICE = 'A', MIC = 'M', OPUS = 'O', FLUSH = 'F';
    // the microphone's queue to the channel: 10 frames (200 ms); a link that falls behind loses
    // the oldest, so the phone never hears the user late. At most 3 frames go in one write.
    private static final int MIC_QUEUE = 10, BATCH = 3;
    private static final long STATS_MS = 10000;

    // level: the loudness heard or spoken now (0..1): the avatar pulses with it
    static volatile float level;

    private final Context ctx;
    private final ChannelClient.Channel channel;
    private final AudioManager am;
    private volatile boolean running = true;
    private volatile InputStream in;
    private volatile OutputStream out;
    private final Runnable ended;
    private final ArrayBlockingQueue<byte[]> mic = new ArrayBlockingQueue<>(MIC_QUEUE);
    private volatile int dropped, maxDepth; // since the last stats line
    private int droppedAll;

    WatchAudio(Context ctx, ChannelClient.Channel channel, Runnable ended) {
        this.ctx = ctx.getApplicationContext();
        this.channel = channel;
        this.ended = ended;
        am = this.ctx.getSystemService(AudioManager.class);
        Thread t = new Thread(this::run, "jarvis-watch-audio");
        t.setDaemon(true);
        t.start();
    }

    void stop() {
        running = false;
        close(in);
        close(out);
        Wearable.getChannelClient(ctx).close(channel);
    }

    private static void close(java.io.Closeable c) {
        if (c == null) return;
        try {
            c.close();
        } catch (IOException ignored) {
        }
    }

    private void run() {
        ChannelClient cc = Wearable.getChannelClient(ctx);
        try {
            in = Tasks.await(cc.getInputStream(channel), 5, TimeUnit.SECONDS);
            out = Tasks.await(cc.getOutputStream(channel), 5, TimeUnit.SECONDS);
        } catch (Exception e) {
            Log.w(Phone.TAG, "audio channel: " + e);
            finish();
            return;
        }
        am.setMode(AudioManager.MODE_IN_COMMUNICATION);
        Thread rec = new Thread(this::record, "jarvis-watch-mic");
        rec.setDaemon(true);
        rec.start();
        Thread send = new Thread(this::send, "jarvis-watch-send");
        send.setDaemon(true);
        send.start();
        try {
            play();
        } finally {
            running = false;
            am.setMode(AudioManager.MODE_NORMAL);
            finish();
        }
    }

    private void finish() {
        if (ended != null) ended.run();
    }

    private static byte[] frame(int type, byte[] payload, int n) {
        byte[] f = new byte[3 + n];
        f[0] = (byte) type;
        f[1] = (byte) (n >> 8);
        f[2] = (byte) n;
        System.arraycopy(payload, 0, f, 3, n);
        return f;
    }

    // record: the microphone into the queue, 20 ms frames of 16 kHz mono as Opus packets (or
    // s16le PCM without an encoder).
    @SuppressLint("MissingPermission") // the activity asks for it; refused, the recorder fails here
    private void record() {
        AudioRecord r = null;
        OpusCodec enc = OpusCodec.encoder();
        Log.i(Phone.TAG, "microphone to the phone as " + (enc != null ? "Opus, " + OpusCodec.BITRATE / 1000
                + " kbit/s (" + enc.name() + ")" : "PCM: no Opus encoder on this watch"));
        try {
            int min = AudioRecord.getMinBufferSize(RATE, AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT);
            r = new AudioRecord(MediaRecorder.AudioSource.VOICE_COMMUNICATION, RATE, AudioFormat.CHANNEL_IN_MONO,
                    AudioFormat.ENCODING_PCM_16BIT, Math.max(min, RATE));
            r.startRecording();
            Log.i(Phone.TAG, "microphone open for the phone");
            short[] pcm = new short[FRAME];
            byte[] b = new byte[FRAME * 2];
            boolean burst = false; // dropping now: logged once per burst
            while (running) {
                int n = 0;
                while (n < FRAME && running) {
                    int got = r.read(pcm, n, FRAME - n);
                    if (got < 0) throw new IllegalStateException("read " + got);
                    n += got;
                }
                int peak = 0;
                for (int i = 0; i < FRAME; i++) peak = Math.max(peak, Math.abs(pcm[i]));
                level = Math.max(level * 0.6f, Math.min(1f, peak / 20000f));
                if (enc != null) {
                    try {
                        for (byte[] p : enc.encode(pcm)) burst = queue(frame(OPUS, p, p.length), burst);
                        continue;
                    } catch (RuntimeException e) {
                        Log.w(Phone.TAG, "Opus encoder failed, PCM from now on: " + e);
                        enc.release();
                        enc = null;
                    }
                }
                for (int i = 0; i < FRAME; i++) {
                    b[2 * i] = (byte) pcm[i];
                    b[2 * i + 1] = (byte) (pcm[i] >> 8);
                }
                burst = queue(frame(MIC, b, b.length), burst);
            }
        } catch (Exception e) {
            if (running) Log.w(Phone.TAG, "microphone: " + e);
        } finally {
            if (r != null) r.release();
            if (enc != null) enc.release();
            if (running) stop(); // without the microphone the conversation cannot go on
        }
    }

    // queue: a frame for the sender; with the queue full the oldest goes. Returns whether it
    // dropped, so a burst of drops is logged once.
    private boolean queue(byte[] f, boolean burst) {
        boolean drop = false;
        while (!mic.offer(f)) {
            if (mic.poll() != null) {
                drop = true;
                dropped++;
            }
        }
        maxDepth = Math.max(maxDepth, mic.size());
        if (drop && !burst) Log.w(Phone.TAG, "the link falls behind: the oldest microphone audio dropped");
        return drop;
    }

    // send: the queued frames into the channel, two or three per write: one frame is waited for
    // up to 25 ms to go with the first (fewer, larger writes; the queue's cap bounds the delay).
    private void send() {
        ByteArrayOutputStream batch = new ByteArrayOutputStream(BATCH * 120);
        long statsAt = SystemClock.uptimeMillis();
        try {
            while (running) {
                byte[] f = mic.poll(200, TimeUnit.MILLISECONDS);
                long now = SystemClock.uptimeMillis();
                if (now - statsAt >= STATS_MS) {
                    statsAt = now;
                    droppedAll += dropped;
                    Log.i(Phone.TAG, "microphone link: queue " + mic.size() + "/" + MIC_QUEUE + " (at most "
                            + maxDepth + "), dropped " + dropped + " frames in 10 s, " + droppedAll + " in all");
                    dropped = 0;
                    maxDepth = 0;
                }
                if (f == null) continue;
                batch.reset();
                batch.write(f);
                int k = 1;
                if (mic.isEmpty()) {
                    byte[] g = mic.poll(25, TimeUnit.MILLISECONDS);
                    if (g != null) {
                        batch.write(g);
                        k++;
                    }
                }
                for (byte[] g; k < BATCH && (g = mic.poll()) != null; k++) batch.write(g);
                OutputStream o = out;
                if (o == null) break;
                batch.writeTo(o);
                o.flush();
            }
        } catch (InterruptedException ignored) {
        } catch (IOException e) {
            if (running) {
                Log.w(Phone.TAG, "microphone to the phone: " + e);
                stop();
            }
        }
    }

    // play: Jarvis' voice from the phone, frames [type][length][payload]: Opus packets or PCM.
    // Nothing is dropped here: speech the watch is behind on is still played (the AudioTrack's
    // writes pace the channel); only an interruption (FLUSH) drops what is queued.
    private void play() {
        int min = AudioTrack.getMinBufferSize(RATE, AudioFormat.CHANNEL_OUT_MONO, AudioFormat.ENCODING_PCM_16BIT);
        AudioTrack track = new AudioTrack.Builder()
                .setAudioAttributes(new AudioAttributes.Builder().setUsage(AudioAttributes.USAGE_VOICE_COMMUNICATION)
                        .setContentType(AudioAttributes.CONTENT_TYPE_SPEECH).build())
                .setAudioFormat(new AudioFormat.Builder().setSampleRate(RATE).setChannelMask(AudioFormat.CHANNEL_OUT_MONO)
                        .setEncoding(AudioFormat.ENCODING_PCM_16BIT).build())
                .setBufferSizeInBytes(Math.max(min * 2, RATE / 2)) // ~250 ms
                .setTransferMode(AudioTrack.MODE_STREAM)
                .build();
        track.play();
        byte[] buf = new byte[65535];
        OpusCodec dec = null;
        boolean told = false;
        try (DataInputStream d = new DataInputStream(in)) {
            while (running) {
                int type = d.readUnsignedByte(), n = d.readUnsignedShort();
                d.readFully(buf, 0, n);
                if (type == OPUS) {
                    if (dec == null) {
                        dec = OpusCodec.decoder();
                        if (dec == null) {
                            Log.w(Phone.TAG, "no Opus decoder on this watch: his voice cannot be played");
                            continue;
                        }
                        Log.i(Phone.TAG, "his voice from the phone as Opus (" + dec.name() + ")");
                    }
                    short[] pcm = dec.decode(buf, 0, n);
                    track.write(pcm, 0, pcm.length);
                    int peak = 0;
                    for (short s : pcm) peak = Math.max(peak, Math.abs(s));
                    level = Math.max(level * 0.6f, Math.min(1f, peak / 20000f));
                } else if (type == VOICE) {
                    if (!told) Log.i(Phone.TAG, "his voice from the phone as PCM");
                    told = true;
                    track.write(buf, 0, n & ~1);
                    int peak = 0;
                    for (int i = 0; i + 1 < n; i += 2) peak = Math.max(peak, Math.abs((short) ((buf[i] & 0xff) | (buf[i + 1] << 8))));
                    level = Math.max(level * 0.6f, Math.min(1f, peak / 20000f));
                } else if (type == FLUSH) {
                    track.pause();
                    track.flush();
                    track.play();
                }
            }
        } catch (IOException e) {
            if (running) Log.i(Phone.TAG, "the phone closed the audio: " + e);
        } finally {
            track.pause();
            track.flush();
            track.release();
            if (dec != null) dec.release();
        }
    }
}
