import unittest

import numpy as np

import levels


class TurnedDown:
    def __init__(self, db):
        self.gain = 10 ** (db / 20)

    def augment_clip(self, clip):
        return clip * self.gain


def word(rms):
    """A second of a tone with this RMS in two seconds of silence."""
    tone = np.sin(2 * np.pi * 440 * np.arange(16000) / 16000) * np.sqrt(2) * rms / levels.FULL
    return np.concatenate([np.zeros(16000), tone, np.zeros(16000)]).astype(np.float32)


class Levels(unittest.TestCase):
    def test_loudest_half_second(self):
        self.assertAlmostEqual(levels.loudest(word(200)), 200, delta=1)
        self.assertEqual(levels.loudest(np.zeros(0)), 0)

    def test_the_wake_word_stays_audible(self):
        for db in (-45, -20):
            for clip in levels.Audible(TurnedDown(db)).augment_generator([word(200)] * 50):
                self.assertGreaterEqual(levels.loudest(clip), levels.FLOOR - 0.5)
                self.assertLessEqual(levels.loudest(clip), 201)

    def test_a_faint_recording_keeps_its_level(self):
        for own, want in ((30, 30), (8, levels.FAINT)):
            out = levels.Audible(TurnedDown(-30)).augment_clip(word(own))
            self.assertAlmostEqual(levels.loudest(out), want, delta=1)

    def test_an_audible_clip_is_left_alone(self):
        out = levels.Audible(TurnedDown(-6)).augment_clip(word(200))
        self.assertAlmostEqual(levels.loudest(out), 100, delta=1)

    def test_silence_stays_silence(self):
        self.assertEqual(levels.loudest(levels.Audible(TurnedDown(-6)).augment_clip(np.zeros(16000))), 0)

    def test_rooms_are_quiet_and_differ(self):
        rng = np.random.default_rng(1)
        rooms = [levels.room(rng) for _ in range(100)]
        got = [levels.loudest(r / levels.FULL) for r in rooms]
        self.assertLess(max(got), 150)
        self.assertLess(min(got), 5)
        self.assertGreater(max(got), 30)
        self.assertEqual({r.dtype for r in rooms}, {np.dtype(np.int16)})


if __name__ == "__main__":
    unittest.main()
