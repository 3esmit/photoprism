import { afterEach, describe, expect, it, vi } from "vitest";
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
    expect(post.mock.calls[0]).toEqual(["similarity/groups", expect.objectContaining({ Minimum: vm.minimum, Quorum: 2 })]);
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
});
