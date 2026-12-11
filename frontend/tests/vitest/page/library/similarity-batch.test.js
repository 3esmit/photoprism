import { afterEach, expect, it, vi } from "vitest";
import api from "common/api";
import SimilarityBatch from "page/library/similarity-batch.vue";

afterEach(() => vi.restoreAllMocks());

it("revalidates each default action and reports individual failures", async () => {
  const reviews = [{ Version: "first" }, { Version: "second" }];
  const post = vi.spyOn(api, "post")
    .mockResolvedValueOnce({ data: { Selected: ["a", "b"], Revision: "revision" } })
    .mockResolvedValueOnce({ data: {} })
    .mockRejectedValueOnce(new Error("changed"));
  const vm = {
    ...SimilarityBatch.data(),
    reviews,
    selectedAction: { id: "default" },
    $emit: vi.fn(),
  };
  await SimilarityBatch.methods.apply.call(vm);
  expect(post).toHaveBeenCalledTimes(3);
  expect(post.mock.calls[1][1]).toEqual({
    Version: "first", Selected: ["a", "b"], Revision: "revision", Action: "default",
  });
  expect(vm.result).toEqual({ Applied: 1, Skipped: 1, Reasons: { changed: 1 } });
  expect(vm.$emit).toHaveBeenCalledWith("done");
});
