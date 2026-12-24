"""Local fingerprint worker. Standard output is a line-delimited JSON protocol."""

import base64
import collections
import ctypes as C
import ctypes.util
import hashlib
import importlib
import json
import math
import os
import re
import shutil
import subprocess
import sys
import tempfile
import unicodedata
from functools import lru_cache
from pathlib import Path

MODEL = os.getenv(
    "PHOTOPRISM_WHISPER_MODEL", "/opt/photoprism/similarity/ggml-base.bin"
)
FFMPEG = os.getenv("PP_SCAN_FFMPEG", "ffmpeg")
FFPROBE = os.getenv("PP_SCAN_FFPROBE", "ffprobe")
TRANSFORMS = [
    "original",
    "rotate 90",
    "rotate 180",
    "rotate 270",
    "reflect X",
    "reflect Y",
    "reflect diagonal",
    "reflect antidiagonal",
]
IMAGE_HASH = {
    "ahash": "average_hash",
    "dhash": "dhash",
    "dhash-v": "dhash_vertical",
    "phash": "phash",
    "phash-simple": "phash_simple",
    "whash": "whash",
    "colorhash": "colorhash",
    "crop": "crop_resistant_hash",
}
CV_HASH = {
    "cv-average": "AverageHash",
    "cv-phash": "PHash",
    "blockmean-0": "BlockMeanHash",
    "blockmean-1": "BlockMeanHash",
    "marr-hildreth": "MarrHildrethHash",
    "radial-variance": "RadialVarianceHash",
    "color-moment": "ColorMomentHash",
}
TEXT = {"minhash", "simhash", "phash-text"}
BINARY = {"ssdeep", "tlsh", "sdhash", "lzjd"}
AUDIO = {"chromaprint", "audfprint", "bark"}
VIDEO = {"mpeg7", "videohash", "tmk", "phash-video", "vpdq"}
IMAGE = (
    set(IMAGE_HASH) | set(CV_HASH) | {"pdq", "blockhash", "radon", "lib-dct", "lib-mh"}
)


def run(args, **options):
    return subprocess.run(
        args,
        check=True,
        capture_output=True,
        timeout=3600,
        **options,
    ).stdout


def prepare(algorithm):
    """Load only the dependencies for the selected scan."""
    modules = []
    commands = []
    if algorithm in IMAGE | {"vpdq"}:
        modules += ["PIL.Image", "numpy"]
    if algorithm in IMAGE_HASH:
        modules += ["imagehash"]
    if algorithm in CV_HASH:
        import cv2

        getattr(cv2.img_hash, CV_HASH[algorithm] + "_create")
    if algorithm in {"pdq", "vpdq"}:
        modules += ["pdqhash"]
    if algorithm in {"lib-dct", "lib-mh", "radon", "phash-video", "phash-text", "bark"}:
        native_library(algorithm)
    if algorithm in TEXT:
        commands += ["tesseract", "whisper-cli"]
        if not Path(MODEL).is_file():
            raise RuntimeError("PHOTOPRISM_WHISPER_MODEL is missing")
    if algorithm == "minhash":
        modules += ["datasketch"]
    if algorithm == "tlsh":
        modules += ["tlsh"]
    if algorithm == "ssdeep":
        modules += ["ppdeep"]
    if algorithm == "videohash":
        modules += ["videohash"]
    if algorithm == "audfprint":
        modules += ["audfprint_analyze"]
    if algorithm == "chromaprint":
        commands += ["fpcalc"]
    if algorithm == "sdhash":
        commands += ["sdhash"]
    if algorithm == "tmk":
        commands += ["tmk-hash-video", "tmk-two-level-score"]
    if algorithm in IMAGE | AUDIO | VIDEO | TEXT:
        commands += [FFMPEG, FFPROBE]
    for module in modules:
        importlib.import_module(module)
    for command in commands:
        if not shutil.which(command):
            raise RuntimeError(command + " is missing")


