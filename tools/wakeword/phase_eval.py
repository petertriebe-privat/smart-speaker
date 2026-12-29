"""Wake word models over clips, every clip at 6 positions of the detector's 30 ms grid (#61).

    python phase_eval.py <out_dir> <wakephase.exe> <model>=<m.tflite> [...] -- <set>=<dir>[:<pad ms>] [...]

Whether the detector fires on a clip depends on how the audio lies in its grid of 30 ms (a silent clip that woke a
device scored 0.01 to 0.99). One position per clip hides such false starts, so a clip counts with its share of
positions that fire, 0/6 to 6/6. Real calls need ":500": silence after the word, the clips end at the detection.
wakephase.exe: `go build -o wakephase.exe ./cmd/wakephase` in core/. One process with one thread at idle priority,
in batches; resumable: results are kept per model hash in <out_dir>/results.
"""
import glob
import hashlib
import json
import os
import subprocess
import sys
import time

CUTOFFS = (0.80, 0.85, 0.90)
POSITIONS, BATCH = 6, 40
IDLE = 0x40 if os.name == "nt" else 0


def fires(peaks, cutoff):
    """How many positions fire, compared as the detector does (Detector.infer)."""
    return sum(p > int(cutoff * 255) for p in peaks)


def parse_sets(args):
    """<set>=<dir>[:<pad>] -> {set: {clip: pad}}; the drive's colon in a Windows path is no pad."""
    sets = {}
    for a in args:
        name, path = a.split("=", 1)
        head, _, tail = path.rpartition(":")
        path, pad = (head, int(tail)) if head and tail.isdigit() else (path, 0)
        clips = sorted(glob.glob(os.path.join(path, "**", "*.wav"), recursive=True))
        if not clips:
            sys.exit("no clips in " + path)
        sets[name] = {c.replace("\\", "/"): pad for c in clips}
    return sets


def run(exe, out_dir, name, model, clips):
    """clip|pad -> the highest average (0..255) at each position."""
    with open(model, "rb") as f:
        digest = hashlib.sha256(f.read()).hexdigest()[:12]
    os.makedirs(os.path.join(out_dir, "results"), exist_ok=True)
    path, done = os.path.join(out_dir, "results", f"{name}-{digest}.jsonl"), {}
    if os.path.exists(path):
        with open(path, encoding="utf-8") as f:
            for line in f:
                try:
                    r = json.loads(line)
                    done[r["clip"]] = r["peaks"]
                except ValueError:
                    pass  # cut off by a crash
    todo = [(c, pad) for c, pad in clips if f"{c}|{pad}" not in done]
    names = os.path.join(out_dir, f"list-{name}.txt")
    env = dict(os.environ, GOMAXPROCS="1")
    for i in range(0, len(todo), BATCH):
        batch = todo[i:i + BATCH]
        with open(names, "w", encoding="utf-8") as f:
            f.writelines(f"{pad}|{c}\n" for c, pad in batch)
        out = subprocess.run([exe, model, names], capture_output=True, text=True, encoding="utf-8", check=True,
                             env=env, creationflags=IDLE).stdout.split("\n")
        rows = [int(line.rsplit("|", 1)[1]) for line in out if line]
        assert len(rows) == POSITIONS * len(batch)
        with open(path, "a", encoding="utf-8") as f:
            for k, (c, pad) in enumerate(batch):
                done[f"{c}|{pad}"] = rows[POSITIONS * k:POSITIONS * (k + 1)]
                f.write(json.dumps({"clip": f"{c}|{pad}", "peaks": done[f"{c}|{pad}"]}) + "\n")
        time.sleep(0.1)
    if os.path.exists(names):
        os.remove(names)
    return done


def main():
    out_dir, exe, rest = sys.argv[1], sys.argv[2], sys.argv[3:]
    cut = rest.index("--")
    models, sets = [a.split("=", 1) for a in rest[:cut]], parse_sets(rest[cut + 1:])
    clips = sorted({(c, pad) for s in sets.values() for c, pad in s.items()})
    peaks = {name: run(exe, out_dir, name, model, clips) for name, model in models}
    print("clips that fire at >=1, >=3 and all 6 positions; share: mean over clips and positions; "
          "single: the first position alone")
    for s, of in sets.items():
        print(f"\n{s}: {len(of)} clips")
        for cutoff in CUTOFFS:
            for name, _ in models:
                n = [fires(peaks[name][f"{c}|{pad}"], cutoff) for c, pad in of.items()]
                single = sum(fires(peaks[name][f"{c}|{pad}"][:1], cutoff) for c, pad in of.items())
                print(f"  {cutoff:.2f}  {name:12} share {100 * sum(n) / POSITIONS / len(n):5.1f} %"
                      f"   >=1 {sum(v > 0 for v in n):4}   >=3 {sum(v >= 3 for v in n):4}"
                      f"   6/6 {sum(v == POSITIONS for v in n):4}   single {single:4}")


if __name__ == "__main__":
    main()
