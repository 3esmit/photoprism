"""Run with python -m unittest discover -s internal/similarity."""

import io
import os
import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

import engine
import worker


class CandidateTest(unittest.TestCase):
    def test_widening_pdq_reuses_only_known_pairs(self):
        # At 88% there is one exact pair. At 87% two more pairs qualify.
        prints = ["0" * 64, "0" * 64, f"{(1 << 32) - 1:064x}"]
        entries = [(uid, [["0", [value]]]) for uid, value in zip("abc", prints)]
        previous = '{"a":{"b":{"Score":100,"Native":0,"Detail":"previous evidence"}}}\n'
        with (
            patch("sys.stdin", io.StringIO(previous)),
            patch.object(engine, "respond") as sink,
            patch.object(engine, "compare", wraps=engine.compare) as score,
        ):
            emit = worker.with_published_scores(vars(engine), ["a", "b"])
            with patch.object(engine, "emit_pairs", emit):
                engine.match_entries("pdq", 87, entries)
            matches = [c.args[0] for c in sink.call_args_list if "score" in c.args[0]]
            self.assertEqual(score.call_count, 2)
            self.assertEqual([c.args[0]["lookup"] for c in sink.call_args_list if "lookup" in c.args[0]], [["a", "b"]])
            self.assertEqual([m["score"] for m in matches], [100, 87.5, 87.5])
            self.assertTrue(matches[0]["reused"])
            self.assertEqual(matches[0]["detail"], "previous evidence")

    def test_photo_in_video_pairs_only_compare_different_media(self):
        records = [["0", ["0000000000000000"]]]
        photos = [("photo-a", records), ("photo-b", records)]
        videos = [("video-a", records), ("video-b", records)]
        with patch.object(engine, "respond") as sink:
            worker.match_frames(vars(engine), "ahash", 100, photos, videos)
        self.assertEqual(
            {(call.args[0]["left"], call.args[0]["right"]) for call in sink.call_args_list},
            {("video-a", "photo-a"), ("video-a", "photo-b"),
             ("video-b", "photo-a"), ("video-b", "photo-b")},
        )

    def test_catalog_matches_go(self):
        import re

        go = Path(__file__).with_name("scan.go").read_text()
        catalog = set(
            re.findall(r'\{"([a-z0-9-]+)", "(?:file|image|text|audio|video)",', go)
        )
        self.assertEqual(
            catalog,
            {"sha1"}
            | engine.IMAGE
            | engine.VIDEO
            | engine.AUDIO
            | engine.TEXT
            | engine.BINARY,
        )

    def test_search_matches_exhaustive(self):
        records = [
            [["0", [h]]]
            for h in ["0000000000000000", "0000000000000001", "ffffffffffffffff"]
        ]
        entries = list(zip(["a", "b", "c"], records))
        for minimum, count in [(95, 1), (99, 0), (100, 0)]:
            with self.subTest(minimum=minimum), patch.object(engine, "respond") as sink:
                engine.match_entries("dhash", minimum, entries)
                self.assertEqual(sink.call_count, count)
        entries.append(("d", records[0]))
        with patch.object(engine, "respond") as sink:
            engine.match_entries("dhash", 100, entries)
            self.assertEqual(
                [(c.args[0]["left"], c.args[0]["right"]) for c in sink.call_args_list],
                [("a", "d")],
            )

    def test_partition_index_preserves_hamming_neighbors(self):
        import random

        rng = random.Random(42)
        hashes = [rng.getrandbits(64) for _ in range(150)]
        hashes[-1] = hashes[0] ^ 0x300030003
        entries = [(str(i), [["0", [format(h, "016x")]]]) for i, h in enumerate(hashes)]
        expected = {
            (str(i), str(j))
            for i, h in enumerate(hashes)
            for j in range(i + 1, len(hashes))
            if (h ^ hashes[j]).bit_count() <= 6
        }
        with patch.object(engine, "respond") as sink:
            engine.match_entries("dhash", 90, entries)
            self.assertEqual(
                {(c.args[0]["left"], c.args[0]["right"]) for c in sink.call_args_list},
                expected,
            )
        self.assertIn(("0", "149"), expected)

    def test_shared_landmarks(self):
        for alg, records in [
            (
                "minhash",
                [[["text", [1, 2, 3]]], [["text", [1, 2, 4]]], [["text", [4, 5, 6]]]],
            ),
            (
                "audfprint",
                [
                    [["track", [[0, 6], [1, 8]]]],
                    [["track", [[5, 6], [6, 8]]]],
                    [["track", [[1, 1]]]],
                ],
            ),
            (
                "lzjd",
                [
                    [["file", ["ab", "cd"]]],
                    [["file", ["ab", "ef"]]],
                    [["file", ["01"]]],
                ],
            ),
        ]:
            with self.subTest(algorithm=alg), patch.object(engine, "respond") as sink:
                engine.match_entries(alg, 30, list(zip("abc", records)))
                self.assertEqual(
                    [
                        (c.args[0]["left"], c.args[0]["right"])
                        for c in sink.call_args_list
                    ],
                    [("a", "b")],
                )