@lru_cache
def cv_hasher(algorithm):
    import cv2

    make = getattr(cv2.img_hash, CV_HASH[algorithm] + "_create")
    return make(int(algorithm[-1])) if algorithm.startswith("blockmean-") else make()


def blockhash(image):
    """Calculate Blockhash's even-sized 16x16 luminance blocks and band medians."""
    import numpy as np

    pixels = np.asarray(image.resize((256, 256)), dtype=np.int32)
    sums = pixels.sum(axis=2).reshape(16, 16, 16, 16).sum(axis=(1, 3)).reshape(4, 64)
    medians = np.median(sums, axis=1)[:, None]
    return (
        np.packbits((sums > medians) | ((sums == medians) & (medians > 256 * 765 / 2)))
        .tobytes()
        .hex()
    )


def image_print(alg, image):
    import numpy as np

    if alg in {"pdq", "vpdq"}:
        import pdqhash

        hashes, quality = pdqhash.compute_dihedral(np.asarray(image))
        if quality < 50:
            return None
        return [np.packbits(h).tobytes().hex() for h in hashes]
    if alg in IMAGE_HASH:
        import imagehash

        value = getattr(imagehash, IMAGE_HASH[alg])(image)
        return [str(h) for h in value.segment_hashes] if alg == "crop" else [str(value)]
    if alg in CV_HASH:
        import cv2

        data = cv_hasher(alg).compute(
            cv2.cvtColor(np.asarray(image), cv2.COLOR_RGB2BGR)
        )
        return [data.tobytes().hex()]
    if alg == "blockhash":
        return [blockhash(image)]
    with tempfile.TemporaryDirectory() as tmp:
        path = str(Path(tmp) / "image.png")
        image.save(path)
        return native_image(alg, path)


def streams(path):
    metadata = json.loads(
        run([FFPROBE, "-v", "error", "-show_streams", "-of", "json", path])
    )
    return [
        s
        for s in metadata["streams"]
        if not s.get("disposition", {}).get("attached_pic")
    ]


def frame_images(path, kind):
    from PIL import Image, ImageOps

    if kind == "photo":
        with Image.open(path) as source:
            image = ImageOps.exif_transpose(source).convert("RGB")
            image.thumbnail((1024, 1024))
            yield 0, image
        return
    with tempfile.TemporaryDirectory() as directory:
        pattern = str(Path(directory) / "%08d.jpg")
        run(
            [
                FFMPEG,
                "-nostdin",
                "-loglevel",
                "error",
                "-i",
                path,
                "-map",
                "0:V:0",
                "-vf",
                "fps=1,scale=512:512:force_original_aspect_ratio=decrease",
                pattern,
            ]
        )
        for second, name in enumerate(sorted(Path(directory).glob("*.jpg"))):
            with Image.open(name) as image:
                yield second, image.convert("RGB")


def audio_tracks(path, directory):
    for stream in streams(path):
        if stream["codec_type"] == "audio":
            number = stream["index"]
            target = str(Path(directory) / f"track-{number}.wav")
            run(
                [
                    FFMPEG,
                    "-nostdin",
                    "-loglevel",
                    "error",
                    "-i",
                    path,
                    "-map",
                    f"0:{number}",
                    "-ac",
                    "1",
                    "-ar",
                    "16000",
                    "-c:a",
                    "pcm_s16le",
                    target,
                ]
            )
            yield number, target


