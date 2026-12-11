<template>
  <div class="text-body-2" role="status">{{ $gettext("Suggested action") }} · {{ label }}</div>
</template>
<script>
import api from "common/api";
export default {
  props: { review: { type: Object, required: true } },
  data() { return { plan: null, failed: false, controller: null }; },
  computed: {
    requestKey() { return JSON.stringify(this.review); },
    label() {
      if (this.failed) return this.$gettext("not available");
      if (!this.plan) return this.$gettext("Loading...");
      if (this.plan.Default === "review") return this.$gettext("Review image text");
      if (this.plan.Default === "stack") return this.$gettext("Stack");
      if (this.plan.Default === "sequence") return this.$gettext("Create a sequence");
      return this.$gettext("Ignore");
    },
  },
  watch: { requestKey: { handler() { this.load(); }, deep: true, immediate: true } },
  beforeUnmount() { this.controller?.abort(); },
  methods: {
    async load() {
      this.controller?.abort();
      const controller = new AbortController();
      this.controller = controller;
      this.plan = null;
      this.failed = false;
      try {
        const { data } = await api.post("similarity/review", this.review, { signal: controller.signal, timeout: 0 });
        if (!controller.signal.aborted) this.plan = data;
      } catch (error) {
        if (!controller.signal.aborted) this.failed = true;
      }
    },
  },
};
</script>
