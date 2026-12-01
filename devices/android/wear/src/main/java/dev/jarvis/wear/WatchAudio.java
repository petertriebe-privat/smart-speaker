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
import java.util.ArrayDeque;
import java.util.concurrent.ArrayBlockingQueue;
import java.util.concurrent.TimeUnit;

// The conversation heard on the watch: its microphone to the phone's core and Jarvis' voice from
// it, over the channel the phone opened (Phone.AUDIO; the format: phone watch/WatchLink.java).
// The watch's own echo cancellation (the call path: VOICE_COMMUNICATION, communication mode)
// and the phone's echo gate keep him from hearing himself. Both ways Opus (OpusCodec), PCM where
// the device has no Opus encoder; the receiver takes either.
final class WatchAudio {
    private static final int RATE = OpusCodec.RATE, FRAME = OpusCodec.FRAME; // 20 ms
    private static final int VOICE = 'A', MIC = 'M', OPUS = 'O', FLUSH = 'F', PLAYING = 'P';
    // The microphone's queue to the channel: 25 frames (500 ms); a link that falls behind loses the
    // oldest, so the phone never hears the user late. A write over the Data Layer costs much the
    // same for 3 frames as for 8 on Bluetooth: with 2-3 frames per write the link fell behind both
    // ways (01.12.2026), so a write gathers GATHER_MS of frames (up to BATCH of a backlog).
    private static final int MIC_QUEUE = 25, BATCH = 8;
    private static final long GATHER_MS = 100, STATS_MS = 10000;
    // His voice: played once PREBUFFER samples (300 ms) are here or the phrase has ended (no packet
    // for PHRASE_END_MS); run dry, it waits for PREBUFFER again: the link's gaps pause his speech
    // between words instead of cutting every syllable.
    private static final int PREBUFFER = RATE * 3 / 10;
    private static final long PHRASE_END_MS = 150;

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
    private int droppedAll, writes;
    private volatile int encLost; // frames the encoder could not take, in all
    private long writeMs, writeMax;
    private final Object outLock = new Object();
    private final long openedAt = SystemClock.uptimeMillis();
    // his voice between the channel's reader and the speaker's thread, all under itself
    private final ArrayDeque<short[]> voice = new ArrayDeque<>();
    private int voiceQueued;
    private long voiceAt;
    private boolean voiceFlush;

    // Made ready at the tap (prepare), while the phone starts the conversation: the codecs and the
    // call mode took the watch up to 6 s after the channel had opened (01.12.2026), so the user
    // spoke into a microphone not yet open.
    private static OpusCodec readyEnc, readyDec;
    private static boolean commMode;

    static void prepare(Context ctx) {
        AudioManager am = ctx.getApplicationContext().getSystemService(AudioManager.class);
        Thread t = new Thread(() -> {
            long t0 = SystemClock.uptimeMillis();
            setComm(am, true);
            long t1 = SystemClock.uptimeMillis();
            OpusCodec e = OpusCodec.encoder(), d = OpusCodec.decoder();
            synchronized (WatchAudio.class) {
                if (readyEnc != null) readyEnc.release();
                if (readyDec != null) readyDec.release();
                readyEnc = e;
                readyDec = d;
            }
            Log.i(Phone.TAG, "prepared: call mode in " + (t1 - t0) + " ms, codecs in "
                    + (SystemClock.uptimeMillis() - t1) + " ms");
        }, "jarvis-watch-prepare");
        t.setDaemon(true);
        t.start();
    }

    // setComm: the call mode (the watch's echo cancellation) on or off, once.
    private static synchronized void setComm(AudioManager am, boolean on) {
        if (commMode == on) return;
        commMode = on;
        am.setMode(on ? AudioManager.MODE_IN_COMMUNICATION : AudioManager.MODE_NORMAL);
    }

    // released: called when no conversation follows the tap (an error, the end).
    static void unprepare(Context ctx) {
        synchronized (WatchAudio.class) {
            if (readyEnc != null) readyEnc.release();
            if (readyDec != null) readyDec.release();
            readyEnc = null;
            readyDec = null;
        }
        setComm(ctx.getApplicationContext().getSystemService(AudioManager.class), false);
    }

    private static synchronized OpusCodec takeEncoder() {
        OpusCodec c = readyEnc;
        readyEnc = null;
        return c != null ? c : OpusCodec.encoder();
    }

