<template>
  <v-select :model-value="modelValue" :items="options" item-title="title" item-value="value" :label="$gettext('Stack filter')" hide-details
    @update:model-value="$emit('update:modelValue', $event)" />
</template>
<script>
export default {
  props: { modelValue: { type: String, default: "all" } },
  emits: ["update:modelValue"],
  computed: {
    options() {
      return [
        { value: "all", title: this.$gettext("Show all pairs") },
        { value: "stacked", title: this.$gettext("Only stacked pairs") },
        { value: "unstacked", title: this.$gettext("Only unstacked pairs") },
      ];
    },
  },
};
</script>
