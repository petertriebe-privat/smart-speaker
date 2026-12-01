package dev.jarvis.wear;

import android.media.MediaCodec;
import android.media.MediaCodecList;
import android.media.MediaFormat;

import java.nio.ByteBuffer;
import java.nio.ByteOrder;
import java.util.ArrayList;
import java.util.List;

// OpusCodec: the watch link's audio as Opus (16 kHz mono, 20 ms frames, ~24 kbit/s) through
// Android's MediaCodec. Raw PCM (256 kbit/s each way) was more than the Data Layer carries while
// the watch reaches the phone over Bluetooth: the backlog grew, Jarvis heard late and stuttered
// (30.11.2026). The phone has the same class (phone: watch/OpusCodec.java): keep the two
// identical but for the package. Not thread safe: one thread per instance.
final class OpusCodec {
    static final int RATE = 16000, FRAME = 320; // 20 ms
    static final int BITRATE = 24000;
    private static final String MIME = MediaFormat.MIMETYPE_AUDIO_OPUS;
    // the decoder's codec delay: libopus' lookahead (312 samples at 48 kHz), and the seek pre-roll
    private static final int PRE_SKIP = 312;
    private static final long PRE_SKIP_NS = PRE_SKIP * 1_000_000_000L / 48000, SEEK_PREROLL_NS = 80_000_000L;
    private static final long WAIT_US = 10_000; // the first output after an input, at most
    private static final long INPUT_WAIT_US = 200_000; // a free input buffer, at most

    private final MediaCodec codec;
    private final boolean encoder;
    private final MediaCodec.BufferInfo info = new MediaCodec.BufferInfo();
    private final String name;
    private long pts;          // the next input's presentation time (us)
    private int outRate = 48000, outChannels = 1;
    private double phase;      // the decoder's resampling to RATE, carried over between packets
    private int prev;
    private boolean started;
    private int lost;

    private OpusCodec(MediaCodec codec, boolean encoder) {
        this.codec = codec;
        this.encoder = encoder;
        name = codec.getName();
    }

    // encoder: an Opus encoder, or null where the device has none (then the link sends PCM).
    static OpusCodec encoder() {
        MediaFormat f = MediaFormat.createAudioFormat(MIME, RATE, 1);
        f.setInteger(MediaFormat.KEY_BIT_RATE, BITRATE);
        f.setInteger(MediaFormat.KEY_MAX_INPUT_SIZE, FRAME * 2);
        return open(f, true);
    }

    // decoder: an Opus decoder for the other side's packets, its codec config made here (no
    // config packet crosses the link), or null.
    static OpusCodec decoder() {
        MediaFormat f = MediaFormat.createAudioFormat(MIME, 48000, 1);
        f.setByteBuffer("csd-0", ByteBuffer.wrap(opusHead()));
        f.setByteBuffer("csd-1", nanos(PRE_SKIP_NS));
        f.setByteBuffer("csd-2", nanos(SEEK_PREROLL_NS));
        return open(f, false);
    }

    private static OpusCodec open(MediaFormat f, boolean encoder) {
        MediaCodec c = null;
        try {
            MediaCodecList list = new MediaCodecList(MediaCodecList.REGULAR_CODECS);
            String name = encoder ? list.findEncoderForFormat(f) : list.findDecoderForFormat(f);
            if (name == null) return null;
            c = MediaCodec.createByCodecName(name);
            c.configure(f, null, null, encoder ? MediaCodec.CONFIGURE_FLAG_ENCODE : 0);
            c.start();
            return new OpusCodec(c, encoder);
        } catch (Exception e) {
            if (c != null) c.release();
            return null;
        }
    }

    // OpusHead (RFC 7845): version 1, mono, the pre-skip, the input rate, no gain, mapping family 0.
    private static byte[] opusHead() {
        ByteBuffer b = ByteBuffer.allocate(19).order(ByteOrder.LITTLE_ENDIAN);
        b.put("OpusHead".getBytes(java.nio.charset.StandardCharsets.US_ASCII));
        b.put((byte) 1).put((byte) 1).putShort((short) PRE_SKIP).putInt(RATE).putShort((short) 0).put((byte) 0);
        return b.array();
    }

    private static ByteBuffer nanos(long ns) {
        ByteBuffer b = ByteBuffer.allocate(8).order(ByteOrder.LITTLE_ENDIAN);
        b.putLong(ns).flip();
        return b;
    }

    String name() {
        return name;
    }

