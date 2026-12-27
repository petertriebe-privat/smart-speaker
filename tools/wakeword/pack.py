"""Packs the training features for a machine elsewhere, e.g. Google Colab (colab.ipynb).

    python pack.py <work_dir> [out.zip]      (default <work_dir>/wakeword-features.zip)

Only features/ goes in (prepare.py's spectrograms), never the recordings themselves. The features are
still made from the household's voices: keep the archive private.
"""
import os
import sys
import zipfile


def pack(work, out):
    root = os.path.join(work, "features")
    if not os.path.isdir(root):
        sys.exit(f"no {root}: run prepare.py first (pipeline.sh does)")
    tmp, total = out + ".part", 0
    with zipfile.ZipFile(tmp, "w", zipfile.ZIP_DEFLATED, compresslevel=1) as z:
        for name in sorted(os.listdir(root)):
            size = 0
            for folder, _, files in os.walk(os.path.join(root, name)):
                for fn in sorted(files):
                    path = os.path.join(folder, fn)
                    z.write(path, os.path.relpath(path, work).replace(os.sep, "/"))
                    size += os.path.getsize(path)
            total += size
            print(f"{name}: {size / 1e6:.0f} MB", flush=True)
    os.replace(tmp, out)
    print(f"{out}: {os.path.getsize(out) / 1e6:.0f} MB (of {total / 1e6:.0f} MB)")


if __name__ == "__main__":
    pack(sys.argv[1], sys.argv[2] if len(sys.argv) > 2 else os.path.join(sys.argv[1], "wakeword-features.zip"))
