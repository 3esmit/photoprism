"""Compare photos with video frames using the existing signature extractor."""

import json
import math
import os
import sys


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


def serve(engine, algorithm, minimum):
    engine["prepare"](algorithm)
    respond = engine["respond"]
    respond({"ready": True})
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
                groups[item["kind"]].append((item["uid"], value))
            respond({"data": value})
        except Exception as error:  # isolate per-file failures
            respond({"error": str(error)[:512]})
    else:
        return
    match_frames(engine, algorithm, minimum, groups["photo"], groups["video"])
    respond({"done": True})


if __name__ == "__main__":
    # The original worker source also determines the version of the cached fingerprints.
    engine = {"__name__": "similarity_engine"}
    exec(compile(sys.argv[3], "engine.py", "exec"), engine)
    engine["protocol"] = os.fdopen(os.dup(1), "w")
    os.dup2(2, 1)
    try:
        serve(engine, sys.argv[1], float(sys.argv[2]))
    except Exception as error:
        engine["respond"]({"error": str(error)[:512]})
        sys.exit(1)