def text_sources(item, tmp):
    if item.get("caption"):
        yield "caption", item["caption"]
    if item["kind"] in {"photo", "video"}:
        for second, image in frame_images(item["visual"], item["kind"]):
            source = str(Path(tmp) / "ocr.png")
            image.save(source)
            text = run(
                [
                    "tesseract",
                    source,
                    "stdout",
                    "-l",
                    os.getenv("PHOTOPRISM_OCR_LANGUAGES", "por+eng"),
                ]
            )
            yield f"OCR {second}s", text.decode()
    if item["kind"] in {"audio", "video"}:
        for track, path in audio_tracks(item["path"], tmp):
            output = str(Path(tmp) / "transcript")
            run(
                [
                    "whisper-cli",
                    "-m",
                    MODEL,
                    "-l",
                    "auto",
                    "-f",
                    path,
                    "-oj",
                    "-of",
                    output,
                ]
            )
            for part in json.loads(Path(output + ".json").read_text())["transcription"]:
                yield f"track {track} {part['offsets']['from'] / 1000:g}s", part["text"]


def cached_text(item, tmp):
    """Reuse local OCR and transcripts across the three text algorithms."""
    root = os.getenv("PP_SCAN_CACHE")
    revision = item.get("revision", "")
    if not root or not re.fullmatch(r"[a-f0-9]{64}", revision):
        return list(text_sources(item, tmp))
    directory = Path(root) / "text" / revision[:2]
    directory.mkdir(mode=0o700, parents=True, exist_ok=True)
    cache = directory / revision
    try:
        return json.loads(cache.read_bytes())
    except (FileNotFoundError, ValueError):
        records = list(text_sources(item, tmp))
        with tempfile.NamedTemporaryFile(dir=directory, delete=False) as staging:
            try:
                staging.write(json.dumps(records).encode())
                staging.close()
                os.replace(staging.name, cache)
            finally:
                Path(staging.name).unlink(missing_ok=True)
        return records


def text_print(alg, text):
    words = re.findall(r"\w+", unicodedata.normalize("NFKC", text).casefold())
    if len(words) < 3:
        return None
    shingles = [" ".join(words[i : i + 3]).encode() for i in range(len(words) - 2)]
    if alg == "minhash":
        from datasketch import MinHash

        signature = MinHash(num_perm=128, seed=1)
        signature.update_batch(shingles)
        return signature.hashvalues.tolist()
    if alg == "simhash":
        weights = [0] * 64
        for shingle in shingles:
            h = int.from_bytes(hashlib.blake2b(shingle, digest_size=8).digest(), "big")
            for bit in range(64):
                weights[bit] += 1 if h & 1 << bit else -1
        return [format(sum(1 << i for i, w in enumerate(weights) if w > 0), "016x")]
    return native_text(" ".join(words))


def binary_print(alg, path):
    if alg == "ssdeep":
        import ppdeep

        return ppdeep.hash_from_file(path)
    if alg == "sdhash":
        with tempfile.TemporaryDirectory() as tmp:
            source = Path(tmp) / "input"
            source.symlink_to(Path(path).resolve())
            return run(["sdhash", str(source)]).decode().strip()
    if alg == "tlsh":
        import tlsh

        h = tlsh.Tlsh()
        with open(path, "rb") as stream:
            for chunk in iter(lambda: stream.read(1 << 20), b""):
                h.update(chunk)
        try:
            h.final()
            return h.hexdigest()
        except ValueError:
            return None
    # Build the Lempel-Ziv dictionary, then retain the bottom 1024 phrase hashes.
    phrases = set()
    phrase = bytearray()
    with open(path, "rb") as stream:
        for chunk in iter(lambda: stream.read(1 << 20), b""):
            for byte in chunk:
                phrase.append(byte)
                digest = hashlib.blake2s(phrase, digest_size=8).digest()
                if digest not in phrases:
                    phrases.add(digest)
                    phrase.clear()
    return sorted(x.hex() for x in phrases)[:1024]


