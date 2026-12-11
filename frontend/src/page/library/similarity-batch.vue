<template>
  <div v-if="total" class="d-flex align-center ga-2 flex-wrap mb-2">
    <label class="d-inline-flex align-center ga-2 me-2">
      <input type="checkbox" :checked="count === total" :indeterminate.prop="count > 0 && count < total"
        :disabled="disabled || working" @change="$emit('select-all', $event.target.checked)" />
      {{ $gettext("Select results on this page") }}
    </label>
    <v-menu>
      <template #activator="{ props }">
        <v-btn v-bind="props" variant="tonal" :disabled="disabled || working || !count">
          {{ $gettext("Batch actions") }} ({{ count }})
        </v-btn>
      </template>
      <v-list density="compact">
        <v-list-item v-for="action in actions" :key="action.id" :title="action.title" @click="selectedAction = action" />
      </v-list>
    </v-menu>
  </div>
  <v-alert v-if="result" type="info" density="compact" closable class="my-2" @click:close="result = null">
    {{ $gettext("Results updated") }} {{ result.Applied }} · {{ $gettext("Skipped") }} {{ result.Skipped }}
    <ul v-if="result.Skipped" class="ms-5">
      <li v-for="(number, reason) in result.Reasons" :key="reason">{{ reason }} · {{ number }}</li>
    </ul>
  </v-alert>
  <v-dialog :model-value="!!selectedAction" :persistent="working" max-width="520" @update:model-value="close">
    <v-card v-if="selectedAction">
      <v-card-title class="text-wrap">{{ selectedAction.title }}</v-card-title>
      <v-card-text>
        <p>{{ $gettext("Apply this action to the selected results on this page?") }} ({{ count }})</p>
        <p v-if="selectedAction.id === 'distinct'" class="mt-2">{{ $gettext("Each result records its selected photos as distinct from one another.") }}</p>
        <v-alert v-if="error" type="error" density="compact" class="mt-2">{{ error }}</v-alert>
      </v-card-text>
      <v-card-actions>
        <v-btn :disabled="working" @click="close">{{ $gettext("Cancel") }}</v-btn>
        <v-spacer />
        <v-btn color="primary" variant="flat" :loading="working" :disabled="working || !count" @click="apply">{{ $gettext("Apply") }}</v-btn>
      </v-card-actions>
    </v-card>
  </v-dialog>
</template>

<script>
import api from "common/api";

export default {
  props: {
    count: { type: Number, required: true },
    total: { type: Number, required: true },
    payload: { type: Object, required: true },
    reviews: { type: Array, default: () => [] },
    disabled: Boolean,
  },
  emits: ["select-all", "done"],
  data() {
    return { selectedAction: null, working: false, result: null, error: "" };
  },
  computed: {
    actions() {
      return [
        { id: "default", title: this.$gettext("Apply default") },
        { id: "stack", title: this.$gettext("Apply stacking") },
        { id: "sequence", title: this.$gettext("Apply sequence") },
        { id: "distinct", title: this.$gettext("Mark selected photos as distinct") },
        { id: "ignore", title: this.$gettext("Ignore finding") },
      ].filter(action => action.id !== "sequence" || !this.$config.deny("albums", "create"));
    },
  },
  methods: {
    close() {
      if (!this.working) {
        this.selectedAction = null;
        this.error = "";
      }
    },
    async apply() {
      this.working = true;
      this.error = "";
      try {
        if (this.selectedAction.id === "default") {
          const result = { Applied: 0, Skipped: 0, Reasons: {} };
          for (const review of this.reviews) {
            try {
              const { data: plan } = await api.post("similarity/review", review, { timeout: 0 });
              await api.post("similarity/review", { ...review, Selected: plan.Selected, Revision: plan.Revision, Action: "default" }, { timeout: 0 });
              result.Applied++;
            } catch (error) {
              const reason = error.response?.data?.error || error.message;
              result.Skipped++;
              result.Reasons[reason] = (result.Reasons[reason] || 0) + 1;
            }
          }
          this.result = result;
        } else {
          const { data } = await api.post("similarity/review/batch", { ...this.payload, Action: this.selectedAction.id }, { timeout: 0 });
          this.result = data;
        }
        this.selectedAction = null;
        this.$emit("done");
      } catch (error) {
        this.error = error.response?.data?.error || error.message;
      } finally {
        this.working = false;
      }
    },
  },
};
</script>
