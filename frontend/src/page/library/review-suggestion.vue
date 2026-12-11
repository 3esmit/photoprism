<template>
  <section class="text-body-2 py-2">
    <strong>{{ $gettext("Suggested action") }} · {{ plan ? actionName(plan.Default) : failed ? $gettext("not available") : $gettext("Loading...") }}</strong>
    <button v-if="failed" type="button" class="ms-2" @click="load">{{ $gettext("Retry") }}</button>
    <template v-if="plan">
      <div>{{ reviewReason(plan.Reason) }}</div>
      <div v-if="choice?.Revision && choice.Revision !== plan.Revision" role="alert">{{ $gettext("This result changed. Select the action again before combining.") }}</div>
      <label class="d-inline-flex align-center ga-2 my-2">{{ $gettext("Action when combining") }}
        <select class="review-action-select" :value="choice?.Action || 'default'" @change="choose($event.target.value)">
          <option value="default">{{ $gettext("Use suggested action") }}</option>
          <option v-if="plan.CanStack && plan.Default !== 'review'" value="stack">{{ actionName("stack") }}</option>
          <option v-if="plan.CanSequence && plan.Default !== 'review'" value="sequence">{{ actionName("sequence") }}</option>
          <option value="skip">{{ $gettext("Skip this result") }}</option>
        </select>
      </label>
      <label v-if="plan.CanStack && effectiveAction === 'stack'" class="d-flex align-center ga-2 mb-2">{{ $gettext("Default Photo") }}
        <select :disabled="!!plan.StackCenter" class="review-action-select" :value="choice?.Preferred || plan.PreferredUID" @change="choose(choice?.Action || 'default', $event.target.value)">
          <option v-for="item in items.filter(i => plan.Selected.includes(i.UID))" :key="item.UID" :value="item.UID">{{ item.Name }}</option>
          <option v-if="plan.StackCenter && !plan.Selected.includes(plan.StackCenter)" :value="plan.StackCenter">{{ $gettext("Existing stack") }}</option>
        </select>
      </label>
      <div v-if="plan.Text">
        OCR · {{ textStatus(plan.Text.State) }}<span v-if="plan.Text.Score != null"> · {{ plan.Text.Score }}%</span>
        <div v-if="plan.Text.LeftText">{{ plan.Text.Left }} · {{ plan.Text.LeftText }}</div>
        <div v-if="plan.Text.RightText">{{ plan.Text.Right }} · {{ plan.Text.RightText }}</div>
      </div>
      <details v-if="items.length" class="mt-1">
        <summary>{{ $gettext("File and capture details") }}</summary>
        <div v-for="item in items" :key="item.FileUID || item.UID" class="text-wrap mt-1">
          {{ item.Name }} · SHA-1 {{ item.Hash }}<br v-if="metadata(item)" />{{ metadata(item) }}
        </div>
      </details>
    </template>
  </section>
</template>
<script>
import api from "common/api";
import reviewLabels from "./review-labels";
export default {
  props: { review: { type: Object, required: true }, choice: Object, items: { type: Array, default: () => [] } },
  emits: ["choose"],
  data() { return { plan: null, failed: false, controller: null, pending: null, observer: null, visible: false }; },
  computed: { effectiveAction() { return this.choice?.Action && this.choice.Action !== "default" ? this.choice.Action : this.plan?.Default; }, requestKey() { return JSON.stringify(this.review); } },
  watch: { requestKey() { this.clear(); if (this.visible) this.load(); } },
  mounted() {
    if (typeof IntersectionObserver === "undefined") { this.visible = true; this.load(); return; }
    this.observer = new IntersectionObserver(entries => {
      this.visible = entries.some(e => e.isIntersecting);
      if (this.visible && !this.plan) this.load();
    });
    this.observer.observe(this.$el);
  },
  beforeUnmount() { this.observer?.disconnect(); this.clear(); },
  methods: {
    ...reviewLabels,
    choose(action, preferred = "") { this.$emit("choose", action === "default" && !preferred ? null : { Action: action, Preferred: preferred, Revision: this.plan.Revision }); },
    metadata(item) {
      const c = this.plan?.Captures?.find(c => c.FileUID === item.FileUID);
      if (!c) return "";
      return [c.TakenAt && !c.TakenAt.startsWith("0001") ? new Date(c.TakenAt).toLocaleString() : "", c.FileCodec, c.FileColorProfile,
        c.PhotoFocalLength && c.PhotoFocalLength + " mm", c.PhotoFNumber && "ƒ/" + c.PhotoFNumber, c.PhotoIso && "ISO " + c.PhotoIso].filter(Boolean).join(" · ");
    },
    clear() { this.controller?.abort(); this.pending = this.plan = null; this.failed = false; },
    load() {
      if (this.plan) return Promise.resolve(this.plan);
      if (this.pending) return this.pending;
      const controller = new AbortController(); this.controller = controller;
      this.failed = false;
      this.pending = api.post("similarity/review", this.review, { signal: controller.signal, timeout: 0 }).then(({ data }) => {
        if (!controller.signal.aborted) this.plan = data;
        return data;
      }).catch(() => { if (!controller.signal.aborted) this.failed = true; return null; })
        .finally(() => { if (this.controller === controller) this.pending = null; });
      return this.pending;
    },
  },
};
</script>
<style scoped>
.review-action-select { color: inherit; background: rgb(var(--v-theme-surface)); border: 1px solid currentColor; border-radius: 4px; padding: 4px 10px; appearance: auto; }
</style>