def fingerprint(alg, item):
    path, kind = item["path"], item["kind"]
    records = []

    def add(value, where):
        if value is not None and len(value):
            records.append([where, value])

    if alg in BINARY:
        add(binary_print(alg, path), "file")
    elif alg in IMAGE | {"vpdq"} and kind in {"photo", "video"}:
        for second, image in frame_images(item["visual"], kind):
            add(image_print(alg, image), str(second))
    elif alg in TEXT:
        with tempfile.TemporaryDirectory() as tmp:
            for where, text in cached_text(item, tmp):
                add(text_print(alg, text), where)
    elif alg in AUDIO and kind in {"audio", "video"}:
        with tempfile.TemporaryDirectory() as tmp:
            for track, wav in audio_tracks(path, tmp):
                if alg == "chromaprint":
                    value = json.loads(
                        run(["fpcalc", "-length", "0", "-raw", "-json", wav])
                    )["fingerprint"]
                elif alg == "audfprint":
                    from audfprint_analyze import Analyzer

                    value = [
                        [int(t), int(h)] for t, h in Analyzer().wavfile2hashes(wav)
                    ]
                else:
                    value = native_audio(wav)
                add(value, f"track {track}")
    elif alg in VIDEO and kind == "video":
        add(video_print(alg, path), "video")
    return records


def hamming(a, b):
    return (int(a, 16) ^ int(b, 16)).bit_count()


def subscore(alg, a, b):
    """Return normalized score, native score and evidence for two signature records."""
    if alg == "minhash":
        value = sum(x == y for x, y in zip(a, b)) / len(a)
    elif alg == "lzjd":
        aa, bb = set(a), set(b)
        sample = sorted(aa | bb)[:1024]
        value = sum(x in aa and x in bb for x in sample) / len(sample)
    elif alg == "ssdeep":
        import ppdeep

        score = ppdeep.compare(a, b)
        return score, score, ""
    elif alg == "tlsh":
        import tlsh

        distance = tlsh.diff(a, b)
        return 100 / (1 + distance / 100), distance, ""
    elif alg in {"radial-variance", "color-moment"}:
        import numpy as np

        dtype = "float64" if alg == "color-moment" else "uint8"
        left, right = [
            np.frombuffer(bytes.fromhex(h[0]), dtype=dtype).reshape(1, -1)
            for h in (a, b)
        ]
        native = cv_hasher(alg).compare(left, right)
        return (
            (100 / (1 + native) if alg == "color-moment" else max(0, native) * 100),
            native,
            "",
        )
    elif alg == "radon":
        import numpy as np

        x, y = np.array(a, dtype=float), np.array(b, dtype=float)
        x -= x.mean()
        y -= y.mean()
        norm = np.linalg.norm(x) * np.linalg.norm(y)
        value = (
            max(0, max(np.dot(x, np.roll(y, i)) for i in range(len(y))) / norm)
            if norm
            else 0
        )
    elif alg in {
        "chromaprint",
        "bark",
        "audfprint",
        "phash-video",
        "phash-text",
        "tmk",
        "sdhash",
        "mpeg7",
    }:
        return sequence_score(alg, a, b)
    elif alg == "crop":
        from imagehash import ImageMultiHash, hex_to_hash

        x, y = [ImageMultiHash([hex_to_hash(v) for v in z]) for z in (a, b)]
        matches, distance = x.hash_diff(y)
        value = (
            matches / max(len(a), len(b)) * (1 - distance / (matches * 64))
            if matches
            else 0
        )
    else:
        widths = 42 if alg == "colorhash" else 4 * len(a[0])
        distance, index = min((hamming(x, b[0]), i) for i, x in enumerate(a))
        detail = TRANSFORMS[index] if alg in {"pdq", "vpdq"} else ""
        return 100 * (1 - distance / widths), distance, detail
    return 100 * value, value, ""


