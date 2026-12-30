import os
import tempfile
import unittest

import phase_eval


class PhaseEval(unittest.TestCase):
    def test_fires_above_the_cutoff_only(self):
        self.assertEqual(phase_eval.fires([204, 205, 255, 0, 10, 203], 0.80), 2)

    def test_the_pad_is_optional(self):
        with tempfile.TemporaryDirectory() as d:
            open(os.path.join(d, "a.wav"), "w").close()
            clip = os.path.join(d, "a.wav").replace("\\", "/")
            self.assertEqual(phase_eval.parse_sets([f"false={d}", f"real={d}:500"]),
                             {"false": {clip: 0}, "real": {clip: 500}})


if __name__ == "__main__":
    unittest.main()
