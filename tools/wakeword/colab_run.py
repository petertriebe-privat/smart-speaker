"""Runs train.py on a machine that can vanish (Google Colab), with every result kept on Google Drive.

    python colab_run.py <work_dir> <keep_dir> <name> <steps>                 train and export
    python colab_run.py <work_dir> <keep_dir> <name> <steps> checkpoints [every]

The work directory lies on the machine's own disk (Drive is too slow for the features). What the run
writes is copied to <keep_dir> every minute and at the end. Started again on a new machine, it takes
the kept files back and goes on from the last checkpoint; a finished run is only exported.
"""
import os
import shutil
import subprocess
import sys
import threading

SYNC_S = 60


def kept_paths(name):
    """What a run writes, relative to the work directory."""
    return [f"trained_models/{name}", f"models/{name}", f"training_{name}.yaml", f"train_{name}.log",
            f"export_{name}.log"]


def files_of(root, paths):
    """The files below root/paths, relative to root; TensorFlow's index of checkpoints
    ("restore/checkpoint") last, so that a copy that breaks off never names a missing one."""
    found = []
    for p in paths:
        full = os.path.join(root, p)
        if os.path.isfile(full):
            found.append(p)
        for folder, _, files in os.walk(full):
            found += [os.path.relpath(os.path.join(folder, fn), root) for fn in files]
    return sorted(found, key=lambda f: (os.path.basename(f) == "checkpoint", f))


class Mirror:
    """Copies the files that changed since the last copy."""

    def __init__(self, work, keep, name):
        self.work, self.keep, self.paths = work, keep, kept_paths(name)
        self.copied = {}

    @staticmethod
    def _stamp(path):
        st = os.stat(path)
        return st.st_size, st.st_mtime_ns

    @staticmethod
    def _copy(src, dst):
        os.makedirs(os.path.dirname(dst), exist_ok=True)
        shutil.copy2(src, dst + ".part")
        os.replace(dst + ".part", dst)

    def restore(self):
        files = [f for f in files_of(self.keep, self.paths) if not f.endswith(".part")]
        for f in files:
            self._copy(os.path.join(self.keep, f), os.path.join(self.work, f))
            self.copied[f] = self._stamp(os.path.join(self.work, f))
        return len(files)

    def save(self):
        n = 0
        for f in files_of(self.work, self.paths):
            src = os.path.join(self.work, f)
            stamp = self._stamp(src)  # before the copy: a file still being written is copied again
            if self.copied.get(f) != stamp:
                self._copy(src, os.path.join(self.keep, f))
                self.copied[f] = stamp
                n += 1
        return n


def steps_done(work, name):
    """The step of the last checkpoint: the optimizer counts on over a resumed run."""
    restore = os.path.join(work, "trained_models", name, "restore")
    if not os.path.isdir(restore):
        return 0
    import tensorflow as tf
    latest = tf.train.latest_checkpoint(restore)
    if latest is None:
        return 0
    return int(tf.train.load_checkpoint(latest).get_tensor("optimizer/_iterations/.ATTRIBUTES/VARIABLE_VALUE"))


def train_args(steps, done):
    """train.py's mode for a run whose last checkpoint is at step `done`."""
    if done >= steps + steps // 2:
        return ["export"]
    return ["resume", str(done)] if done else []


def main():
    work, keep, name, steps = sys.argv[1], sys.argv[2], sys.argv[3], int(sys.argv[4])
    mirror = Mirror(work, keep, name)
    print(f"{mirror.restore()} files of {name} taken back from {keep}", flush=True)
    if sys.argv[5:]:
        args = sys.argv[5:]
    else:
        done = steps_done(work, name)
        args = train_args(steps, done)
        print(f"{done} of {steps + steps // 2} steps done", *args, flush=True)
    stop = threading.Event()

    def keep_saving():
        while not stop.wait(SYNC_S):
            try:
                mirror.save()
            except OSError as e:  # Drive hiccups, a file replaced while copying: the next round
                print("copy to", keep, "failed, trying again:", e, flush=True)

    saver = threading.Thread(target=keep_saving, daemon=True)
    saver.start()
    try:
        code = subprocess.run([sys.executable, os.path.join(os.path.dirname(os.path.abspath(__file__)), "train.py"),
                               work, name, str(steps), *args]).returncode
    finally:
        stop.set()
        saver.join()
        mirror.save()
    print("kept in", keep, flush=True)
    sys.exit(code)


if __name__ == "__main__":
    main()
