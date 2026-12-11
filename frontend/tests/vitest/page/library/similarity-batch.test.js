import { afterEach, expect, it, vi } from "vitest";
import api from "common/api";
import SimilarityBatch from "page/library/similarity-batch.vue";

afterEach(() => vi.restoreAllMocks());

it("applies the edited defaults only to selected versions", async () => {
  const choice = { Action: "sequence", Revision: "r" };
  const data = { Applied: 1, Skipped: 1, Reasons: { changed: 1 } };
  const post = vi.spyOn(api, "post").mockResolvedValue({ data });
  const vm = { ...SimilarityBatch.data(), choices: { first: choice, unrelated: choice },
    payload: { Versions: ["first", "second"] }, selectedAction: { id: "default" }, $emit: vi.fn() };
  await SimilarityBatch.methods.apply.call(vm);
  expect(post).toHaveBeenCalledWith("similarity/review/batch", {
    Versions: ["first", "second"], Action: "combine", Choices: { first: choice },
  }, { timeout: 0 });
  expect(vm.result).toEqual(data);
  expect(vm.$emit).toHaveBeenCalledWith("done");
});
