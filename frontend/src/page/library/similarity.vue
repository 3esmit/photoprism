<template>
  <v-container fluid class="pa-4">
    <v-expansion-panels class="mb-4">
      <v-expansion-panel :title="$gettext('Scans and Thresholds')">
        <v-expansion-panel-text>
          <v-table density="compact">
            <thead><tr><th>{{ $gettext("Algorithm") }}</th><th>{{ $gettext("Minimum Similarity") }}</th><th>{{ $gettext("Incremental") }}</th><th>{{ $gettext("Scan") }}</th></tr></thead>
            <tbody v-for="group in algorithmGroups" :key="group.id">
              <tr v-if="group.children.length > 1">
                <th colspan="4" scope="rowgroup">
                  <div class="d-flex align-center">
                    <v-btn
                      :icon="collapsed.includes(group.id) ? 'mdi-chevron-right' : 'mdi-chevron-down'"
                      :aria-expanded="!collapsed.includes(group.id)"
                      :aria-label="(collapsed.includes(group.id) ? $gettext('Expand') : $gettext('Collapse')) + ' ' + group.id"
                      variant="text"
                      size="x-small"
                      @click="toggleExpanded(group.id)"
                    />
                    <v-checkbox
                      :model-value="group.allSelected"
                      :indeterminate="group.someSelected && !group.allSelected"
                      :label="group.id"
                      hide-details
                      @update:model-value="selectGroup(group, $event)"
                    />
                  </div>
                </th>
              </tr>
              <template v-if="!collapsed.includes(group.id)">
                <tr v-for="a in group.children" :key="a.ID">
                  <td>
                    <div class="d-flex align-center" :class="{ 'ps-6': group.children.length > 1 }">
                      <v-icon v-if="group.children.length > 1" icon="mdi-subdirectory-arrow-right" size="small" class="me-2" aria-hidden="true" />
                      <v-checkbox v-model="selected" :value="a.ID" :label="group.children.length > 1 && a.ID === group.id ? a.ID + '-photo' : a.ID" hide-details />
                    </div>
                  </td>
                  <td><v-number-input v-model="minimum[a.ID]" :disabled="a.ID === 'sha1'" :min="0" :max="100" :precision="1" control-variant="hidden" suffix="%" hide-details /></td>
                  <td><v-checkbox v-if="a.ID !== 'sha1'" v-model="incremental[a.ID]" :aria-label="$gettext('Incremental')" hide-details /></td>
                  <td>
                    <v-btn v-if="jobs[a.ID]?.State === 'running'" size="small" @click="cancel(a.ID)">{{ $gettext("Cancel") }} {{ jobs[a.ID].Processed }}/{{ jobs[a.ID].Total }}</v-btn>
                    <v-btn v-else-if="a.ID !== 'sha1'" size="small" @click="scan(a.ID)">{{ $gettext("Run Scan") }}</v-btn>
                    <span v-if="jobs[a.ID]" role="status">{{ jobs[a.ID].State }} {{ jobs[a.ID].Error }}</span>
                  </td>
                </tr>
              </template>
            </tbody>
          </v-table>
        </v-expansion-panel-text>
      </v-expansion-panel>
    </v-expansion-panels>
    <v-row density="compact">
      <v-col cols="12" sm="3"><v-select v-model="kind" :items="types" item-title="title" :label="$gettext('Media Type')" hide-details /></v-col>
      <v-col cols="12" sm="3"><v-select v-model="order" :items="sorts" item-title="title" :label="$gettext('Sort Order')" hide-details /></v-col>
      <v-col cols="12" sm="3"><v-number-input v-model="quorum" :min="1" :max="Math.max(1, selected.length)" :label="$gettext('Confirmations to Stack')" hide-details /></v-col>
      <v-col class="d-flex align-center ga-2 flex-wrap">
        <v-btn :disabled="!selected.length || busy" @click="refresh(false)">{{ $gettext("Search") }}</v-btn>
        <v-btn :disabled="busy" @click="showSaved(false)">{{ $gettext("Saved Stacks") }}</v-btn>
        <v-btn v-if="canStack" :disabled="!selected.length || busy" @click="refresh(true)">{{ $gettext("Preview Stacks") }}</v-btn>
      </v-col>
    </v-row>
    <v-alert v-if="error" class="mt-4" type="error" density="compact">{{ error }}</v-alert>
    <v-alert v-if="pending.length" class="mt-4" type="info" density="compact">
      {{ $gettext("Run these scans to cover the requested thresholds.") }} {{ pending.join(", ") }}
      <v-btn size="small" @click="runPending">{{ $gettext("Run Scans") }}</v-btn>
    </v-alert>
    <v-progress-linear v-if="busy" indeterminate />
    <v-btn v-if="preview && stackable.length && !pending.length && canStack" class="mt-4" color="primary" @click="apply">{{ $gettext("Stack These Results") }}</v-btn>
    <div v-if="searched && !pending.length && !groups.length && !busy" class="pa-4">{{ $gettext("No matching items found.") }}</div>
    <v-card v-for="group in groups" :key="group.Center.UID" variant="outlined" class="my-3">
      <v-card-title>{{ group.Center.Name }}</v-card-title>
      <v-card-subtitle>{{ $gettext("Matches") }} · {{ group.Members.length }}</v-card-subtitle>
      <v-card-text>
        <img v-if="group.Center.Kind === 'photo'" loading="lazy" width="160" height="160" class="d-block mb-2" :alt="group.Center.Name" :src="thumbnail(group.Center)" />
        <audio v-if="group.Center.Kind === 'audio'" controls preload="none" :src="url(group.Center)" />
        <a :href="url(group.Center)" target="_blank" rel="noopener">{{ $gettext("Open Original") }}</a>
        <v-list>
          <v-list-item v-for="m in group.Members" :key="m.UID">
            <template v-if="m.Kind === 'photo'" #prepend><img loading="lazy" width="80" height="80" class="me-3" :src="thumbnail(m)" :alt="m.Name" /></template>
            <template #title><span v-if="m.Copy">{{ m.Name }}</span><a v-else :href="url(m)" target="_blank" rel="noopener">{{ m.Name }}</a></template>
            <template #default>
              <audio v-if="m.Kind === 'audio'" controls preload="none" :src="url(m)" />
              <div v-if="m.Evidence">{{ m.Kind }} · {{ m.Evidence.length }} {{ $gettext("Confirmations") }}</div>
              <div v-for="e in m.Evidence" :key="e.Algorithm">{{ e.Algorithm }} · {{ e.Score.toFixed(1) }}% · {{ $gettext("Raw Score") }} {{ e.Native.toFixed(2) }} · {{ e.Detail }}</div>
            </template>
          </v-list-item>
        </v-list>
        <v-btn v-if="group.Stacked" :to="{name: 'all', query: { q: 'uid:' + [group.Center, ...group.Members].filter(m => !m.Copy).map(m => m.UID).join('|') }}">{{ $gettext("Open in Library") }}</v-btn>
        <v-btn v-if="group.Stacked && canStack" @click="undo(group.Center.UID)">{{ $gettext("Unstack") }}</v-btn>
      </v-card-text>
    </v-card>
    <v-pagination v-if="total > count" v-model="page" :length="Math.ceil(total/count)" @update:model-value="saved ? showSaved(true) : refresh(preview, true)" />
  </v-container>