def compare(alg, left, right):
    if alg == "vpdq":
        # Find consistent time offsets so a single common title card does not match a movie.
        offsets = collections.defaultdict(list)
        for t, a in left:
            for u, b in right:
                score, dist, _ = subscore(alg, a, b)
                if dist <= 31:
                    offsets[int(u) - int(t)].append((int(t), score))
        if not offsets:
            return 0, 0, ""
        offset, hits = max(offsets.items(), key=lambda pair: len(pair[1]))
        count = len(hits)
        coverage = count / min(len(left), len(right))
        return (
            100 * coverage,
            count,
            f"{min(t for t, _ in hits)}s, offset {offset}s, {count} frames",
        )
    best = (0, 0, "")
    for where, a in left:
        for other, b in right:
            score, native, note = subscore(alg, a, b)
            if math.isfinite(score) and score > best[0]:
                best = (min(100, score), native, f"{where} / {other} {note}".strip())
    return best


protocol = sys.stdout


def respond(value):
    print(
        json.dumps(value, allow_nan=False, separators=(",", ":")),
        file=protocol,
        flush=True,
    )


def serve(alg, minimum):
    prepare(alg)
    respond({"ready": True})
    entries = []
    for line in sys.stdin:
        item = json.loads(line)
        if item.get("match"):
            break
        try:
            value = item.get("data")
            if value is None:
                value = fingerprint(alg, item)
            if value:
                entries.append((item["uid"], value))
            respond({"data": value})
        except Exception as err:  # noqa: BLE001 - isolate per-file decoder failures.
            respond({"error": str(err)[:512]})
    else:
        return
    match_entries(alg, minimum, entries)
    respond({"done": True})


class Digest(C.Structure):
    _fields_ = [("id", C.c_void_p), ("coeffs", C.c_void_p), ("size", C.c_int)]


class TextPoint(C.Structure):
    _fields_ = [("hash", C.c_uint64), ("index", C.c_long)]


class TextMatch(C.Structure):
    _fields_ = [("first", C.c_long), ("second", C.c_long), ("length", C.c_uint32)]


@lru_cache
def native_library(alg):
    symbol = {
        "lib-dct": "ph_dct_imagehash",
        "lib-mh": "ph_mh_imagehash",
        "radon": "ph_image_digest",
        "phash-video": "ph_dct_videohash",
        "bark": "_Z12ph_audiohashPfiiRi",
        "phash-text": "ph_texthash",
    }[alg]
    lib = C.CDLL(ctypes.util.find_library("pHash") or "libpHash.so")
    getattr(lib, symbol)
    return lib


def pointer_values(fn, typ, length, args):
    fn.restype = C.POINTER(typ)
    ptr = fn(*args)
    if not ptr:
        return []
    try:
        return ptr[: length.value]
    finally:
        C.CDLL(None).free(C.cast(ptr, C.c_void_p))


def native_image(alg, path):
    lib = native_library(alg)
    if alg == "lib-dct":
        h = C.c_uint64()
        if lib.ph_dct_imagehash(os.fsencode(path), C.byref(h)) < 0:
            raise ValueError("pHash decode failed")
        return [format(h.value, "016x")]
    if alg == "lib-mh":
        n = C.c_int()
        data = pointer_values(
            lib.ph_mh_imagehash,
            C.c_ubyte,
            n,
            [os.fsencode(path), C.byref(n), C.c_float(2), C.c_float(1)],
        )
        return [bytes(data).hex()] if data else []
    result = Digest()
    if (
        lib.ph_image_digest(
            os.fsencode(path), C.c_double(1), C.c_double(1), C.byref(result), 180
        )
        < 0
    ):
        return []
    try:
        return list(C.string_at(result.coeffs, result.size))
    finally:
        C.CDLL(None).free(C.c_void_p(result.coeffs))


def native_audio(path):
    import numpy as np

    lib = native_library("bark")
    samples = np.frombuffer(
        run(
            [
                FFMPEG,
                "-v",
                "error",
                "-i",
                path,
                "-ac",
                "1",
                "-ar",
                "8000",
                "-f",
                "f32le",
                "-",
            ]
        ),
        dtype="<f4",
    )
    n = C.c_int()
    return pointer_values(
        lib._Z12ph_audiohashPfiiRi,
        C.c_uint32,
        n,
        [samples.ctypes.data_as(C.POINTER(C.c_float)), len(samples), 8000, C.byref(n)],
    )


