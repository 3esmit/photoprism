"""Review stored samples with the scanner's own scoring functions."""
import collections
import json
import sys

scope = {"__name__": "similarity_engine"}
exec(compile(sys.argv[1], "engine.py", "exec"), scope)


def review(q):
    algorithm, left, right = q["Algorithm"], q["Left"], q["Right"]
    low, high = q["Minimum"], q["Maximum"]
    skip, limit = q["Offset"], q["Count"]
    hits, total, best, native, detail = [], 0, 0, 0, ""
    offset = q.get("Alignment")
    if algorithm == "vpdq":
        # Use the same winning alignment and tie order as compare(vpdq).
        if offset is None:
            offsets = collections.Counter()
            for t, a in left:
                for u, b in right:
                    if scope["subscore"](algorithm, a, b)[1] <= 31:
                        offsets[int(u) - int(t)] += 1
            if offsets:
                offset = max(offsets, key=offsets.get)
        right_at = dict(right)
    for t, a in left:
        candidates = right
        if algorithm == "vpdq":
            u = str(int(t) + offset) if offset is not None else ""
            candidates = [(u, right_at[u])] if u in right_at else []
        for u, b in candidates:
            score, distance, transform = scope["subscore"](algorithm, a, b)
            if algorithm == "vpdq":
                if distance > 31:
                    continue
            elif not (score > 0 and low <= score <= high):
                continue
            if score > best:
                best, native, detail = score, distance, f"{t} / {u} {transform}".strip()
            if skip <= total < skip + limit:
                hits.append(dict(Left=int(t), Right=int(u), Score=score, Transform=transform))
            total += 1
    return dict(Hits=hits, Total=total, Best=best, Native=native, Detail=detail)


for line in sys.stdin:
    try:
        print(json.dumps(review(json.loads(line)), allow_nan=False), flush=True)
    except (ValueError, TypeError, KeyError, IndexError):
        print('{"Partial":true}', flush=True)
