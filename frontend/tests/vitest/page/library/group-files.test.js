import { afterEach, describe, expect, it, vi } from "vitest";
import { flushPromises, mount } from "@vue/test-utils";
import api from "common/api";
import GroupFiles from "page/library/group-files.vue";
import ReviewSuggestion from "page/library/review-suggestion.vue";
import Similarity from "page/library/similarity.vue";

// finding builds a center and a configurable number of eligible members.
function finding(size) {
  const [Center, ...Members] = Array.from({ length: size + 1 }, (_, i) => ({
    UID: "p" + i, FileUID: "f" + i, Hash: "hash" + i, Name: "image-" + i + ".jpg", Kind: "photo",
    Size: 1024, Width: 640, Height: 480, Evidence: [{ Algorithm: "colorhash", Score: 100, Native: 0 }],
  }));
  return { Center, Members, Version: "version" };
}

describe("Group files", () => {
  let wrapper;
  afterEach(() => {
    wrapper?.unmount();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it("limits thumbnails, explains the full selection and leaves all files in the action", async () => {
    const group = finding(2000);
    wrapper = mount(GroupFiles, { props: { group, index: 0, selected: true, selectable: true } });
    expect(wrapper.findAll("li")).toHaveLength(11);
    expect(wrapper.findAll("img")).toHaveLength(11);
    expect(wrapper.get("li").text()).toContain("image-0.jpg");
    expect(wrapper.get("[role=status]").text()).toContain("11 / 2001");
    expect(wrapper.get("[role=status]").text()).toContain("Selected");
    expect(wrapper.get("[role=status]").text()).toContain("eligible files");
    expect(wrapper.get("button").text()).toContain("1990");
    expect(wrapper.get("button").attributes("aria-controls")).toBe(wrapper.get("ul").attributes("id"));
    await wrapper.get("button").trigger("click");
    expect(wrapper.findAll("img")).toHaveLength(21);
    expect(wrapper.get("button").text()).toContain("1980");
    expect(Similarity.computed.checkedGroups.call({ groups: [group], selectedFindings: ["version"] })[0].Members).toHaveLength(2000);
    expect(Similarity.methods.eligibleMembers.call({ quorum: 1 }, group)).toHaveLength(2000);
    await wrapper.setProps({ selected: false });
    expect(wrapper.findAll("img")).toHaveLength(21);
    expect(wrapper.get("[role=status]").text()).toContain("Not selected");
  });

  it("reveals the final partial page, resets on a changed group and shows small groups in full", async () => {
    wrapper = mount(GroupFiles, { props: { group: finding(12), index: 1, preferred: "p12" } });
    expect(wrapper.findAll("img")[0].attributes("loading")).toBe("lazy");
    await wrapper.get("button").trigger("click");
    expect(wrapper.findAll("img")).toHaveLength(13);
    expect(wrapper.find("button").exists()).toBe(false);
    expect(wrapper.text()).toContain("Default Photo");
    await wrapper.setProps({ group: finding(25) });
    expect(wrapper.findAll("img")).toHaveLength(11);
    await wrapper.setProps({ group: finding(2), showHash: true });
    expect(wrapper.findAll("img")).toHaveLength(3);
    expect(wrapper.find("button").exists()).toBe(false);
    expect(wrapper.text()).toContain("1 KB · 640 × 480");
    expect(wrapper.text()).toContain("SHA-1 hash2");
  });

  it("only mounts the full picker and metadata when requested, including initially hidden files", async () => {
    const group = finding(20);
    const items = [group.Center, ...group.Members];
    vi.stubGlobal("IntersectionObserver", undefined);
    vi.spyOn(api, "post").mockResolvedValue({ data: {
      CanStack: true, Default: "stack", PreferredUID: "p20", Selected: items.map(item => item.UID),
      Captures: [{ FileUID: "f20", PhotoIso: 125 }], Revision: "review",
    } });
    wrapper = mount(ReviewSuggestion, { props: { items, review: { Version: group.Version } } });
    await flushPromises();
    expect(wrapper.findAll("details div")).toHaveLength(0);
    expect(wrapper.findAll("select")).toHaveLength(1);
    expect(wrapper.get("button").text()).toContain("image-20.jpg");
    await wrapper.get("button").trigger("click");
    const picker = wrapper.findAll("select")[1];
    expect(picker.findAll("option")).toHaveLength(21);
    expect(picker.element.value).toBe("p20");
    await picker.setValue("p19");
    expect(wrapper.emitted("choose")[0][0].Preferred).toBe("p19");
    const details = wrapper.get("details");
    details.element.open = true;
    await details.trigger("toggle");
    expect(details.findAll("div")).toHaveLength(21);
    expect(details.text()).toContain("ISO 125");
  });
});
