import { describe, expect, it } from "vitest";
import { nextFindingIndex } from "../../../../src/page/library/next-similarity-finding";

describe("next finding after a review", () => {
  it("keeps the next visible finding even when the page is reordered", () => {
    expect(nextFindingIndex(["b", "a", "c"], "a", ["b", "c"], 0)).toBe(0);
  });
  it("opens the replacement at the old position after a dismissal", () => {
    expect(nextFindingIndex(["a", "c"], "b", [], 1)).toBe(1);
  });
  it("skips a processed stack that stays in the results", () => {
    expect(nextFindingIndex(["a", "b"], "b", [], 1)).toBe(2);
  });
});
