"""Score batches of still-image pairs from existing extractor records."""
import json
import sys
from functools import lru_cache

SUPPORTED = {"crop", "radon", "radial-variance", "color-moment"}


class Segment(int):
    """64-bit ImageHash protocol used by ImageMultiHash.hash_diff."""

    def __len__(self):
        return 64

    def __sub__(self, other):
        return (self ^ other).bit_count()


@lru_cache(maxsize=256)
def crop_segments(values):
    from imagehash import ImageMultiHash

    return ImageMultiHash([Segment(h, 16) for h in values])


@lru_cache(maxsize=256)
def radon_vector(values):
    import numpy as np

    x = np.array(values, dtype=float)
    x -= x.mean()
    # A length-n slice of the doubled vector is a contiguous circular shift.
    return x, np.concatenate((x, x)), np.linalg.norm(x)


def photo_score(engine, algorithm, left, right):
    if algorithm == "crop":
        a, b = left[0][1], right[0][1]
        # Use ImageHash's own directed segment matching, including its cutoff.
        count, distance = crop_segments(tuple(a)).hash_diff(crop_segments(tuple(b)))
        value = count / max(len(a), len(b)) * (1 - distance / (count * 64)) if count else 0
    elif algorithm == "radon":
        a, _, norm_a = radon_vector(tuple(left[0][1]))
        _, doubled, norm_b = radon_vector(tuple(right[0][1]))
        n = len(a)
        norm = norm_a * norm_b
        # Keep the scanner's scalar dot product, maximum and normalization.
        value = max(0, max(a.dot(doubled[i:i+n]) for i in range(n)) / norm) if norm else 0
    else:
        return engine["compare"](algorithm, left, right)
    return (min(100, 100 * value), value, "0 / 0") if value > 0 else (0, 0, "")


def score_batch(engine, request):
    algorithm = request["Algorithm"]
    if algorithm not in SUPPORTED:
        raise ValueError("unsupported algorithm")
    rows = request["Rows"]
    memo = {}
    scores = []
    for a, b in request["Pairs"]:
        key = (a, b)
        if key not in memo:
            score, native, detail = photo_score(engine, algorithm, rows[a], rows[b])
            memo[key] = {"Score": score, "Native": native, "Detail": detail}
        scores.append(memo[key])
    return scores


def serve(source):
    engine = {"__name__": "similarity_engine"}
    exec(compile(source, "engine.py", "exec"), engine)
    for line in sys.stdin:
        try:
            reply = json.dumps({"Scores": score_batch(engine, json.loads(line))},
                               allow_nan=False, separators=(",", ":"))
        except Exception as exc:
            # Report a failed comparator distinctly from a valid zero score.
            reply = json.dumps({"Error": str(exc)[:256]})
        print(reply, flush=True)


if __name__ == "__main__":
    serve(sys.argv[1])
