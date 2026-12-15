import { afterEach, describe, expect, it, vi } from "vitest";
import { flushPromises, mount } from "@vue/test-utils";
import api from "common/api";
import Library from "page/library.vue";
import Groups from "page/library/similarity.vue";
import Pairs from "page/library/photo-pairs.vue";
import Compare from "page/library/similarity-compare.vue";
import Suggestion from "page/library/review-suggestion.vue";
import DeferredResult from "page/library/deferred-result.vue";

const algorithms = [
  { ID: "sha1", Kind: "file", Minimum: 100 },
  { ID: "pdq", Kind: "image", Minimum: 88 },
  { ID: "dhash", Kind: "image", Minimum: 90 },
];

// results returns matching group and direct pair fixtures for each row.
function results() {
  const pairs = Array.from({ length: 25 }, (_, i) => ({
    Left: { UID: "p" + i, Name: "file_" + i + ".jpg", Kind: "photo", FileUID: "f" + i, Hash: "hash" + i },
    Right: { UID: "x" + i, Name: "alt_" + i + ".jpg", Kind: "photo", FileUID: "new" + i, Hash: "other" + i },
    Version: "version" + i, Votes: [{ Algorithm: "pdq", Score: 98, Native: 4 }], Score: 98,
  }));
  const groups = pairs.map(({ Left, Right, Version, Votes }) => ({
    Center: Left, Members: [{ ...Right, Evidence: Votes }], Version,
  }));
  return { pairs, groups };
}

describe("Deferred similarity controls", () => {
  let wrapper;
  afterEach(() => {
    wrapper?.unmount();
    wrapper = null;
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });
  it("skips the library tab transition when entering duplicates", () => {
    const tabs = [{ name: "library_index" }, { name: "library_similarity" }];
    expect(Library.computed.tabTransition.call({ tabs, active: 0 })).toBeUndefined();
    expect(Library.computed.tabTransition.call({ tabs, active: 1 })).toBe(false);
  });
  it("reveals nearby controls once and disconnects the observer", async () => {
    let intersect;
    const disconnect = vi.fn();
    vi.stubGlobal("IntersectionObserver", class {
      constructor(callback) {
        intersect = callback;
      }
      observe() {}
      disconnect = disconnect;
    });
    wrapper = mount(DeferredResult);
    expect(wrapper.vm.ready).toBe(false);
    intersect([{ isIntersecting: false }]);
    expect(wrapper.vm.ready).toBe(false);
    intersect([{ isIntersecting: true }]);
    expect(wrapper.vm.ready).toBe(true);
    await wrapper.vm.reveal();
    expect(disconnect).toHaveBeenCalledTimes(1);
  });
  it("mounts all controls when intersection events are unavailable", () => {
    vi.stubGlobal("IntersectionObserver", undefined);
    wrapper = mount(DeferredResult);
    expect(wrapper.vm.ready).toBe(true);
  });
  for (const component of [Groups, Pairs]) {
    it(component.name + " keeps all files and selections available and navigates directly to deferred comparisons", async () => {
      vi.stubGlobal("IntersectionObserver", class {
        observe() {}
        disconnect() {}
        unobserve() {}
      });
      const { pairs, groups } = results();
      const opened = vi.spyOn(Compare.methods, "open").mockImplementation(() => {});
      vi.spyOn(api, "get").mockImplementation(async url => ({
        data: url === "similarity" ? { Algorithms: algorithms, Jobs: {}, Settings: [{ Algorithm: "pdq", Minimum: 88 }] } : ["sha1", "pdq", "dhash"],
      }));
      vi.spyOn(api, "post").mockImplementation(async url => ({
        data: url === "similarity/groups" ? { Groups: groups, Total: 20000 } : { Pairs: pairs, Next: "more" },
      }));
      wrapper = mount(component, { props: component === Pairs ? { algorithms, ready: true } : {} });
      await flushPromises();
      const cards = wrapper.findAll(".similarity-result-card");
      expect(cards).toHaveLength(25);
      expect(cards[24].text()).toContain("alt_24.jpg");
      expect(wrapper.findAllComponents(Compare)).toHaveLength(2);
      expect(wrapper.findAllComponents(Suggestion)).toHaveLength(2);
      if (component === Pairs) {
        wrapper.vm.checkAllPairs(true);
      } else {
        wrapper.vm.checkAllGroups(true);
      }
      await wrapper.vm.$nextTick();
      expect(wrapper.vm.selectedFindings).toHaveLength(25);
      expect(cards[24].get("input").element.checked).toBe(true);
      await wrapper.vm.moveComparison(23, 1);
      expect(opened).toHaveBeenCalledTimes(1);
      expect(opened.mock.contexts[0].items[0].FileUID).toBe("f24");
      expect(wrapper.findAllComponents(Compare)).toHaveLength(3);
      await cards[8].trigger("focusin");
      expect(wrapper.findAllComponents(Compare)).toHaveLength(4);
      expect(wrapper.vm.selectedFindings).toHaveLength(25);
    });
  }
});
