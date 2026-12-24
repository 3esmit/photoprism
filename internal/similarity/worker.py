"""Serve a similarity scan with optional reuse of published scores."""

import json
import math
import os
import sys
from functools import lru_cache


def match_frames(engine, algorithm, minimum, photos, videos):
    emit = engine["emit_pairs"]
    if not photos or not videos:
        return
    fixed = (set(engine["IMAGE_HASH"]) - {"crop"}) | {
        "blockhash", "blockmean-0", "blockmean-1", "lib-mh", "lib-dct",
        "marr-hildreth", "cv-average", "cv-phash", "pdq",
    }
    if algorithm not in fixed:
        for uid, records in videos:
            emit(algorithm, minimum, uid, records, photos)
        return

    # Only index photos. Query with each video frame and verify the resulting pairs.
    import numpy as np
    from scipy.spatial import cKDTree

    first = photos[0][1][0][1][0]
    width = len(first) * 4
    score_width = 42 if algorithm == "colorhash" else width
    radius = math.floor((100 - minimum) * score_width / 100 + 1e-8)

    def bits(value):
        return np.unpackbits(np.frombuffer(int(value, 16).to_bytes((width + 7) // 8, "big"), dtype=np.uint8))

    owners, signatures = [], []
    for i, (_, records) in enumerate(photos):
        for _, values in records:
            owners.append(i)
            signatures.append(bits(values[0]))
    tree = cKDTree(signatures)
    for uid, records in videos:
        candidates = set()
        for _, variants in records:
            for value in variants:
                candidates.update(owners[i] for i in tree.query_ball_point(bits(value), radius, p=1))
        emit(algorithm, minimum, uid, records, (photos[i] for i in sorted(candidates)))


def with_published_scores(engine, known_left):
    score_new = engine["emit_pairs"]
    # Fetch neighboring left endpoints together, keeping only a few batches in memory.
    batch_size = 32
    batch_by_uid = {uid: i // batch_size for i, uid in enumerate(known_left)}

    @lru_cache(maxsize=4)
    def scores(batch):
        start = batch * batch_size
        engine["respond"]({"lookup": known_left[start:start + batch_size]})
        return json.loads(sys.stdin.readline())

    def emit(algorithm, minimum, uid, records, others):
        if uid not in batch_by_uid:
            return score_new(algorithm, minimum, uid, records, others)
        saved = scores(batch_by_uid[uid]).get(uid, {})

        def unknown():
            for other, values in others:
                row = saved.get(other)
                if row is None:
                    yield other, values
                elif row["Score"] >= minimum:
                    engine["respond"]({
                        "left": uid, "right": other, "score": row["Score"],
                        "native": row["Native"], "detail": row["Detail"], "reused": True,
                    })

        score_new(algorithm, minimum, uid, records, unknown())

    return emit


def original_frames(reader, path, kind):
    from pathlib import Path
    if kind != "photo" or Path(path).suffix.lower() not in {".heic", ".heif", ".dng", ".nef", ".arw", ".cr2", ".cr3", ".raf", ".orf", ".rw2", ".raw"}:
        yield from reader(path, kind)
        return
    import subprocess
    import tempfile
    with tempfile.TemporaryDirectory() as tmp:
        if Path(path).suffix.lower() in {".heic", ".heif"}:
            image = str(Path(tmp) / "original.jpg")
            subprocess.run(["heif-convert", "--quiet", "-q", "98", path, image], check=True, stdout=subprocess.DEVNULL, timeout=90)
        else:
            # Keep decoder sidecars and per-process state outside the originals.
            source = Path(tmp) / ("input" + Path(path).suffix)
            source.symlink_to(Path(path).resolve())
            image = str(Path(tmp) / "original.jpg")
            subprocess.run(["darktable-cli", str(source), image, "--core", "--library", ":memory:",
                            "--configdir", tmp, "--conf", "write_sidecar_files=never"],
                           check=True, stdout=subprocess.DEVNULL, timeout=90)
        yield from reader(image, "photo")


def serve(engine, algorithm, minimum, frames):
    engine["prepare"](algorithm)
    respond = engine["respond"]
    respond({"ready": True})
    entries = []
    groups = {"photo": [], "video": []}
    for line in sys.stdin:
        item = json.loads(line)
        if item.get("match"):
            break
        try:
            value = item.get("data")
            if value is None:
                value = engine["fingerprint"](algorithm, item)
            if value:
                target = groups[item["kind"]] if frames else entries
                target.append((item["uid"], value))
            respond({"data": value})
        except Exception as error:  # isolate per-file failures
            respond({"error": str(error)[:512]})
    else:
        return
    if item.get("known"):
        known = set(item["known"])
        left = groups["video"] if frames else entries
        engine["emit_pairs"] = with_published_scores(engine, [uid for uid, _ in left if uid in known])
    if frames:
        match_frames(engine, algorithm, minimum, groups["photo"], groups["video"])
    else:
        engine["match_entries"](algorithm, minimum, entries)
    respond({"done": True})


if __name__ == "__main__":
    # The original worker source also determines the version of the cached fingerprints.
    engine = {"__name__": "similarity_engine"}
    exec(compile(sys.argv[3], "engine.py", "exec"), engine)
    reader = engine["frame_images"]
    engine["frame_images"] = lambda path, kind: original_frames(reader, path, kind)
    engine["protocol"] = os.fdopen(os.dup(1), "w")
    os.dup2(2, 1)
    try:
        serve(engine, sys.argv[1], float(sys.argv[2]), sys.argv[4] == "photo-in-video")
    except Exception as error:
        engine["respond"]({"error": str(error)[:512]})
        sys.exit(1)
