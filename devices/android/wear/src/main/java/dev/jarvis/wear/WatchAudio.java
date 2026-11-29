package dev.jarvis.wear;

import android.annotation.SuppressLint;
import android.content.Context;
import android.media.AudioAttributes;
import android.media.AudioFormat;
import android.media.AudioManager;
import android.media.AudioRecord;
import android.media.AudioTrack;
import android.media.MediaRecorder;
import android.util.Log;

import com.google.android.gms.tasks.Tasks;
import com.google.android.gms.wearable.ChannelClient;
import com.google.android.gms.wearable.Wearable;

import java.io.DataInputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.util.concurrent.TimeUnit;

// The conversation heard on the watch: its microphone to the phone's core and Jarvis' voice from
// it, over the channel the phone opened (Phone.AUDIO; the format: phone watch/WatchLink.java).
// The watch's own echo cancellation (the call path: VOICE_COMMUNICATION, communication mode)
// and the phone's echo gate keep him from hearing himself.
final class WatchAudio {
    private static final int RATE = 16000, FRAME = 320; // 20 ms
    private static final int VOICE = 'A', FLUSH = 'F';

    // level: the loudness heard or spoken now (0..1): the avatar pulses with it
    static volatile float level;

    private final Context ctx;
    private final ChannelClient.Channel channel;
    private final AudioManager am;
    private volatile boolean running = true;
    private volatile InputStream in;
    private volatile OutputStream out;
    private final Runnable ended;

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

    // record: the microphone to the phone, 20 ms frames of 16 kHz s16le mono.
    @SuppressLint("MissingPermission") // the activity asks for it; refused, the recorder fails here
    private void record() {
        AudioRecord r = null;
        try {
            int min = AudioRecord.getMinBufferSize(RATE, AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT);
            r = new AudioRecord(MediaRecorder.AudioSource.VOICE_COMMUNICATION, RATE, AudioFormat.CHANNEL_IN_MONO,
                    AudioFormat.ENCODING_PCM_16BIT, Math.max(min, RATE));
            r.startRecording();
            Log.i(Phone.TAG, "microphone open for the phone");
            short[] pcm = new short[FRAME];
            byte[] b = new byte[FRAME * 2];
            while (running) {
                int n = 0;
                while (n < FRAME && running) {
                    int got = r.read(pcm, n, FRAME - n);
                    if (got < 0) throw new IllegalStateException("read " + got);
                    n += got;
                }
                int peak = 0;
                for (int i = 0; i < FRAME; i++) {
                    b[2 * i] = (byte) pcm[i];
                    b[2 * i + 1] = (byte) (pcm[i] >> 8);
                    peak = Math.max(peak, Math.abs(pcm[i]));
                }
                level = Math.max(level * 0.6f, Math.min(1f, peak / 20000f));
                OutputStream o = out;
                if (o == null) break;
                o.write(b);
                o.flush();
            }
        } catch (Exception e) {
            if (running) Log.w(Phone.TAG, "microphone: " + e);
        } finally {
            if (r != null) r.release();
            if (running) stop(); // without the microphone the conversation cannot go on
        }
    }

    // play: Jarvis' voice from the phone, frames [type][length][payload].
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
        try (DataInputStream d = new DataInputStream(in)) {
            while (running) {
                int type = d.readUnsignedByte(), n = d.readUnsignedShort();
                d.readFully(buf, 0, n);
                if (type == VOICE) {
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
        }
    }
}
