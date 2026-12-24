import { afterEach, describe, expect, it, vi } from "vitest";
import { flushPromises, shallowMount } from "@vue/test-utils";
import api from "common/api";
import Similarity from "page/library/similarity.vue";

// context provides the filters and state used by the library page.
function context() {
  const vm = { $gettext: (s) => s, $config: { deny: () => false } };
  Object.assign(vm, Similarity.data.call(vm), Similarity.methods);
  for (const name of ["availabilityScope","availabilityReady","searchAlgorithms", "searchAlgorithmIds", "algorithmGroups", "photoVariantIds"]) {
    Object.defineProperty(vm, name, { get: () => Similarity.computed[name].call(vm) });
  }
  vm.algorithms = [{ ID: "pdq", Minimum: 88 }];
  vm.loadedScope = "groups/all";
  vm.availableIds = ["pdq","dhash"];
  vm.selected = ["pdq", "dhash"];
  vm.minimum = { pdq: 88, dhash: 92 };
  vm.quorum = 2;
  return vm;
}

describe("Library similarity", () => {
  afterEach(() => vi.restoreAllMocks());
  it("groups photo, video and audio variants without merging distinct extractors", () => {
    const vm = context();
    vm.algorithms = ["sha1", "ahash", "phash", "ssdeep", "phash-video", "ssdeep-video", "ssdeep-audio", "ahash-photo-in-video"].map(ID => ({ ID }));
    vm.availableIds=vm.algorithms.map(a => a.ID);
    vm.selected = ["sha1", "ahash"];
    const groups = Similarity.computed.algorithmGroups.call(vm);
    const variants = Object.fromEntries(groups.map(g => [g.id, g.children.map(a => a.ID)]));
    expect(variants).toEqual({
      sha1: ["sha1"],
      ahash: ["ahash", "ahash-photo-in-video"],
      phash: ["phash"],
      ssdeep: ["ssdeep", "ssdeep-video", "ssdeep-audio"],
      "phash-video": ["phash-video"],
    });
    const ahash = groups.find(g => g.id === "ahash");
    expect(ahash).toMatchObject({ allSelected: false, someSelected: true });
    vm.selectGroup(ahash, true);
    expect(vm.selected).toEqual(["sha1", "ahash", "ahash-photo-in-video"]);
    expect(Similarity.computed.algorithmGroups.call(vm).find(g => g.id === "ahash").allSelected).toBe(true);
    vm.toggleExpanded(ahash.id);
    expect(vm.collapsed).toEqual(["ahash"]);
    expect(vm.selected).toEqual(["sha1", "ahash", "ahash-photo-in-video"]);
    vm.toggleExpanded(ahash.id);
    expect(vm.collapsed).toEqual([]);
    vm.selectGroup(ahash, false);
    expect(vm.selected).toEqual(["sha1"]);
  });
  it("keeps a separate algorithm selection per media classification", async () => {
    const vm = context();
    vm.algorithms = [
      { ID: "sha1", Kind: "file" },
      { ID: "pdq", Kind: "image" },
      { ID: "ahash", Kind: "image" },
      { ID: "vpdq", Kind: "video" },
      { ID: "chromaprint", Kind: "audio" },
      { ID: "pdq-photo-in-video", Kind: "photo-in-video" },
    ];
    vm.selected = ["ahash"];
    vm.minimum = { "pdq-photo-in-video": 88 };
    const byKind = { video:["sha1","vpdq","chromaprint"], "photo-in-video":["pdq-photo-in-video"], all:["sha1","pdq","ahash"] };
    vi.spyOn(api, "get").mockImplementation(async (_, {params}) => ({data: byKind[params.kind]}));
    vm.kind = "video";
    Similarity.watch.kind.call(vm, "video", "all");
    await vm.loadAvailability();
    expect([...vm.searchAlgorithmIds]).toEqual(["sha1", "vpdq", "chromaprint"]);
    expect(vm.selected).toEqual(["sha1", "vpdq"]);
    vm.selected = ["vpdq"];
    vm.kind = "photo-in-video";
    Similarity.watch.kind.call(vm, "photo-in-video", "video");
    await vm.loadAvailability();
    expect(vm.selected).toEqual(["pdq-photo-in-video"]);
    Similarity.watch.selected.call(vm);
    expect(Similarity.computed.canStack.call(vm)).toBe(false);
    const post = vi.spyOn(api, "post").mockResolvedValue({ data: { Groups: [], Pending: [], Total: 0 } });
    await vm.refresh(false);
    expect(post.mock.calls[0][1]).toMatchObject({ Kind: "all", Quorum: 1, Minimum: { "pdq-photo-in-video": 88 } });
    vm.kind = "video";
    Similarity.watch.kind.call(vm, "video", "photo-in-video");
    await vm.loadAvailability();
    expect(vm.selected).toEqual(["vpdq"]);
    vm.kind = "all";
    Similarity.watch.kind.call(vm, "all", "video");
    await vm.loadAvailability();
    expect(vm.selected).toEqual(["ahash"]);
  });
  it("previews using the chosen quorum and sends only the previewed versions on confirmation", async () => {
    const vm = context();
    const group = { Version: "reviewed", Members: [{ Copy: false }], Stacked: false };
    const post = vi.spyOn(api, "post").mockResolvedValue({ data: { Groups: [group], Pending: [], Total: 1 } });
    await vm.refresh(true);
    expect(post).toHaveBeenCalledTimes(1);
    expect(post.mock.calls[0]).toEqual(["similarity/groups", expect.objectContaining({ Minimum: vm.minimum, Quorum: 2 }), { signal: expect.any(AbortSignal) }]);
    vm.stackable = Similarity.computed.stackable.call(vm);
    vm.preferred.reviewed = "selected";
    await vm.apply();
    expect(post.mock.calls[1]).toEqual(["similarity/stacks", { Filter: vm.filter, Versions: ["reviewed"], Preferred: { reviewed: "selected" } }]);
  });
  it("applies the required confirmations and score ranges to ordinary searches and pagination", async () => {
    const vm = context();
    vm.kind = "audio";
    vm.loadedScope = "groups/audio";
    vm.order = "count";
    vm.page = 2;
    vm.searchMinimum.pdq = 91.5;
    vm.searchMaximum.pdq = 98;
    const post = vi.spyOn(api, "post").mockResolvedValue({ data: { Groups: [], Pending: ["pdq"], Total: 0 } });
    await vm.refresh(false, true);
    expect(post.mock.calls[0][1]).toMatchObject({ Kind: "audio", Order: "count", Quorum: 2, Offset: 25, Minimum: { pdq: 91.5, dhash: 92 }, Maximum: { pdq: 98, dhash: 100 } });
    expect(vm.pending).toEqual(["pdq"]);
    vm.scan = vi.fn();
    await vm.runPending();
    expect(vm.scan).toHaveBeenCalledWith("pdq", 91.5);
  });
  it("loads saved stacks independently of running a search", async () => {
    const vm = context();
    vi.spyOn(api, "get").mockResolvedValue({ data: { Groups: [{ Center: { UID: "p1" } }], Total: 1 } });
    await vm.showSaved();
    expect(vm.saved).toBe(true);
    expect(vm.groups[0].Center.UID).toBe("p1");
  });
  it("overlaps the default search with availability and only shows results for available algorithms", async () => {
    let finish;
    const catalog = { Jobs: {}, Algorithms: [{ ID: "sha1", Minimum: 100 }, { ID: "pdq", Minimum: 88 }], Settings: [{ Algorithm: "pdq", Minimum: 91 }] };
    const get = vi.spyOn(api, "get").mockResolvedValueOnce({ data: catalog })
      .mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
    const post = vi.spyOn(api, "post").mockResolvedValueOnce({ data: { Groups: [{ Version: "stale" }], Total: 1 } })
      .mockResolvedValueOnce({ data: { Groups: [{ Version: "current" }], Total: 1 } });
    const wrapper = shallowMount({ ...Similarity, render: () => null }, {
      global: { mocks: { $gettext: s => s, $config: { deny: () => false } } },
    });
    try {
      expect(get.mock.calls.map(([url]) => url)).toEqual(["similarity", "similarity/algorithms"]);
      await flushPromises();
      expect(post.mock.calls[0][1].Minimum).toEqual({ sha1: 100, pdq: 91 });
      expect(wrapper.vm.groups).toEqual([]);
      finish({ data: ["sha1"] });
      await flushPromises();
      expect(post.mock.calls[0][2].signal.aborted).toBe(true);
      expect(post.mock.calls[1][1].Minimum).toEqual({ sha1: 100 });
      expect(wrapper.vm.groups).toEqual([{ Version: "current" }]);
      expect(wrapper.vm.busy).toBe(false);
    } finally {
      wrapper.unmount();
    }
  });
  it("aborts superseded pages and discards late failures and filtered results", async () => {
    const vm = context();
    let reject, finish;
    const post = vi.spyOn(api, "post")
      .mockImplementationOnce(() => new Promise((_, fail) => { reject = fail; }))
      .mockResolvedValueOnce({ data: { Groups: [{ Version: "second" }], Total: 60 } })
      .mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
    const first = vm.refresh(false);
    vm.page = 2;
    await vm.refresh(false, true);
    expect(post.mock.calls[0][2].signal.aborted).toBe(true);
    reject(new Error("stale"));
    await first;
    expect(vm.error).toBe("");
    expect(vm.groups[0].Version).toBe("second");
    vm.page = 3;
    const pending = vm.refresh(false, true);
    Similarity.watch.options.call(vm);
    finish({ data: { Groups: [{ Version: "third" }], Total: 60 } });
    await pending;
    expect(post.mock.calls[2][2].signal.aborted).toBe(true);
    expect(vm.page).toBe(1);
    expect(vm.groups).toEqual([]);
    expect(vm.filter).toBeNull();
    expect(vm.busy).toBe(false);
  });
  it("keeps pagination in sync after cancellation and clears results on permission changes", async () => {
    const vm = context();
    let finish;
    vi.spyOn(api, "post").mockResolvedValueOnce({ data: { Groups: [{ Version: "second" }], Total: 60 } })
      .mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }))
      .mockRejectedValueOnce({ response: { status: 403, data: { error: "denied" } } });
    vm.page = 2;
    await vm.refresh(false, true);
    const resize = vm.resizePage(100);
    vm.cancelSearch();
    finish({ data: { Groups: [], Total: 0 } });
    await resize;
    expect(vm.page).toBe(2);
    expect(vm.count).toBe(25);
    expect(vm.groups[0].Version).toBe("second");
    await vm.refresh(false, true);
    expect(vm.groups).toEqual([]);
    expect(vm.filter).toBeNull();
    expect(vm.error).toBe("denied");
  });
  it("only refreshes results after a selected scan finishes", async () => {
    const vm = context();
    vm.searched = true;
    vm.jobs = { crop: { State: "running" }, pdq: { State: "running" } };
    vm.loadAvailability = vi.fn();
    vm.refresh = vi.fn();
    vi.spyOn(api, "get").mockResolvedValueOnce({ data: { Jobs: { pdq: { State: "running" } } } })
      .mockResolvedValueOnce({ data: { Jobs: {} } });
    await vm.status(false);
    expect(vm.refresh).not.toHaveBeenCalled();
    await vm.status(false);
    expect(vm.refresh).toHaveBeenCalledExactlyOnceWith(false, true);
  });
});
