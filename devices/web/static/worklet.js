// The audio thread (voice.js): the microphone down to 16 kHz, the assistant's streams to the
// loudspeaker.

// Capture: mono, averaged down to 16 kHz, in pieces of 20 ms with 16 bit.
class Capture extends AudioWorkletProcessor {
  constructor() {
    super();
    this.step = sampleRate / 16000;
    this.sum = 0;
    this.weight = 0;
    this.out = new Int16Array(320);
    this.n = 0;
  }

  process([input]) {
    for (const v of input[0] || []) {
      let left = 1; // a sample may belong to two output samples (44.1 kHz)
      while (this.weight + left >= this.step) {
        const part = this.step - this.weight;
        this.put((this.sum + v * part) / this.step);
        left -= part;
        this.sum = 0;
        this.weight = 0;
      }
      this.sum += v * left;
      this.weight += left;
    }
    return true;
  }

  put(v) {
    this.out[this.n++] = Math.max(-1, Math.min(1, v)) * 32767;
    if (this.n === this.out.length) {
      this.port.postMessage(this.out.buffer, [this.out.buffer]);
      this.out = new Int16Array(320);
      this.n = 0;
    }
  }
}
registerProcessor("capture", Capture);

const AHEAD = 0.08; // seconds kept before a stream starts (again), against the network's jitter

// Playback: every stream at its own rate, mixed to one channel; it reports the loudness.
//   {start: id, rate, channels}, {id, pcm}, {stop: id}, {clear: true}
class Playback extends AudioWorkletProcessor {
  constructor() {
    super();
    this.streams = new Map();
    this.peak = 0;
    this.frames = 0;
    this.silent = true;
    this.port.onmessage = ({ data: m }) => {
      if (m.start !== undefined) {
        this.streams.set(m.start, { step: m.rate / sampleRate, rate: m.rate, channels: m.channels, parts: [], at: 0, size: 0,
          on: false, waited: 0 });
      } else if (m.stop !== undefined) this.streams.delete(m.stop);
      else if (m.clear) this.streams.clear();
      else this.take(this.streams.get(m.id), m.pcm);
    };
  }

  take(s, buffer) {
    if (!s) return;
    const pcm = new Int16Array(buffer);
    const mono = new Float32Array(Math.floor(pcm.length / s.channels));
    for (let i = 0; i < mono.length; i++) {
      for (let c = 0; c < s.channels; c++) mono[i] += pcm[i * s.channels + c] / s.channels / 32768;
    }
    if (!mono.length) return;
    s.parts.push(mono);
    s.size += mono.length;
  }

  // next: one sample, between its neighbours.
  next(s) {
    const p = s.parts[0], i = Math.floor(s.at);
    const a = p[i], b = i + 1 < p.length ? p[i + 1] : s.parts[1] ? s.parts[1][0] : a;
    const v = a + (b - a) * (s.at - i);
    s.at += s.step;
    while (s.parts.length && s.at >= s.parts[0].length) {
      s.at -= s.parts[0].length;
      s.size -= s.parts.shift().length;
    }
    return v;
  }

  process(_, [output]) {
    const out = output[0];
    for (const s of this.streams.values()) {
      if (!s.on) {
        if (!s.size) continue;
        s.waited += out.length; // a short sound never fills the reserve: it starts after the same time
        if (s.size < AHEAD * s.rate && s.waited < AHEAD * sampleRate) continue;
        s.on = true;
      }
      for (let i = 0; i < out.length; i++) {
        if (!s.parts.length) {
          s.on = false;
          s.waited = 0;
          s.at = 0;
          break;
        }
        out[i] += this.next(s);
      }
    }
    for (let i = 0; i < out.length; i++) {
      out[i] = Math.max(-1, Math.min(1, out[i]));
      this.peak = Math.max(this.peak, Math.abs(out[i]));
    }
    for (let c = 1; c < output.length; c++) output[c].set(out);
    this.frames += out.length;
    if (this.frames >= sampleRate / 20) {
      const silent = this.peak < 0.01;
      if (!silent || !this.silent) this.port.postMessage(silent ? 0 : this.peak); // silence is told once
      this.silent = silent;
      this.peak = 0;
      this.frames = 0;
    }
    return true;
  }
}
registerProcessor("playback", Playback);