def native_text(text):
    lib = native_library("phash-text")
    with tempfile.NamedTemporaryFile() as f:
        f.write(text.encode())
        f.flush()
        n = C.c_int()
        lib.ph_texthash.restype = C.POINTER(TextPoint)
        p = lib.ph_texthash(os.fsencode(f.name), C.byref(n))
        if not p:
            return []
        try:
            return [[p[i].hash, p[i].index] for i in range(n.value)]
        finally:
            C.CDLL(None).free(C.cast(p, C.c_void_p))


def video_print(alg, path):
    if alg == "phash-video":
        n = C.c_int()
        return pointer_values(
            native_library(alg).ph_dct_videohash,
            C.c_uint64,
            n,
            [os.fsencode(path), C.byref(n)],
        )
    if alg == "videohash":
        from PIL import Image
        from videohash import VideoHash

        # VideoHash 3 calls the Pillow alias removed in Pillow 10.
        if not hasattr(Image, "ANTIALIAS"):
            Image.ANTIALIAS = Image.Resampling.LANCZOS
        with tempfile.TemporaryDirectory() as tmp:
            source = Path(tmp) / "input.video"
            source.symlink_to(Path(path).resolve())
            value = VideoHash(path=str(source), storage_path=tmp + os.sep)
            return [format(int(value.hash, 2), "016x")]
    with tempfile.TemporaryDirectory() as tmp:
        if alg == "tmk":
            out = Path(tmp) / "video.tmk"
            # The upstream hasher invokes FFmpeg itself. Supply a controlled local filename.
            src = Path(tmp) / "input.video"
            src.symlink_to(path)
            run(
                [
                    "tmk-hash-video",
                    "-f",
                    shutil.which(FFMPEG),
                    "-i",
                    str(src),
                    "-o",
                    str(out),
                ]
            )
            return base64.b64encode(out.read_bytes()).decode()
        from xml.etree import ElementTree

        run(
            [
                FFMPEG,
                "-nostdin",
                "-v",
                "error",
                "-i",
                path,
                "-map",
                "0:V:0",
                "-vf",
                "fps=1,signature=format=xml:filename=signature.xml",
                "-f",
                "null",
                "-",
            ],
            cwd=tmp,
        )
        doc = ElementTree.parse(Path(tmp) / "signature.xml")
        return [
            f.find("{*}FrameSignature").text.strip()
            for f in doc.iterfind(".//{*}VideoFrame")
            if int(f.find("{*}FrameConfidence").text) > 0
        ]


