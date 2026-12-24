"""Oracle comparisons for the specialized on-demand photo worker."""
import itertools
import os
import unittest
from unittest.mock import Mock

import engine
import photo_special


class BatchTest(unittest.TestCase):
    def test_duplicate_pairs_are_scored_once_in_order(self):
        compare = Mock(side_effect=[(75, 0.75, "0 / 0"), (50, 0.5, "0 / 0")])
        request = {"Algorithm": "color-moment", "Rows": ["left", "right"],
                   "Pairs": [[0, 1], [1, 0], [0, 1]]}
        results = photo_special.score_batch({"compare": compare}, request)
        self.assertEqual([v["Score"] for v in results], [75, 50, 75])
        self.assertEqual(compare.call_count, 2)

    @unittest.skipUnless(os.getenv("PHOTOPRISM_TEST_SIMILARITY"), "requires similarity runtime")
    def test_against_scanner_with_extracted_photos(self):
        import numpy as np
        from PIL import Image

        pixels = np.random.default_rng(24).integers(0, 256, (96, 96, 3), dtype=np.uint8)
        base = Image.fromarray(pixels)
        images = [base, base.copy(), base.crop((10, 10, 86, 86)), base.transpose(Image.Transpose.ROTATE_90),
                  Image.fromarray(255 - pixels), Image.new("RGB", (96, 96))]
        for algorithm in sorted(photo_special.SUPPORTED):
            with self.subTest(algorithm=algorithm):
                rows = [[["0", engine.image_print(algorithm, pic)]] for pic in images]
                if algorithm == "radon":
                    # Zero norm is a valid comparable signature with a zero score.
                    rows.append([["0", [0] * 40]])
                    rng = np.random.default_rng(41)
                    for _ in range(12):
                        rows.append([["0", rng.integers(0, 256, 40).tolist()]])
                if algorithm == "crop":
                    rows.extend([[["0", ["0" * 16, "0" * 16, "f" * 16]]],
                                 [["0", ["0" * 16]]]])
                    # ImageHash's default segment cutoff includes 16, excludes 17.
                    rows.extend([[["0", [f"{(1 << bits) - 1:016x}"]]] for bits in (15, 16, 17)])
                pairs = list(itertools.product(range(len(rows)), repeat=2))
                batch = photo_special.score_batch(vars(engine), {"Algorithm": algorithm, "Rows": rows,
                                                                  "Pairs": pairs})
                for (a, b), hit in zip(pairs, batch, strict=True):
                    self.assertEqual((hit["Score"], hit["Native"], hit["Detail"]),
                                     engine.compare(algorithm, rows[a], rows[b]))


if __name__ == "__main__":
    unittest.main()
