"""Levels of the training's clips (#61): the wake word is never fainter than a device can hear it, and
silence is a negative.

microWakeWord's augmentation turns every clip down by up to 45 dB. Half of the real
takes and a third of the devices' real calls then end below an RMS of 5 (int16), at the microphones' noise
floor, and still count as the wake word. Probably that taught v10 to wake in a silent room (30.12.2026).
"""
import math
import os

import numpy as np

FULL = 32768.0
FLOOR = 40.0  # the faintest wake word in training: RMS of its loudest half second, int16
FAINT = 20.0  # the same for a clip that was recorded fainter than FLOOR


def loudest(audio, rate=16000):
    """The RMS of the loudest half second, in int16 units, of audio as float (-1 to 1)."""
    n = min(len(audio), rate // 2)
    if n == 0:
        return 0.0
    total = np.concatenate([[0.0], np.cumsum(np.square(np.asarray(audio, dtype=np.float64) * FULL))])
    return math.sqrt(max(0.0, float(np.max(total[n:] - total[:-n]))) / n)


class Audible:
    """An augmenter for the wake word: a clip that it made fainter than FLOOR gets a random level between
    FLOOR and the one it had before. One recorded fainter than that keeps its level, but at least FAINT."""

    def __init__(self, augmenter, floor=FLOOR, faint=FAINT, rng=None):
        self.augmenter, self.floor, self.faint = augmenter, floor, faint
        self.rng = rng or np.random.default_rng(10)

    def augment_generator(self, clips):
        for clip in clips:
            yield self.augment_clip(clip)

    def augment_clip(self, clip):
        out = self.augmenter.augment_clip(clip)
        level, own = loudest(out), loudest(clip)
        floor = min(self.floor, max(self.faint, own))
        if not 0 < level < floor:
            return out
        target = math.exp(self.rng.uniform(math.log(floor), math.log(max(floor, own))))
        return np.clip(out * (target / level), -1.0, 1.0).astype(np.float32)


def room(rng, seconds=3.3, rate=16000):
    """A silent room as a microphone hears it, int16: noise at an RMS of 1 to 60 with a random slope over the
    frequencies, in half of the clips mains hum, in a third a few faint clicks."""
    n = int(seconds * rate)
    spectrum = np.fft.rfft(rng.standard_normal(n))
    f = np.fft.rfftfreq(n, 1 / rate)
    noise = np.fft.irfft(spectrum * np.maximum(f, 50.0) ** -rng.uniform(0.0, 1.0), n)
    level = math.exp(rng.uniform(0.0, math.log(60.0)))
    audio = noise / np.sqrt(np.mean(noise ** 2)) * level
    if rng.random() < 0.5:
        t = np.arange(n) / rate
        for k in range(1, 5):
            audio += level * rng.uniform(0.0, 0.7) / k * np.sin(2 * np.pi * (50 * k * t + rng.random()))
    if rng.random() < 1 / 3:
        for at in rng.integers(0, n - 200, rng.integers(1, 5)):
            audio[at:at + 200] += level * rng.uniform(3, 10) * np.exp(-np.arange(200) / 40) * rng.standard_normal(200)
    return np.clip(np.round(audio), -32768, 32767).astype(np.int16)


def make_rooms(out_dir, count=3000):
    """Silent rooms as WAV files; made once."""
    import soundfile as sf
    if os.path.isdir(out_dir) and len(os.listdir(out_dir)) >= count:
        return
    os.makedirs(out_dir, exist_ok=True)
    rng = np.random.default_rng(10)
    for i in range(count):
        sf.write(os.path.join(out_dir, f"{i:05d}.wav"), room(rng), 16000, subtype="PCM_16")
    print(f"{count} silent rooms in {out_dir}", flush=True)