def sequence_score(alg, a, b):
    if alg == "sdhash" or alg == "tmk":
        with tempfile.TemporaryDirectory() as tmp:
            x, y = Path(tmp) / "a", Path(tmp) / "b"
            if alg == "sdhash":
                x.write_text(a + "\n")
                y.write_text(b + "\n")
                row = run(["sdhash", "-c", "-t", "0", str(x), str(y)]).decode().strip()
                native = float(row.rsplit("|", 1)[1]) if row else 0
                return max(0, native), native, ""
            x.write_bytes(base64.b64decode(a))
            y.write_bytes(base64.b64decode(b))
            out = (
                run(["tmk-two-level-score", "--c1", "0", str(x), str(y)])
                .decode()
                .strip()
            )
            if not out:
                return 0, 0, ""
            first, second = map(float, out.split()[:2])
            return max(0, min(first, second)) * 100, second, f"level 1 {first:.3f}"
    if alg == "phash-text":
        lib = native_library(alg)
        x, y = [(TextPoint * len(v))(*(TextPoint(*p) for p in v)) for v in (a, b)]
        n = C.c_int()
        lib.ph_compare_text_hashes.restype = C.POINTER(TextMatch)
        matches = lib.ph_compare_text_hashes(x, len(x), y, len(y), C.byref(n))
        if not matches:
            return 0, 0, ""
        try:
            length = max((matches[i].length for i in range(n.value)), default=0)
            return (
                min(100, 100 * length / min(len(a), len(b))),
                length,
                "text landmarks",
            )
        finally:
            C.CDLL(None).free(C.cast(matches, C.c_void_p))
    if alg == "audfprint":
        times = collections.defaultdict(list)
        for t, h in a:
            times[h].append(t)
        offsets = collections.Counter(tb - ta for tb, h in b for ta in times.get(h, ()))
        if not offsets:
            return 0, 0, ""
        offset, count = offsets.most_common(1)[0]
        return (
            min(100, 100 * count / min(len(a), len(b))),
            count,
            f"offset {offset} hops",
        )
    if alg == "phash-video":
        x, y = [(C.c_uint64 * len(v))(*v) for v in (a, b)]
        fn = native_library(alg).ph_dct_videohash_dist
        fn.restype = C.c_double
        value = fn(x, len(a), y, len(b), 21)
        return value * 100, value, "keyframe sequence"
    if alg == "mpeg7":
        import numpy as np

        a, b = [
            np.array(
                [list(map(int, frame.split())) for frame in frames], dtype=np.int16
            )
            for frames in (a, b)
        ]
    # Align the shorter stream against the longer one. Audio subfingerprints are 32-bit words.
    short, long = (a, b) if len(a) <= len(b) else (b, a)
    best, offset = 0, 0
    for i in range(len(long) - len(short) + 1):
        if alg == "mpeg7":
            quality = 1 - abs(short - long[i : i + len(short)]).mean() / 2
        else:
            quality = 1 - sum(
                (v ^ w).bit_count() for v, w in zip(short, long[i : i + len(short)])
            ) / (32 * len(short))
        if quality > best:
            best, offset = quality, i
    return 100 * best, best, f"offset {offset} samples"


def hamming_candidates(entries, width, radius):
    """Find exact radius candidates by indexing disjoint bit ranges."""
    # If every range differed by at least two bits, the total would exceed the radius.
    count = radius // 2 + 1
    ranges = []
    for part in range(count):
        start = width * part // count
        size = width * (part + 1) // count - start
        ranges.append((start, (1 << size) - 1, [0] + [1 << i for i in range(size)], {}))
    for idx, (_, records) in enumerate(entries):
        for _, values in records:
            h = int(values[0], 16)
            for start, mask, _, buckets in ranges:
                buckets.setdefault((h >> start) & mask, []).append(idx)
    for idx, (_, records) in enumerate(entries):
        candidates = set()
        for _, variants in records:
            for variant in variants:
                h = int(variant, 16)
                for start, mask, flips, buckets in ranges:
                    block = (h >> start) & mask
                    for flip in flips:
                        candidates.update(
                            j for j in buckets.get(block ^ flip, ()) if j > idx
                        )
        yield idx, candidates