@unittest.skipUnless(
    os.getenv("PHOTOPRISM_TEST_SIMILARITY") == "1",
    "requires installed similarity runtime",
)
class MediaTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.temp = tempfile.TemporaryDirectory()
        cls.addClassCleanup(cls.temp.cleanup)
        cls.folder = Path(cls.temp.name)
        cls.clip = cls.folder / "film with spaces.mp4"
        cls.photo = cls.folder / "still.png"
        cls.audio = cls.folder / "track.flac"
        cmd = [engine.FFMPEG, "-nostdin", "-loglevel", "error"]
        subprocess.run(
            cmd
            + [
                "-f",
                "lavfi",
                "-i",
                "testsrc2=size=320x240:rate=15:duration=12",
                "-f",
                "lavfi",
                "-i",
                "aevalsrc=sin(2*PI*(200+20*t)*t)+0.2*sin(2*PI*803*t):s=16000:d=12",
                "-c:v",
                "mpeg4",
                "-c:a",
                "aac",
                "-shortest",
                str(cls.clip),
            ],
            check=True,
        )
        subprocess.run(
            cmd + ["-i", str(cls.clip), "-frames:v", "1", str(cls.photo)], check=True
        )
        subprocess.run(cmd + ["-i", str(cls.clip), "-vn", str(cls.audio)], check=True)

    def item(self, path, kind):
        return {
            "uid": kind,
            "kind": kind,
            "path": str(path),
            "visual": str(path),
            "caption": "a picture of the beautiful blue square moving across the film "
            * 8,
        }

    def test_all_extractors(self):
        for alg in sorted(
            engine.IMAGE | engine.AUDIO | engine.VIDEO | engine.TEXT | engine.BINARY
        ):
            with self.subTest(algorithm=alg):
                engine.prepare(alg)
                item = (
                    self.item(self.clip, "video")
                    if alg in engine.VIDEO | engine.AUDIO
                    else self.item(self.photo, "photo")
                )
                signatures = engine.fingerprint(alg, item)
                self.assertTrue(signatures)
                other = (
                    engine.fingerprint(alg, self.item(self.audio, "audio"))
                    if alg in engine.AUDIO
                    else signatures
                )
                self.assertGreaterEqual(
                    engine.compare(alg, signatures, signatures)[0], 99
                )
                minimum = 50 if alg == "audfprint" else 90
                self.assertGreaterEqual(
                    engine.compare(alg, signatures, other)[0], minimum
                )
                with patch.object(engine, "respond") as sink:
                    engine.match_entries(
                        alg, minimum, [("a", signatures), ("b", other)]
                    )
                    self.assertEqual(sink.call_count, 1)

    def test_mirrored_image(self):
        from PIL import Image, ImageOps

        with Image.open(self.photo) as original:
            image = original.convert("RGB")
            a = engine.image_print("pdq", image)
            b = engine.image_print("pdq", ImageOps.mirror(image))
            score, distance, transform = engine.subscore("pdq", a, b)
            self.assertGreaterEqual(score, 99)
            self.assertLessEqual(distance, 2)
            self.assertIn("reflect", transform)
