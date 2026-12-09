import { afterEach, describe, expect, it, vi } from "vitest";
import api from "common/api";
import Similarity from "page/library/similarity.vue";

// context provides the filters and state used by the library page.
function context() {
  const vm = { $gettext: (s) => s, $config: { deny: () => false } };
  Object.assign(vm, Similarity.data.call(vm), Similarity.methods);
  vm.algorithms = [{ ID: "pdq", Minimum: 88 }];
  vm.selected = ["pdq", "dhash"];
  vm.minimum = { pdq: 88, dhash: 92 };
  vm.quorum = 2;
  return vm;
}

describe("Library similarity", () => {
  afterEach(() => vi.restoreAllMocks());
  it("previews using the chosen quorum and sends only the previewed versions on confirmation", async () => {
    const vm = context();
    const group = { Version: "reviewed", Members: [{ Copy: false }], Stacked: false };
    const post = vi.spyOn(api, "post").mockResolvedValue({ data: { Groups: [group], Pending: [], Total: 1 } });
    await vm.refresh(true);
    expect(post).toHaveBeenCalledTimes(1);
    expect(post.mock.calls[0]).toEqual(["similarity/groups", expect.objectContaining({ Minimum: vm.minimum, Quorum: 2 })]);
    vm.stackable = Similarity.computed.stackable.call(vm);
    await vm.apply();
    expect(post.mock.calls[1]).toEqual(["similarity/stacks", { Filter: vm.filter, Versions: ["reviewed"] }]);
  });
  it("searches by media type, order and page and reports missing scans", async () => {
    const vm = context();
    vm.kind = "audio";
    vm.order = "count";
    vm.page = 2;
    const post = vi.spyOn(api, "post").mockResolvedValue({ data: { Groups: [], Pending: ["pdq"], Total: 0 } });
    await vm.refresh(false, true);
    expect(post.mock.calls[0][1]).toMatchObject({ Kind: "audio", Order: "count", Quorum: 1, Offset: 25 });
    expect(vm.pending).toEqual(["pdq"]);
    vm.scan = vi.fn();
    await vm.runPending();
    expect(vm.scan).toHaveBeenCalledWith("pdq");
  });
  it("loads saved stacks independently of running a search", async () => {
    const vm = context();
    vi.spyOn(api, "get").mockResolvedValue({ data: { Groups: [{ Center: { UID: "p1" } }], Total: 1 } });
    await vm.showSaved();
    expect(vm.saved).toBe(true);
    expect(vm.groups[0].Center.UID).toBe("p1");
  });
});