</template>

<script>
import api from "common/api";

export default {
  name: "PPageLibrarySimilarity",
  data() {
    return {
      algorithms: [], jobs: {}, minimum: {}, incremental: {}, collapsed: [],
      selected: ["sha1", "pdq"], quorum: 1, kind: "all", order: "match",
      page: 1, count: 25, total: 0, groups: [], pending: [],
      preview: false, saved: false, busy: false, searched: false,
      error: "", timer: null, filter: null, revision: 0, disposed: false,
      types: [
        { value: "all", title: this.$gettext("All") },
        { value: "photo", title: this.$gettext("Photos") },
        { value: "video", title: this.$gettext("Videos") },
        { value: "audio", title: this.$gettext("Audio") },
      ],
      sorts: [
        { value: "match", title: this.$gettext("Best Match") },
        { value: "count", title: this.$gettext("Most Duplicates") },
      ],
    };
  },
  computed: {
    // algorithmGroups groups the media variants without changing their API identifiers.
    algorithmGroups() {
      const ids = new Set(this.algorithms.map(a => a.ID));
      const selected = new Set(this.selected);
      const groups = new Map();
      for (const algorithm of this.algorithms) {
        // phash-video is a separate temporal extractor, not a photo hash variant.
        const base = algorithm.ID === "phash-video" ? algorithm.ID : algorithm.ID.replace(/-(photo-in-video|video|audio)$/, "");
        const id = ids.has(base) ? base : algorithm.ID;
        if (!groups.has(id)) {
          groups.set(id, { id, children: [] });
        }
        groups.get(id).children.push(algorithm);
      }
      return Array.from(groups.values(), group => ({
        ...group,
        allSelected: group.children.every(a => selected.has(a.ID)),
        someSelected: group.children.some(a => selected.has(a.ID)),
      }));
    },
    // stackable excludes exact copies already represented by their library item.
    stackable() {
      return this.groups.filter(group => !group.Stacked && group.Members.some(member => !member.Copy));
    },
    // canStack checks the photo editing permission.
    canStack() {
      return !this.$config.deny("photos", "update");
    },
    // options identifies every change that invalidates a preview.
    options() {
      return JSON.stringify([this.selected, this.minimum, this.kind, this.order, this.quorum]);
    },
  },
  watch: {
    // options discards the previous filter and any outstanding response.
    options() {
      this.revision++;
      this.saved = false;
      this.busy = false;
      this.groups = [];
      this.preview = false;
      this.searched = false;
      this.total = 0;
      this.pending = [];
    },
    // selected bounds the confirmation count after an algorithm is removed.
    selected() {
      this.quorum = Math.max(1, Math.min(this.quorum, this.selected.length));
    },
  },
  async mounted() {
    await this.status(true);
    await this.refresh(false);
    if (!this.disposed) {
      this.timer = setInterval(() => this.status(false), 3000);
    }
  },
  beforeUnmount() {
    this.disposed = true;
    this.revision++;
    clearInterval(this.timer);
  },
  methods: {
    // toggleExpanded shows or hides the variants without changing their selection.
    toggleExpanded(id) {
      this.collapsed = this.collapsed.includes(id) ? this.collapsed.filter(key => key !== id) : [...this.collapsed, id];
    },
    // selectGroup updates all variants and keeps unrelated selections.
    selectGroup(group, value) {
      const ids = new Set(group.children.map(a => a.ID));
      const remaining = this.selected.filter(id => !ids.has(id));
      this.selected = value ? [...remaining, ...ids] : remaining;
    },
    // thumbnail opens the authenticated thumbnail for a visual comparison.
    thumbnail(item) {
      return this.$config.contentUri + "/t/" + item.Hash + "/" + this.$config.previewToken + "/tile_224";
    },
    // url opens the original through the existing authorized download endpoint.
    url(item) {
      return this.$config.apiUri + "/dl/" + item.Hash + "?t=" + encodeURIComponent(this.$config.downloadToken);
    },
    // failure displays the server or network error.
    failure(err) {
      this.error = err.response?.data?.error || err.message;
    },
    // status updates jobs and initializes user-editable thresholds on first load.
    async status(initial) {
      try {
        const { data } = await api.get("similarity");
        if (this.disposed) {
          return;
        }
        const finished = Object.entries(this.jobs).some(([id, job]) => job.State === "running" && data.Jobs[id]?.State !== "running");
        this.jobs = data.Jobs;
        if (initial) {
          this.algorithms = data.Algorithms;
          for (const algorithm of this.algorithms) {
            const setting = data.Settings?.find(s => s.Algorithm === algorithm.ID);
            this.minimum[algorithm.ID] = setting?.Minimum ?? algorithm.Minimum;
            this.incremental[algorithm.ID] = setting?.Incremental ?? false;
          }
        } else if (finished && this.searched && !this.saved) {
          await this.refresh(this.preview, true);
        }
      } catch (err) {
        this.failure(err);
      }
    },
    // scan starts one extractor and follows its progress.
    async scan(id) {
      try {
        await api.post("similarity/scans/" + id, { Minimum: this.minimum[id], Incremental: this.incremental[id] });
        this.jobs[id] = { State: "running", Processed: 0, Total: 0 };
        await this.status(false);
      } catch (err) {
        this.failure(err);
      }
    },
    // cancel requests cancellation of one scan.
    async cancel(id) {
      try {
        await api.delete("similarity/scans/" + id);
        await this.status(false);
      } catch (err) {
        this.failure(err);
      }
    },
    // runPending starts the scans needed to cover the requested thresholds.
    async runPending() {
      for (const id of this.pending) {
        if (this.jobs[id]?.State !== "running") {
          await this.scan(id);
        }
      }
    },
    // showSaved lists the persisted memberships independently of the search thresholds.
    async showSaved(keepPage = false) {
      if (!keepPage) {
        this.page = 1;
      }
      const revision = ++this.revision;
      this.busy = true;
      this.error = "";
      try {
        const params = { offset: (this.page - 1) * this.count, count: this.count };
        const { data } = await api.get("similarity/stacks", { params });
        if (revision === this.revision) {
          this.saved = true;
          this.preview = false;
          this.groups = data.Groups;
          this.pending = [];
          this.total = data.Total;
          this.searched = true;
        }
      } catch (err) {
        this.failure(err);
      } finally {
        if (revision === this.revision) {
          this.busy = false;
        }
      }
    },
    // refresh searches for groups or previews groups meeting the stacking quorum.
    async refresh(preview, keepPage = false) {
      if (this.disposed || !this.selected.length || !this.algorithms.length) {
        return;
      }
      if (!keepPage) {
        this.page = 1;
      }
      const revision = ++this.revision;
      const filter = {
        Minimum: Object.fromEntries(this.selected.map(id => [id, this.minimum[id]])),
        Quorum: preview ? this.quorum : 1,
        Kind: this.kind,
        Order: this.order,
        Offset: (this.page - 1) * this.count,
        Count: this.count,
      };
      this.busy = true;
      this.error = "";
      try {
        const { data } = await api.post("similarity/groups", filter);
        if (revision === this.revision) {
          this.saved = false;
          this.filter = filter;
          this.preview = preview;
          this.pending = data.Pending;
          this.groups = data.Groups;
          this.total = data.Total;
          this.searched = true;
        }
      } catch (err) {
        this.failure(err);
      } finally {
        if (revision === this.revision) {
          this.busy = false;
        }
      }
    },
    // apply saves the exact versions confirmed in the preview.
    async apply() {
      try {
        const versions = this.stackable.map(group => group.Version);
        await api.post("similarity/stacks", { Filter: this.filter, Versions: versions });
        await this.refresh(true, true);
      } catch (err) {
        this.failure(err);
      }
    },
    // undo restores the items' independent membership.
    async undo(uid) {
      try {
        await api.delete("similarity/stacks/" + uid);
        if (this.saved) {
          await this.showSaved(true);
        } else {
          await this.refresh(this.preview, true);
        }
      } catch (err) {
        this.failure(err);
      }
    },
  },
};
</script>
