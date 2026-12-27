import os
import tempfile
import unittest
import zipfile

import colab_run
import pack
import train


def write(root, path, text):
    full = os.path.join(root, path)
    os.makedirs(os.path.dirname(full), exist_ok=True)
    with open(full, "w") as f:
        f.write(text)


def read(root, path):
    with open(os.path.join(root, path)) as f:
        return f.read()


class ColabRun(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.work, self.keep = os.path.join(tmp.name, "work"), os.path.join(tmp.name, "keep")

    def test_a_new_machine_gets_the_run_back(self):
        write(self.work, "trained_models/v1/restore/checkpoint", "ckpt-1")
        write(self.work, "training_v1.yaml", "a")
        write(self.work, "trained_models/other/x", "not this run")
        mirror = colab_run.Mirror(self.work, self.keep, "v1")
        self.assertEqual(mirror.save(), 2)
        self.assertEqual(mirror.save(), 0)
        write(self.work, "training_v1.yaml", "longer")
        self.assertEqual(mirror.save(), 1)

        fresh = self.work + "2"
        again = colab_run.Mirror(fresh, self.keep, "v1")
        self.assertEqual(again.restore(), 2)
        self.assertEqual(read(fresh, "training_v1.yaml"), "longer")
        self.assertEqual(again.save(), 0)
        self.assertFalse(os.path.exists(os.path.join(self.keep, "trained_models/other")))

    def test_the_index_of_checkpoints_is_copied_last(self):
        for f in ("checkpoint", "ckpt-1.index", "ckpt-1.data"):
            write(self.work, "trained_models/v1/restore/" + f, "")
        write(self.work, "training_v1.yaml", "")
        files = colab_run.files_of(self.work, colab_run.kept_paths("v1"))
        self.assertEqual(os.path.basename(files[-1]), "checkpoint")

    def test_where_a_run_goes_on(self):
        self.assertEqual(colab_run.train_args(30000, 0), [])
        self.assertEqual(colab_run.train_args(30000, 16000), ["resume", "16000"])
        self.assertEqual(colab_run.train_args(30000, 45000), ["export"])

    def test_only_features_are_packed(self):
        write(self.work, "features/real_positive/training/a_mmap/data.ninja", "x")
        write(self.work, "real/positive/take.wav", "a voice")
        out = os.path.join(self.work, "f.zip")
        pack.pack(self.work, out)
        with zipfile.ZipFile(out) as z:
            self.assertEqual(z.namelist(), ["features/real_positive/training/a_mmap/data.ninja"])

    def test_speed_leaves_out_the_start(self):
        times = {s: 100 + s / 10 for s in range(10, 101)}
        times["validated"] = times[100] + 4
        # 45000 steps at 10/s and 45 validations of 4 s
        self.assertIn("speed: 10.0 steps/s, a validation 4 s; a run of 30000 (45000 steps with phase two): ~78 min",
                      train.speed_summary(times, 100))


if __name__ == "__main__":
    unittest.main()
