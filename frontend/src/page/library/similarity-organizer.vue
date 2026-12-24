<template>
  <section class="subgroup-editor">
    <p class="text-body-2">{{ $gettext("Assign photos to subgroups. Photos in different subgroups will be recorded as distinct.") }}</p>
    <div class="d-flex ga-3 flex-wrap my-2">
      <v-btn size="small" variant="tonal" :disabled="busy" @click="add">{{ $gettext("Add subgroup") }}</v-btn>
      <span v-for="(group, index) in groups" :key="index" class="d-inline-flex align-center ga-1">
        <label><input v-model="group.stack" type="checkbox" :disabled="busy || count(index) < 2" @change="changed" />
          {{ subgroupLabel(index) }} · {{ $gettext("Stack") }} ({{ count(index) }})
        </label>
      </span>
    </div>
    <div class="subgroup-photos">
      <div v-for="item in items" :key="item.UID" class="subgroup-photo">
        <button type="button" class="subgroup-preview" :title="item.Name" @click="$emit('preview', item)">
          <img loading="lazy" :src="thumbnail(item)" :alt="item.Name" />
          <span>{{ basename(item.Name) }}</span>
        </button>
        <select v-model.number="assignments[item.UID]" :aria-label="subgroupLabelForFile(item)" :disabled="busy" @change="changed">
          <option :value="undefined">{{ $gettext("Unassigned") }}</option>
          <option v-for="(_, index) in groups" :key="index" :value="index">{{ subgroupLabel(index) }}</option>
        </select>
      </div>
    </div>
  </section>
</template>

<script>
export default {
  props: {
    items: { type: Array, required: true },
    busy: Boolean,
  },
  emits: ["change", "preview"],
  data() {
    return { assignments: {}, groups: [{ stack: true }, { stack: true }] };
  },
  methods: {
    thumbnail(item) {
      return this.$config.contentUri + "/t/" + item.Hash + "/" + this.$config.previewToken + "/tile_224";
    },
    basename(name) {
      return name.split("/").at(-1);
    },
    subgroupLabel(index) {
      return this.$gettext("Subgroup") + " " + (index + 1);
    },
    subgroupLabelForFile(item) {
      return this.$gettext("Subgroup") + " · " + item.Name;
    },
    count(index) {
      return Object.values(this.assignments).filter(value => value === index).length;
    },
    add() {
      this.groups.push({ stack: true });
    },
    changed() {
      const parts = this.groups.map((group, index) => {
        const Selected = this.items.filter(item => this.assignments[item.UID] === index).map(item => item.UID);
        return { Selected, Stack: group.stack && Selected.length > 1 };
      });
      this.$emit("change", parts.filter(part => part.Selected.length > 0));
    },
  },
};
</script>

<style scoped>
.subgroup-photos { display: flex; flex-wrap: wrap; gap: 8px; max-height: 32dvh; overflow: auto; }
.subgroup-photo { width: 9rem; border: 1px solid rgba(var(--v-border-color), var(--v-border-opacity)); padding: 4px; }
.subgroup-preview { display: grid; grid-template-rows: 3rem auto; width: 100%; gap: 3px; text-align: start; }
.subgroup-preview img { width: 100%; height: 100%; object-fit: contain; }
.subgroup-preview span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.subgroup-photo select { width: 100%; padding: 3px 5px; background: rgb(var(--v-theme-surface)); }
</style>
