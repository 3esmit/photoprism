import { afterEach, describe, expect, it, vi } from "vitest";
import api from "common/api";
import Pairs from "page/library/dhash-pairs.vue";

function panel() {
  return { ...Pairs.data.call({ source: "file1" }), ...Pairs.methods };
}

describe("dHash pairs", () => {
  afterEach(() => vi.restoreAllMocks());

  it("keeps the selected file and threshold when paging in either direction", async () => {
    const post = vi.spyOn(api, "post").mockResolvedValue({ data: { Pairs: [], Next: "abc" } });
    const vm = panel();
    vm.minimum = 90.6;
    await vm.search("");
    await vm.search("abc", "next");
    expect(vm.history).toEqual([""]);
    await vm.search("", "previous");
    expect(vm.history).toEqual([]);
    expect(post.mock.calls.map(call => call[1].Cursor)).toEqual(["", "abc", ""]);
    expect(post.mock.calls[1][1]).toMatchObject({ Minimum: 90.6, FileUID: "file1" });
  });

  it("discards an in-flight page after a filter change", async () => {
    let finish;
    vi.spyOn(api, "post").mockImplementation(() => new Promise(resolve => {
      finish = resolve;
    }));
    const vm = panel();
    const loading = vm.search("");
    vm.reset();
    finish({ data: { Pairs: ["old"] } });
    await loading;
    expect(vm.result).toBeNull();
    expect(vm.busy).toBe(false);
  });
});