    // encode: one frame (FRAME samples) in; the Opus packets ready so far out (usually one; the
    // codec's config is skipped).
    List<byte[]> encode(short[] pcm) {
        List<byte[]> out = new ArrayList<>(2);
        if (!encoder) return out;
        int i = input(out, null);
        if (i >= 0) {
            ByteBuffer in = codec.getInputBuffer(i);
            in.clear();
            in.order(ByteOrder.LITTLE_ENDIAN).asShortBuffer().put(pcm, 0, FRAME);
            codec.queueInputBuffer(i, 0, FRAME * 2, pts, 0);
            pts += FRAME * 1_000_000L / RATE;
        }
        drain(out, null, WAIT_US);
        return out;
    }

    // decode: one Opus packet in; the samples ready so far out, 16 kHz mono.
    short[] decode(byte[] packet, int off, int n) {
        if (encoder) return new short[0];
        ShortList pcm = new ShortList();
        int i = input(null, pcm);
        if (i >= 0) {
            ByteBuffer in = codec.getInputBuffer(i);
            in.clear();
            in.put(packet, off, n);
            codec.queueInputBuffer(i, 0, n, pts, 0);
            pts += FRAME * 1_000_000L / RATE;
        }
        drain(null, pcm, WAIT_US);
        return pcm.toArray();
    }

    // input: a free input buffer. While the codec holds them all, what it has ready is taken
    // out (into packets or pcm) and the input waited for again, up to INPUT_WAIT_US: a frame went
    // lost whenever the codec was not ready within 10 ms, on the watch three of four (01.12.2026:
    // 2.5 s of its microphone in 10 s, his voice stuttering). -1 and the frame counted as lost
    // only after that.
    private int input(List<byte[]> packets, ShortList pcm) {
        for (long waited = 0; waited < INPUT_WAIT_US; waited += WAIT_US) {
            int i = codec.dequeueInputBuffer(WAIT_US);
            if (i >= 0) return i;
            drain(packets, pcm, 0);
        }
        lost++;
        return -1;
    }

    // lost: frames the codec could not take (for the link's log)
    int lost() {
        return lost;
    }

    // drain: what the codec has ready; the first output waited for at most wait us.
    private void drain(List<byte[]> packets, ShortList pcm, long wait) {
        while (true) {
            int o = codec.dequeueOutputBuffer(info, wait);
            wait = 0;
            if (o == MediaCodec.INFO_OUTPUT_FORMAT_CHANGED) {
                MediaFormat f = codec.getOutputFormat();
                if (f.containsKey(MediaFormat.KEY_SAMPLE_RATE)) outRate = f.getInteger(MediaFormat.KEY_SAMPLE_RATE);
                if (f.containsKey(MediaFormat.KEY_CHANNEL_COUNT)) outChannels = Math.max(1, f.getInteger(MediaFormat.KEY_CHANNEL_COUNT));
                continue;
            }
            if (o < 0) return; // INFO_TRY_AGAIN_LATER
            ByteBuffer b = codec.getOutputBuffer(o);
            boolean config = (info.flags & MediaCodec.BUFFER_FLAG_CODEC_CONFIG) != 0;
            if (b != null && info.size > 0 && !config) {
                b.position(info.offset).limit(info.offset + info.size);
                if (packets != null) {
                    byte[] p = new byte[info.size];
                    b.get(p);
                    packets.add(p);
                } else {
                    resample(b.order(ByteOrder.LITTLE_ENDIAN).asShortBuffer(), pcm);
                }
            }
            codec.releaseOutputBuffer(o, false);
        }
    }

    // resample: the decoder's output (48 kHz on Android's, maybe stereo) as RATE mono, linear
    // between neighbouring samples; Opus at 16 kHz has nothing above 8 kHz to alias.
    private void resample(java.nio.ShortBuffer s, ShortList out) {
        double step = outRate / (double) RATE;
        int frames = s.remaining() / outChannels;
        for (int i = 0; i < frames; i++) {
            int sum = 0;
            for (int c = 0; c < outChannels; c++) sum += s.get();
            int v = sum / outChannels;
            if (!started) {
                prev = v;
                started = true;
            }
            while (phase < 1) {
                out.add((short) (prev + (v - prev) * phase));
                phase += step;
            }
            phase -= 1;
            prev = v;
        }
    }

    void release() {
        try {
            codec.stop();
        } catch (Exception ignored) {
        }
        codec.release();
    }

    private static final class ShortList {
        private short[] a = new short[FRAME * 2];
        private int n;

        void add(short v) {
            if (n == a.length) a = java.util.Arrays.copyOf(a, n * 2);
            a[n++] = v;
        }

        short[] toArray() {
            return java.util.Arrays.copyOf(a, n);
        }
    }
}
