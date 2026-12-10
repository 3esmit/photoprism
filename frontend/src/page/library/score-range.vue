<template>
  <fieldset class="pa-2 rounded border">
    <legend class="px-1">{{ label }}</legend>
    <div class="d-flex ga-2">
      <v-text-field v-for="(title, i) in titles" :key="title" :model-value="format(modelValue[i])" :label="title"
        type="text" inputmode="decimal" suffix="%" hide-details density="compact"
        @change="edit(i, $event.target)" @keydown.enter="$event.target.blur()" />
    </div>
    <v-range-slider :model-value="modelValue" :aria-label="label" :min="0" :max="100" :step="0.1"
      hide-details strict class="mt-1" @update:model-value="$emit('update:modelValue', $event)" />
  </fieldset>
</template>
<script>
import { VRangeSlider } from "vuetify/components";
export default {
  components: { VRangeSlider },
  props: { modelValue: { type: Array, required: true }, label: { type: String, required: true } },
  emits: ["update:modelValue"],
  computed: {
    titles() {
      return [this.$gettext("Minimum Similarity"), this.$gettext("Maximum Similarity")];
    },
  },
  methods: {
    format(n) {
      return new Intl.NumberFormat(document.documentElement.lang.replace(/_/g, "-") || undefined, { maximumFractionDigits: 1 }).format(n);
    },
    edit(index, input) {
      const text = input.value.trim().replace(",", ".");
      const values = [...this.modelValue];
      if (/^(?:\d+(?:\.\d?)?|\.\d)$/.test(text)) {
        values[index] = index === 0 ? Math.min(values[1], Number(text)) : Math.max(values[0], Math.min(100, Number(text)));
        this.$emit("update:modelValue", values);
      }
      input.value = this.format(values[index]);
    },
  },
};
</script>
