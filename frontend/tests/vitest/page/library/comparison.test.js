import { describe, expect, it, vi } from "vitest";
import Groups from "page/library/similarity.vue";
import Range from "page/library/score-range.vue";
import Compare from "page/library/similarity-compare.vue";
import Pairs from "page/library/photo-pairs.vue";
import api from "common/api";

describe("Similarity review", () => {
  it("uses the applied search quorum for bulk stacking", async () => {
    const filter={Minimum:{sha1:100,pdq:90},Maximum:{sha1:100,pdq:99},Offset:25,Count:25,Quorum:2};
    const post=vi.spyOn(api,"post")
      .mockResolvedValueOnce({data:{Groups:[{Version:"first"}],Total:2}})
      .mockResolvedValueOnce({data:{Groups:[{Version:"second"}],Total:2}})
      .mockResolvedValueOnce({data:{Applied:1,Sequences:1,Skipped:1}});
    const choices = {first:{Action:"skip"},other:{Action:"skip"}};
    const vm={busy:false, filter, choices, preview:false, refresh:vi.fn(), failure:vi.fn()};
    await Groups.methods.stackAll.call(vm);
    expect(post.mock.calls[0][1]).toMatchObject({Quorum:2, Offset:0});
    expect(post.mock.calls[1][1]).toMatchObject({Quorum:2, Offset:1});
    expect(post.mock.calls[2][1]).toEqual({Filter:filter, Confirmations:2, Versions:["first","second"], Action:"combine", Choices:{first:choices.first}});
    expect(vm.bulkResult.Sequences).toBe(1);
    post.mockRestore();
  });
  it("keeps SHA-1 fixed at 100 percent", () => {
    expect(Groups.methods.threshold.call({searchMinimum:{sha1:45},minimum:{sha1:60}},"sha1")).toBe(100);
  });
  it("formats PhotoPrism locale codes with underscores", () => {
    const old = document.documentElement.lang;
    try {
      document.documentElement.lang = "pt_BR";
      expect(Range.methods.format(90.6)).toBe("90,6");
    } finally {
      document.documentElement.lang = old;
    }
  });
  it("accepts Portuguese decimals and prevents crossed handles", () => {
    const vm={modelValue:[80,95],format:String,$emit:vi.fn()};
    Range.methods.edit.call(vm,0,{value:"90,6"});
    expect(vm.$emit).toHaveBeenCalledWith("update:modelValue",[90.6,95]);
    Range.methods.edit.call(vm,1,{value:"25"});
    expect(vm.$emit).toHaveBeenCalledWith("update:modelValue",[80,80]);
  });
  it("only includes members meeting the displayed stacking quorum", () => {
    const photo={Evidence:[{Algorithm:"pdq"},{Algorithm:"ahash"}]};
    const weak={Evidence:[{Algorithm:"ahash"}]};
    const frame={Evidence:[{Algorithm:"pdq-photo-in-video"},{Algorithm:"sha1"}]};
    expect(Groups.methods.eligibleMembers.call({quorum:2},{Members:[weak,frame,photo]})).toEqual([photo]);
  });
  it("prefers resolution before byte size", () => {
    const pair={Left:{UID:"a",Width:50,Height:50,Size:10000},Right:{UID:"b",Width:100,Height:100,Size:1000}};
    const vm={};Pairs.methods.selectPair.call(vm,pair);expect(vm.preferred).toBe("b");
  });
  it("synchronizes both players relative to their own frame times", () => {
    const vm={starts:[2,7],nodes:[{readyState:1,duration:22},{readyState:1,duration:30}],players:[{},{}],position:Compare.methods.position};
    Compare.methods.seek.call(vm,3);
    expect(vm.nodes.map(v=>v.currentTime)).toEqual([5,10]);expect(vm.duration).toBe(20);
  });
});