def match_entries(alg, minimum, entries):
    """Use an exact Hamming radius search for fixed-size hashes and verify each candidate pair."""
    fixed = (set(IMAGE_HASH) - {"crop"}) | {
        "blockhash",
        "blockmean-0",
        "blockmean-1",
        "lib-mh",
        "lib-dct",
        "marr-hildreth",
        "cv-average",
        "cv-phash",
        "pdq",
        "vpdq",
        "simhash",
        "videohash",
    }
    if minimum == 100 and alg in fixed - {"vpdq"}:
        index = collections.defaultdict(set)
        for idx, (_, records) in enumerate(entries):
            for _, values in records:
                index[values[0]].add(idx)
        for idx, (uid, records) in enumerate(entries):
            candidates = {
                j
                for _, variants in records
                for h in variants
                for j in index[h]
                if j > idx
            }
            emit_pairs(
                alg, minimum, uid, records, (entries[j] for j in sorted(candidates))
            )
    elif alg in {"minhash", "lzjd", "audfprint", "phash-text"}:
        # A positive match needs at least one shared landmark, phrase or permutation.
        index = collections.defaultdict(set)
        for idx, (uid, records) in enumerate(entries):
            keys = set()
            for _, values in records:
                if alg == "minhash":
                    # A matching signature must share a complete band when the number
                    # of bands exceeds its maximum number of unequal permutations.
                    size = len(values)
                    equal = max(1, math.ceil(minimum * size / 100 - 1e-9))
                    bands = size - equal + 1
                    for band in range(bands):
                        start = band * size // bands
                        end = (band + 1) * size // bands
                        keys.add((start, tuple(values[start:end])))
                elif alg == "lzjd":
                    keys.update(values)
                else:
                    keys.update(
                        point[1 if alg == "audfprint" else 0] for point in values
                    )
            candidates = {j for key in keys for j in index[key]}
            for j in sorted(candidates):
                left, previous = entries[j]
                emit_pairs(alg, minimum, left, previous, [(uid, records)])
            for key in keys:
                index[key].add(idx)
    elif alg in fixed and entries:
        width = 42 if alg == "colorhash" else 4 * len(entries[0][1][0][1][0])
        radius = (
            31 if alg == "vpdq" else math.floor((100 - minimum) * width / 100 + 1e-8)
        )
        if len(entries) > 128 and width // (radius // 2 + 1) >= 12:
            for i, candidates in hamming_candidates(entries, width, radius):
                uid, records = entries[i]
                emit_pairs(
                    alg, minimum, uid, records, (entries[j] for j in sorted(candidates))
                )
            return
        import numpy as np
        from scipy.spatial import cKDTree

        owners = []
        bases = []
        for i, (_, records) in enumerate(entries):
            for _, values in records:
                owners.append(i)
                bases.append(
                    bytes.fromhex(values[0])
                    if len(values[0]) % 2 == 0
                    else bytes.fromhex("0" + values[0])
                )
        unpack = lambda buf: np.unpackbits(np.frombuffer(buf, dtype=np.uint8))
        tree = cKDTree(np.array([unpack(buf) for buf in bases]))
        for i, (uid, records) in enumerate(entries):
            candidates = set()
            for _, variants in records:
                for h in variants:
                    bits = unpack(bytes.fromhex(h.zfill(len(bases[0]) * 2)))
                    width = 42 if alg == "colorhash" else 4 * len(h)
                    radius = (
                        31
                        if alg == "vpdq"
                        else math.floor((100 - minimum) * width / 100 + 1e-8)
                    )
                    candidates.update(
                        owners[j]
                        for j in tree.query_ball_point(bits, radius, p=1)
                        if owners[j] > i
                    )
            emit_pairs(
                alg, minimum, uid, records, (entries[j] for j in sorted(candidates))
            )
    else:
        for i, (uid, records) in enumerate(entries):
            emit_pairs(
                alg,
                minimum,
                uid,
                records,
                (entries[j] for j in range(i + 1, len(entries))),
            )


def emit_pairs(alg, minimum, uid, records, others):
    for other, values in others:
        score, native, note = compare(alg, records, values)
        if score >= minimum and score > 0:
            respond(
                {
                    "left": uid,
                    "right": other,
                    "score": score,
                    "native": native,
                    "detail": note,
                }
            )


if __name__ == "__main__":
    # Native libraries may print diagnostics directly to file descriptor 1.
    protocol = os.fdopen(os.dup(1), "w")
    os.dup2(2, 1)
    try:
        serve(sys.argv[1], float(sys.argv[2]))
    except Exception as error:  # noqa: BLE001 - report fatal worker errors over the protocol.
        respond({"error": str(error)[:512]})
        sys.exit(1)
