import { afterEach, describe, expect, it, vi } from "vitest";
import { shallowMount } from "@vue/test-utils";
import { nextTick } from "vue";
import api from "common/api";
import PhotoPairs from "page/library/photo-pairs.vue";

const endpoint = "similarity/pairs/photos";
const algorithms = [
  { ID: "dhash", Kind: "image", Minimum: 90 },
  { ID: "pdq", Kind: "image", Minimum: 88 },
  { ID: "crop", Kind: "image", Minimum: 70 },
  { ID: "sha1", Kind: "file", Minimum: 100 },
  { ID: "pdq-photo-in-video", Kind: "photo-in-video", Minimum: 88 },
];
const page = { Pairs: [], Next: "second", Coverage: {}, SourceReady: true };
let wrapper;

function panel(source = "file1") {
  wrapper = shallowMount({ ...PhotoPairs, render: () => null }, {
    props: { source, algorithms, ready: true },
    global: { mocks: { $config: { deny: () => false } } },
  });
  return wrapper.vm;
}

describe("Photo pairs", () => {
  afterEach(() => {
    wrapper?.unmount();
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it("defaults to one dHash vote and only lists algorithms for visual photo signatures", async () => {
    const post = vi.spyOn(api, "post").mockResolvedValue({ data: page });
    const vm = panel("");
    await nextTick();
    expect(vm.photoAlgorithms.map(a => a.ID)).toEqual(["dhash", "pdq", "crop"]);
    expect(post.mock.calls[0][0]).toBe(endpoint);
    expect(post.mock.calls[0][1]).toMatchObject({ Algorithms: ["dhash"], Quorum: 1, Minimum: { dhash: 90 }, Maximum: { dhash: 100 }, FileUID: "" });
  });

  it("drops a selection whose signatures are no longer available", async () => {
    vi.spyOn(api, "post").mockResolvedValue({ data: page });
    const vm = panel("");
    await nextTick();
    await wrapper.setData({ selected: ["pdq", "dhash"], quorum: 2 });
    await wrapper.setProps({ algorithms: [algorithms[0]] });
    expect(vm.selected).toEqual(["dhash"]);
    expect(vm.quorum).toBe(1);
    await wrapper.setProps({ algorithms: [] });
    expect(vm.filter.Algorithms).toEqual([]);
  });
  it("loads neighbors once the new source's available algorithms are known", async () => {
    const post = vi.spyOn(api, "post").mockResolvedValue({ data: page });
    const vm = panel("");
    await nextTick();
    vm.neighbors("file2");
    await wrapper.setProps({ ready: false, source: "file2", algorithms: [] });
    expect(post).toHaveBeenCalledTimes(1);
    await wrapper.setProps({ ready: true, algorithms: [algorithms[1]] });
    await nextTick();
    expect(post).toHaveBeenCalledTimes(2);
    expect(post.mock.calls[1][1]).toMatchObject({ Algorithms: ["pdq"], FileUID: "file2" });
    expect(vm.formatSize(2048)).toBe("2");
    expect(vm.formatScore(100)).toBe("100");
  });
  it("keeps the source file, ranges and quorum when paging, and resets after any filter change", async () => {
    const post = vi.spyOn(api, "post").mockResolvedValue({ data: page });
    const vm = panel();
    await nextTick();
    await wrapper.setData({ selected: ["dhash", "pdq", "crop"], quorum: 2, ranges: { dhash: [90.6, 99.2], pdq: [88, 97] }, stackMode: "unstacked" });
    await vm.search("");
    await vm.search("second", "next");
    expect(vm.history).toEqual([""]);
    await vm.previous();
    expect(vm.history).toEqual([]);
    const calls = post.mock.calls.slice(1).map(c => c[1]);
    expect(calls.map(query => query.Cursor)).toEqual(["", "second", ""]);
    for (const query of calls) {
      expect(query).toMatchObject({
        FileUID: "file1", Algorithms: ["dhash", "pdq", "crop"], Quorum: 2, Stack: "unstacked",
        Minimum: { dhash: 90.6, pdq: 88, crop: 70 }, Maximum: { dhash: 99.2, pdq: 97, crop: 100 },
      });
    }
    await vm.search("second", "next");
    vm.ranges.pdq = [50, 98];
    await nextTick();
    expect(vm.cursor).toBe("");
    expect(vm.history).toEqual([]);
    expect(vm.result).toBeNull();
    expect(vm.applied).toBeNull();
    await wrapper.setData({ selected: ["pdq"] });
    expect(vm.quorum).toBe(1);
    await wrapper.setData({ selected: [] });
    const count = post.mock.calls.length;
    await vm.search("");
    expect(post).toHaveBeenCalledTimes(count);
  });

  it("polls progress for the current request, aborts on filter change and ignores late pages", async () => {
    vi.useFakeTimers();
    let finish;
    const post = vi.spyOn(api, "post").mockImplementation(() => new Promise(resolve => {
      finish = resolve;
    }));
    const get = vi.spyOn(api, "get").mockResolvedValue({ data: { Processed: 23, Total: 150 } });
    const vm = panel();
    await nextTick();
    const [, { RequestID }, { signal }] = post.mock.calls[0];
    await vi.advanceTimersByTimeAsync(1500);
    expect(get).toHaveBeenCalledWith(endpoint + "/progress/" + RequestID, expect.objectContaining({ signal }));
    expect(vm.progress.Processed).toBe(23);
    await wrapper.setData({ stackMode: "stacked" });
    expect(signal.aborted).toBe(true);
    finish({ data: page });
    await Promise.resolve();
    await vi.advanceTimersByTimeAsync(2000);
    expect(vm.result).toBeNull();
    expect(vm.busy).toBe(false);
    expect(vm.progress).toBeNull();
    expect(get).toHaveBeenCalledTimes(1);
  });

  it("stacks the reviewed file pair with the same filters, revision and preferred photo", async () => {
    const post = vi.spyOn(api, "post").mockResolvedValue({ data: page });
    const vm = panel();
    await nextTick();
    const pair = {
      Left: { FileUID: "f1", UID: "p1", Hash: "aa", Width: 500, Height: 300, Size: 1000 },
      Right: { FileUID: "f2", UID: "p2", Hash: "bb", Width: 600, Height: 400, Size: 900 },
      Version: "rev",
    };
    await wrapper.setData({ selected: ["pdq", "dhash"], quorum: 2 });
    await vm.search("");
    const filter = vm.applied;
    vm.selectPair(pair);
    await vm.stackPair();
    expect(post).toHaveBeenCalledWith(endpoint + "/stack", {
      Filter: filter, Version: "rev", Left: "f1", Right: "f2", LeftHash: "aa", RightHash: "bb", Preferred: "p2",
    });
    await vm.search("second", "next");
    post.mockResolvedValueOnce({data:{Pairs:[pair], Next:""}})
      .mockResolvedValueOnce({data:{Stacks:1,Applied:1}});
    await vm.stackAll();
    expect(post).toHaveBeenCalledWith("similarity/review/batch", expect.objectContaining({
      Action:"combine", Pairs:[expect.objectContaining({Filter:filter, Left:"f1",Right:"f2",Version:"rev"})],
    }), {timeout:0});
    expect(vm.bulkResult.Stacks).toBe(1);
    vm.choose("rev",{Action:"skip"});
    await vm.resizePage(100);
    expect(vm.filter.Count).toBe(100);
    expect(vm.choices.rev.Action).toBe("skip");
    expect(vm.history).toEqual([]);
  });

  it("clears stale or hidden results on permission and cursor changes", async () => {
    const post = vi.spyOn(api, "post").mockResolvedValue({ data: { ...page, Coverage: { pdq: { Indexed: 8, Eligible: 9, Stale: 1 } } } });
    const vm = panel();
    await nextTick();
    await vm.search("");
    expect(vm.partialCoverage).toBe(true);
    post.mockRejectedValueOnce({ response: { status: 403, data: { error: "denied" } } });
    await vm.search("second", "next");
    expect(vm.result).toBeNull();
    expect(vm.history).toEqual([]);
    expect(vm.error).toBe("denied");
  });
});
