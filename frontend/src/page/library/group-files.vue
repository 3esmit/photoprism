<template>
  <div :id="'group-summary-' + index" role="status" :hidden="group.Members.length <= pageSize">
    <strong>{{ $gettext("Files") }} · {{ visible.length }} / {{ group.Members.length + 1 }}</strong>
    <template v-if="selectable"> · {{ selected ? $gettext("Selected") : $gettext("Not selected") }}</template>
    <p v-if="remaining">{{ $gettext("Group actions include eligible files that are not shown yet.") }}</p>
  </div>
  <ul :id="'group-files-' + index" ref="list" class="similarity-files">
    <li v-for="(m, position) in visible" :key="m.UID" tabindex="-1">
      <img v-if="m.Kind === 'photo'" :loading="index === 0 && position < 2 ? 'eager' : 'lazy'" decoding="async"
        width="96" height="80" class="me-3" :src="thumbnail(m)" :alt="m.Name" />
      <div>
        <span v-if="m.Copy" class="text-wrap">{{ m.Name }}</span>
        <a v-else :href="url(m)" class="text-wrap" target="_blank" rel="noopener">{{ m.Name }}</a>
        <div class="text-medium-emphasis">
          {{ fileDetails(m) }}<span v-if="showHash"> · SHA-1 {{ m.Hash }}</span>
          <template v-if="m.Copy"> · {{ $gettext("Exact Copy") }}</template>
          <template v-else-if="m.UID === preferred && m.Kind === 'photo'"> · {{ $gettext("Default Photo") }}</template>
        </div>
        <audio v-if="m.Kind === 'audio'" controls preload="none" :src="url(m)" />
        <div v-if="m.Evidence">{{ m.Kind }} · {{ m.Evidence.length }} {{ $gettext("Confirmations") }}</div>
        <div v-for="e in m.Evidence" :key="e.Algorithm">
          {{ e.Algorithm }} · {{ e.Score.toFixed(1) }}% · {{ $gettext("Raw Score") }} {{ e.Native.toFixed(2) }} · {{ e.Detail }}
        </div>
      </div>
    </li>
  </ul>
  <div v-if="remaining" class="mb-3">
    <v-btn :aria-controls="'group-files-' + index" :aria-describedby="'group-summary-' + index" @click="loadMore">
      {{ $gettext("Load more") }} · {{ $gettext("Remaining") }} {{ remaining }}
    </v-btn>
  </div>
</template>

<script>
const kilobytes = new Intl.NumberFormat(undefined, { maximumFractionDigits: 1 });
const pageSize = 10;

export default {
  name: "GroupFiles",
  props: {
    group: { type: Object, required: true },
    index: { type: Number, required: true },
    preferred: String,
    showHash: Boolean,
    selectable: Boolean,
    selected: Boolean,
  },
  data() {
    return { pageSize, limit: pageSize };
  },
  computed: {
    // visible limits only the inline list. Reviews and actions keep the original group.
    visible() {
      return [this.group.Center, ...this.group.Members.slice(0, this.limit)];
    },
    remaining() {
      return Math.max(0, this.group.Members.length - this.limit);
    },
  },
  watch: {
    // group resets the list when another search returns the same center.
    group() {
      this.limit = pageSize;
    },
  },
  methods: {
    // loadMore moves keyboard focus to the first newly revealed member.
    async loadMore(event) {
      const next = this.visible.length;
      this.limit += pageSize;
      if (event.detail === 0) {
        await this.$nextTick();
        this.$refs.list?.children[next]?.focus();
      }
    },
    // fileDetails formats the available size and dimensions.
    fileDetails(item) {
      const details = [];
      if (item.Size > 0) details.push(kilobytes.format(item.Size / 1024) + " KB");
      if (item.Width > 0 && item.Height > 0) details.push(item.Width + " × " + item.Height);
      return details.join(" · ");
    },
    // thumbnail opens the authenticated thumbnail for a visual comparison.
    thumbnail(item) {
      return this.$config.contentUri + "/t/" + item.Hash + "/" + this.$config.previewToken + "/tile_224";
    },
    // url opens the original through the existing authorized download endpoint.
    url(item) {
      return this.$config.apiUri + "/dl/" + item.Hash + "?t=" + encodeURIComponent(this.$config.downloadToken);
    },
  },
};
</script>