    private static synchronized OpusCodec takeDecoder() {
        OpusCodec c = readyDec;
        readyDec = null;
        return c != null ? c : OpusCodec.decoder();
    }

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
        Log.i(Phone.TAG, "audio channel ready after " + (SystemClock.uptimeMillis() - openedAt) + " ms");
        long t0 = SystemClock.uptimeMillis();
        setComm(am, true);
        long took = SystemClock.uptimeMillis() - t0;
        if (took > 100) Log.i(Phone.TAG, "call mode took " + took + " ms");
        Thread rec = new Thread(this::record, "jarvis-watch-mic");
        rec.setDaemon(true);
        rec.start();
        Thread send = new Thread(this::send, "jarvis-watch-send");
        send.setDaemon(true);
        send.start();
        Thread spk = new Thread(this::speaker, "jarvis-watch-speaker");
        spk.setDaemon(true);
        spk.start();
        try {
            receive();
        } finally {
            running = false;
            synchronized (voice) {
                voice.notifyAll();
            }
            setComm(am, false);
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
        OpusCodec enc = takeEncoder();
        Log.i(Phone.TAG, "microphone to the phone as " + (enc != null ? "Opus, " + OpusCodec.BITRATE / 1000
                + " kbit/s (" + enc.name() + ")" : "PCM: no Opus encoder on this watch"));
        try {
            int min = AudioRecord.getMinBufferSize(RATE, AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT);
            r = new AudioRecord(MediaRecorder.AudioSource.VOICE_COMMUNICATION, RATE, AudioFormat.CHANNEL_IN_MONO,
                    AudioFormat.ENCODING_PCM_16BIT, Math.max(min, RATE));
            r.startRecording();
            Log.i(Phone.TAG, "microphone open for the phone after " + (SystemClock.uptimeMillis() - openedAt) + " ms");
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
                        encLost = enc.lost();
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

    // send: the queued frames into the channel, GATHER_MS of them per write (up to BATCH when
    // behind); the write times go into the stats line, the measure of the link.
    private void send() {
        ByteArrayOutputStream batch = new ByteArrayOutputStream(BATCH * 120);
        long statsAt = SystemClock.uptimeMillis();
        boolean first = true;
        try {
            while (running) {
                byte[] f = mic.poll(200, TimeUnit.MILLISECONDS);
                long now = SystemClock.uptimeMillis();
                if (now - statsAt >= STATS_MS) {
                    statsAt = now;
                    droppedAll += dropped;
                    Log.i(Phone.TAG, "microphone link: queue " + mic.size() + "/" + MIC_QUEUE + " (at most "
                            + maxDepth + "), dropped " + dropped + " frames in 10 s, " + droppedAll + " in all; "
                            + writes + " writes, " + (writes > 0 ? writeMs / writes : 0) + " ms each, at most "
                            + writeMax + " ms; the encoder lost " + encLost + " frames in all");
                    dropped = 0;
                    maxDepth = 0;
                    writes = 0;
                    writeMs = 0;
                    writeMax = 0;
                }
                if (f == null) continue;
                batch.reset();
                batch.write(f);
                int k = 1;
                for (long until = now + GATHER_MS; k < BATCH; k++) {
                    long left = until - SystemClock.uptimeMillis();
                    byte[] g = left > 0 ? mic.poll(left, TimeUnit.MILLISECONDS) : mic.poll();
                    if (g == null) break;
                    batch.write(g);
                }
                long t = SystemClock.uptimeMillis();
                if (!write(batch.toByteArray())) break;
                long took = SystemClock.uptimeMillis() - t;
                writes++;
                writeMs += took;
                writeMax = Math.max(writeMax, took);
                if (first) {
                    first = false;
                    Log.i(Phone.TAG, "first microphone audio sent after " + (SystemClock.uptimeMillis() - openedAt) + " ms");
                }
            }
        } catch (InterruptedException ignored) {
        } catch (IOException e) {
            if (running) {
                Log.w(Phone.TAG, "microphone to the phone: " + e);
                stop();
            }
        }
    }

    // write: frames to the phone (the microphone's sender and the speaker's state share the
    // stream); false once it is closed.
    private boolean write(byte[] f) throws IOException {
        OutputStream o = out;
        if (o == null) return false;
        synchronized (outLock) {
            o.write(f);
            o.flush();
        }
        return true;
    }

    // playing: tells the phone whether his voice is audible on the watch now: its echo gate
    // follows the watch's speaker, not what the phone has sent.
    private void playing(boolean on) {
        try {
            write(new byte[]{(byte) PLAYING, 0, 1, (byte) (on ? 1 : 0)});
        } catch (IOException e) {
            if (running) Log.w(Phone.TAG, "playing state not sent: " + e);
        }
    }

    // receive: Jarvis' voice from the phone, frames [type][length][payload]: Opus packets or
    // PCM, decoded into the speaker's queue. Nothing is dropped here: speech the watch is behind
    // on is still played; only an interruption (FLUSH) drops what is queued.
    private void receive() {
        byte[] buf = new byte[65535];
        OpusCodec dec = null;
        boolean told = false, first = true;
        try (DataInputStream d = new DataInputStream(in)) {
            while (running) {
                int type = d.readUnsignedByte(), n = d.readUnsignedShort();
                d.readFully(buf, 0, n);
                short[] pcm;
                if (type == OPUS) {
                    if (dec == null) {
                        dec = takeDecoder();
                        if (dec == null) {
                            Log.w(Phone.TAG, "no Opus decoder on this watch: his voice cannot be played");
                            continue;
                        }
                        Log.i(Phone.TAG, "his voice from the phone as Opus (" + dec.name() + ")");
                    }
                    pcm = dec.decode(buf, 0, n);
                } else if (type == VOICE) {
                    if (!told) Log.i(Phone.TAG, "his voice from the phone as PCM");
                    told = true;
                    pcm = new short[n / 2];
                    for (int i = 0; i < pcm.length; i++) pcm[i] = (short) ((buf[2 * i] & 0xff) | (buf[2 * i + 1] << 8));
                } else if (type == FLUSH) {
                    synchronized (voice) {
                        voice.clear();
                        voiceQueued = 0;
                        voiceFlush = true;
                        voice.notifyAll();
                    }
                    continue;
                } else {
                    continue;
                }
                if (pcm.length == 0) continue;
                if (first) {
                    first = false;
                    Log.i(Phone.TAG, "his first voice after " + (SystemClock.uptimeMillis() - openedAt) + " ms");
                }
                synchronized (voice) {
                    voice.add(pcm);
                    voiceQueued += pcm.length;
                    voiceAt = SystemClock.uptimeMillis();
                    voice.notifyAll();
                }
            }
        } catch (IOException e) {
            if (running) Log.i(Phone.TAG, "the phone closed the audio: " + e);
        } finally {
            if (dec != null) {
                if (dec.lost() > 0) Log.w(Phone.TAG, "the decoder lost " + dec.lost() + " packets of his voice");
                dec.release();
            }
        }
    }

    // speaker: the queue to the AudioTrack with a jitter buffer (PREBUFFER), and the playing state
    // to the phone. Its own thread: a track's blocking write never holds up the channel's reader.
    private void speaker() {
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
        boolean buffering = true;
        long written = 0; // samples written since the track's last flush
        int rebuffers = 0;
        try {
            while (running) {
                short[] p = null;
                boolean flush = false, dry = false;
                synchronized (voice) {
                    while (running) {
                        if (voiceFlush) {
                            voiceFlush = false;
                            flush = true;
                            break;
                        }
                        long now = SystemClock.uptimeMillis();
                        if (!voice.isEmpty() && (!buffering || voiceQueued >= PREBUFFER || now - voiceAt >= PHRASE_END_MS)) {
                            p = voice.poll();
                            voiceQueued -= p.length;
                            break;
                        }
                        if (!buffering && voice.isEmpty() && written - (track.getPlaybackHeadPosition() & 0xffffffffL) <= 0) {
                            buffering = true; // run dry: the phrase is over, or the link fell behind
                            if (now - voiceAt < PHRASE_END_MS) rebuffers++;
                            dry = true;
                            break;
                        }
                        voice.wait(20);
                    }
                }
                if (dry) {
                    playing(false); // outside the queue's lock: a slow write must not hold up the reader
                    continue;
                }
                if (flush) {
                    track.pause();
                    track.flush();
                    track.play();
                    written = 0;
                    if (!buffering) playing(false);
                    buffering = true;
                    continue;
                }
                if (p == null) break;
                if (buffering) {
                    buffering = false;
                    playing(true);
                }
                track.write(p, 0, p.length);
                written += p.length;
                int peak = 0;
                for (short v : p) peak = Math.max(peak, Math.abs(v));
                level = Math.max(level * 0.6f, Math.min(1f, peak / 20000f));
            }
        } catch (InterruptedException ignored) {
        } finally {
            if (rebuffers > 0) Log.i(Phone.TAG, "his voice ran dry " + rebuffers + " times in the middle of speech");
            track.pause();
            track.flush();
            track.release();
        }
    }
}
