<template>
  <v-container fluid class="pa-4">
    <v-btn-toggle v-model="view" mandatory class="mb-3" density="compact">
      <v-btn value="groups">{{ $gettext("Groups") }}</v-btn>
      <v-btn value="pairs" @click="pairSource = ''">{{ $gettext("Photo Pairs") }}</v-btn>
    </v-btn-toggle>
    <photo-pairs v-if="view === 'pairs'" :source="pairSource" :algorithms="searchAlgorithms" :ready="availabilityReady" @source-change="pairSource = $event" />
    <template v-else>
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
                      v-if="group.selectable.length"
                      :label="group.id"
                      hide-details
                      @update:model-value="selectGroup(group, $event)"
                    />
                    <span v-else>{{ group.id }}</span>
                  </div>
                </th>
              </tr>
              <template v-if="!collapsed.includes(group.id)">
                <tr v-for="a in group.children" :key="a.ID">
                  <td>
                    <div class="d-flex align-center" :class="{ 'ps-6': group.children.length > 1 }">
                      <v-icon v-if="group.children.length > 1" icon="mdi-subdirectory-arrow-right" size="small" class="me-2" aria-hidden="true" />
                      <v-checkbox v-model="selected" :value="a.ID" :label="algorithmTitle(a.ID)" v-if="searchAlgorithmIds.has(a.ID)" hide-details />
                      <span v-else>{{ algorithmTitle(a.ID) }}</span>
                    </div>
                  </td>
                  <td><span v-if="a.ID === 'sha1'">100%</span><v-number-input v-else v-model="minimum[a.ID]" :min="0" :max="100" :precision="1" control-variant="hidden" suffix="%" hide-details /></td>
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
      <v-col cols="12" sm="6" lg="2"><v-select v-model="kind" :items="types" item-title="title" :label="$gettext('Media Type')" hide-details /></v-col>
      <v-col cols="12" sm="6" lg="5">
        <v-autocomplete
          v-model="selected"
          :items="searchAlgorithms" :loading="!!availabilityRequest" :no-data-text="$gettext('No algorithms with searchable data')"
          item-value="ID"
          :item-title="a => algorithmTitle(a.ID)"
          :label="$gettext('Search Algorithms')"
          multiple
          clearable
          hide-details
        >
          <template #selection="{ internalItem, index }">
            <span v-if="index === 0" class="text-truncate">{{ internalItem.title }}</span>
            <span v-else-if="index === 1" class="ms-1">+{{ selected.length - 1 }}</span>
          </template>
        </v-autocomplete>
          <span v-if="availabilityReady && !searchAlgorithms.length" class="text-caption" role="status">{{ $gettext("No algorithms with searchable data") }}</span>
      </v-col>
      <v-col cols="12" sm="6" lg="2"><v-select v-model="order" :items="sorts" item-title="title" :label="$gettext('Sort Order')" hide-details /></v-col>
      <v-col cols="12" sm="6" lg="3">
        <v-select v-model="quorum" :items="quorumOptions" :disabled="!selected.length"
          :label="$gettext('Required Confirmations')" hide-details />
      </v-col>
      <v-col cols="12" sm="4"><stack-filter v-model="stackMode" /></v-col>
      <v-col cols="auto"><v-checkbox v-model="includeIgnored" :label="$gettext('Include ignored results')" density="compact" hide-details /></v-col>
      <v-col v-for="id in selected.filter(id => searchAlgorithmIds.has(id))" :key="id" cols="12" md="6" lg="4">
        <div v-if="id === 'sha1'" class="pa-2">SHA-1 · 100%</div>
        <score-range v-else :label="algorithmTitle(id)" :model-value="[threshold(id), searchMaximum[id] ?? 100]"
          @update:model-value="setRange(id,$event)" />
      </v-col>
      <v-col class="d-flex align-center ga-2 flex-wrap">
        <v-btn :disabled="!availabilityReady || !selected.length || busy" @click="refresh(false)">{{ $gettext("Search") }}</v-btn>
        <v-btn v-if="request" @click="cancelSearch">{{ $gettext("Cancel Search") }}</v-btn>
        <v-btn :disabled="busy" @click="showSaved(false)">{{ $gettext("Saved Stacks") }}</v-btn>
        <v-btn v-if="canStack" :disabled="!availabilityReady || !selected.length || busy" @click="refresh(true)">{{ $gettext("Preview Stacks") }}</v-btn>
      </v-col>
    </v-row>
    <similarity-batch v-if="!saved && !$config.deny('photos','update')" :count="checkedGroups.length" :total="groups.length"
      :payload="{ Filter: filter, Confirmations: filter?.Quorum, Versions: checkedGroups.map(group => group.Version) }"
      :choices="choices" :disabled="busy"
      @select-all="checkAllGroups" @done="finishBatch" />
    <v-alert v-if="distinctResult" type="success" density="compact" closable @click:close="distinctResult = null">
      {{ $gettext("Pairs marked distinct") }} {{ distinctResult.DistinctCount }} · {{ $gettext("Stacks saved") }} {{ distinctResult.StackCount }}
    </v-alert>
    <v-alert v-if="error" class="mt-4" type="error" density="compact">{{ error }}</v-alert>
    <v-alert v-if="partial.length" type="info" density="compact">{{ $gettext("Partial scan coverage") }} · {{ partial.join(", ") }}</v-alert>
    <v-alert v-if="pending.length" class="mt-4" type="info" density="compact">
      {{ $gettext("Run these scans to cover the requested thresholds.") }} {{ pending.join(", ") }}
      <v-btn size="small" @click="runPending">{{ $gettext("Run Scans") }}</v-btn>
    </v-alert>
    <v-btn v-if="windowsShortcuts && !saved && selected.includes('sha1')" class="mt-4" :disabled="busy" @click="$refs.shortcuts.open()">{{ $gettext("Review all exact copies") }}</v-btn>
    <windows-shortcuts ref="shortcuts" @applied="refresh(false)" />
    <v-progress-linear v-if="busy" indeterminate />
    <v-alert v-if="reviewAlbum" type="success" density="compact" closable @click:close="reviewAlbum = ''">
      {{ $gettext("Sequence created") }}
      <v-btn variant="text" :to="{name: 'album', params: {album: reviewAlbum, slug: 'view'}}">{{ $gettext("Open sequence") }}</v-btn>
    </v-alert>
    <div v-if="combineProgress" role="status">{{ $gettext("Combine all results") }} · {{ combineProgress }}</div>
    <v-alert v-if="bulkResult" :type="bulkResult.Error ? 'warning' : 'success'" density="compact" closable class="mt-4">
      {{ $gettext("Stacks changed") }} {{ bulkResult.Stacks }} · {{ $gettext("Sequences") }} {{ bulkResult.Sequences }} · {{ $gettext("Skipped") }} {{ bulkResult.Skipped }}
      <div v-for="(n, reason) in bulkResult.Reasons" :key="reason">{{ reason }} · {{ n }}</div>
      <div v-if="bulkResult.Error" role="alert">{{ bulkResult.Error }}</div>
    </v-alert>
    <v-btn v-if="searched && !saved && canStack && total > 0" class="mt-4" :disabled="busy || stackMode === 'stacked'" color="primary" @click="bulkDialog = true">{{ $gettext("Combine all results") }}</v-btn>
    <v-select :model-value="count" :items="[25,50,100]" :label="$gettext('Items per page')" density="compact" hide-details style="max-width:12rem" @update:model-value="resizePage" />
    <v-pagination v-if="total > count" v-model="page" :length="Math.ceil(total/count)" :total-visible="$vuetify.display.mdAndUp ? 7 : undefined"
      @update:model-value="saved ? showSaved(true) : refresh(preview, true)" />
    <v-btn v-if="preview && stackable.length && !pending.length && !partial.length && canStack" class="mt-4" color="primary" @click="apply">{{ $gettext("Stack These Results") }}</v-btn>
    <div v-if="searched && !pending.length && !groups.length && !busy" class="pa-4">{{ $gettext("No matching items found.") }}</div>
    <deferred-result v-for="(group, index) in groups" :key="group.Center.UID" :ref="'result-' + group.Center.UID"
      v-slot="{ interactive }" v-memo="[group, filter, saved, busy, canStack, $config.deny('photos','update'), windowsShortcuts, $config.previewToken, $config.downloadToken, selectedFindings.includes(group.Version), choices[group.Version], preferred[group.Version]]"
      :eager="index < 2">
      <div class="v-card-title d-flex align-center ga-2 flex-wrap">
        <input v-if="!saved && !$config.deny('photos','update')" type="checkbox" :checked="selectedFindings.includes(group.Version)"
          :aria-describedby="'group-summary-' + index"
          :aria-label="$gettext('Select result') + ' · ' + group.Center.Name" @change="checkGroup(group, $event.target.checked)" />
        <similarity-compare v-if="interactive" :ref="'comparison-' + group.Center.UID" :initial-review="() => $refs['suggestion-'+group.Version]?.[0]?.load()" :items="[group.Center,...group.Members]" :filter="saved ? null : filter"
          :review="!saved && filter && !$config.deny('photos','update') ? { Filter: filter, Version: group.Version, Confirmations: filter.Quorum } : null"
          :previous-finding="index > 0 || page > 1" :next-finding="index + 1 < groups.length || page * count < total"
          @navigate="moveComparison(index, $event)" @reviewed="finishComparison(group, index, $event)" />
        <span class="text-wrap">{{ group.Center.Name }}</span>
      </div>
      <div class="v-card-subtitle">{{ $gettext("Matches") }} · {{ group.Members.length }}</div>
      <review-suggestion v-if="interactive && !saved && filter && !$config.deny('photos','update')" :ref="'suggestion-'+group.Version" class="px-4"
        :items="[group.Center,...group.Members]" :choice="choices[group.Version]"
        :review="{ Filter: filter, Version: group.Version, Confirmations: filter.Quorum }" @choose="choose(group.Version,$event)" />
      <div class="v-card-text">
        <group-files :group="group" :index="index" :show-hash="saved || !canStack"
          :selectable="!saved && !$config.deny('photos','update')" :selected="selectedFindings.includes(group.Version)"
          :preferred="choices[group.Version]?.Preferred || preferred[group.Version] || group.PreferredUID" />
        <template v-if="interactive">
          <v-btn v-if="windowsShortcuts && !saved && group.Members.some(m => m.Copy && m.Hash === group.Center.Hash)" :disabled="busy" class="me-2" @click="$refs.shortcuts.open(group.Center.Hash)">{{ $gettext("Review Windows shortcuts") }}</v-btn>
          <span v-if="group.Stacked">{{ $gettext("Already stacked") }}</span>
          <span v-else-if="!saved && !eligibleMembers(group).length" class="text-caption">{{ stackReason(group) }}</span>
          <v-btn v-if="!saved && !group.Stacked && !$config.deny('photos','update')" :disabled="busy || !canStack || !eligibleMembers(group).length" @click="reviewStack(group)">{{ $gettext("Stack selected files") }}</v-btn>
          <v-btn v-if="group.Stacked" :to="{name: 'all', query: { q: 'uid:' + [group.Center, ...group.Members].filter(m => !m.Copy).map(m => m.LibraryUID || m.UID).join('|') }}">{{ $gettext("Open in Library") }}</v-btn>
          <v-btn v-if="group.Stacked && !group.NativeStack && canStack" @click="undo(group.StackUID || group.Center.UID)">{{ $gettext("Unstack") }}</v-btn>
          <v-btn v-if="group.Center.Kind === 'photo' && group.Center.FileUID" @click="pairSource = group.Center.FileUID; view = 'pairs'">{{ $gettext("Find matches for this file") }}</v-btn>
        </template>
      </div>
    </deferred-result>
    <v-pagination v-if="total > count" v-model="page" :length="Math.ceil(total/count)" :total-visible="$vuetify.display.mdAndUp ? 7 : undefined"
      @update:model-value="saved ? showSaved(true) : refresh(preview, true)" />
    </template>
    <v-dialog v-model="bulkDialog" :persistent="false" max-width="600">
      <v-card :title="$gettext('Combine all results')">
        <v-card-text>
          {{ $gettext("Combine results from every page using the suggested actions and your changes?") }}
          <p class="mt-3">{{ $gettext("Results requiring manual review are skipped. The server checks each finding again before applying it.") }}</p>
          <p v-if="pending.length || partial.length" class="mt-3">{{ $gettext("The search has partial coverage. Only results found so far will be considered.") }}</p>
        </v-card-text>
        <v-card-actions><v-btn @click="bulkDialog=false">{{ $gettext("Cancel") }}</v-btn><v-btn :disabled="busy" color="primary" @click="stackAll">{{ $gettext("Combine all results") }}</v-btn></v-card-actions>
      </v-card>
    </v-dialog>
    <v-dialog :persistent="false" :model-value="!!chosenGroup" max-width="600" @update:model-value="chosenGroup=null">
      <v-card v-if="chosenGroup" :title="$gettext('Stack selected files')">
        <v-card-text>
          <v-radio-group v-model="chosenDefault" :label="$gettext('Default Photo')">
            <v-radio v-for="item in [chosenGroup.Center,...eligibleMembers(chosenGroup)]" :key="item.UID" :label="item.Name" :value="item.UID" />
          </v-radio-group>
        </v-card-text>
        <v-card-actions><v-btn @click="chosenGroup=null">{{ $gettext("Cancel") }}</v-btn>
          <v-btn :disabled="busy" @click="stackOne(chosenGroup)">{{ $gettext("Stack selected files") }}</v-btn></v-card-actions>
      </v-card>
    </v-dialog>
  </v-container>
</template>

<script>
import { markRaw } from "vue";
import DeferredResult from "./deferred-result.vue";
import GroupFiles from "./group-files.vue";
import ScoreRange from "./score-range.vue";
import StackFilter from "./stack-filter.vue";
import SimilarityCompare from "./similarity-compare.vue";
import SimilarityBatch from "./similarity-batch.vue";
import { combineResults } from "./combine-results";
import ReviewSuggestion from "./review-suggestion.vue";
import { nextFindingIndex } from "./next-similarity-finding";
import api from "common/api";
import PhotoPairs from "./photo-pairs.vue";
import WindowsShortcuts from "./windows-shortcuts.vue";

export default {
  name: "PPageLibrarySimilarity",
  components: { DeferredResult, GroupFiles, ReviewSuggestion, SimilarityBatch, PhotoPairs, ScoreRange, StackFilter, SimilarityCompare, WindowsShortcuts },
  data() {
    return {
      algorithms: [], availableIds: [], restoreGroupSelection: false, loadedScope: "", availabilityRequest: null, nextAvailability: 0, availabilityTimer: null, jobs: {}, minimum: {}, searchMinimum: {}, searchMaximum: {}, stackMode: "all", preferred: {}, incremental: {}, collapsed: [],
      selected: ["sha1", "pdq"], selectionByKind: {}, quorum: 1, kind: "all", order: "match",
      page: 1, count: 25, shownPage: 1, shownCount: 25, total: 0, groups: [], pending: [],
      partial: [], includeIgnored: false, selectedFindings: [], distinctResult: null, reviewAlbum: "", windowsShortcuts: false, chosenGroup:null, chosenDefault:"", choices: {}, combineProgress: "", bulkDialog:false, bulkResult:null,
      view: "groups", pairSource: "", preview: false, saved: false, busy: false, searched: false,
      error: "", timer: null, filter: null, request: null, disposed: false,
      types: [
        { value: "all", title: this.$gettext("All") },
        { value: "photo", title: this.$gettext("Photos") },
        { value: "video", title: this.$gettext("Videos") },
        { value: "audio", title: this.$gettext("Audio") },
        { value: "photo-in-video", title: this.$gettext("Photos in Videos") },
      ],
      sorts: [
        { value: "match", title: this.$gettext("Best Match") },
        { value: "count", title: this.$gettext("Most Duplicates") },
      ],
    };
  },
  computed: {
    // searchAlgorithms lists the scans that can produce results in this classification.
    searchAlgorithms() {
      return this.availabilityReady ? this.algorithms.filter(a => this.availableIds.includes(a.ID)) : [];
    },
    availabilityScope() {
      return this.view === "pairs" ? "photos/" + this.pairSource : "groups/" + this.kind;
    },
    availabilityReady() {
      return this.loadedScope === this.availabilityScope;
    },
    searchAlgorithmIds() {
      return new Set(this.searchAlgorithms.map(a => a.ID));
    },
    // photoVariantIds identifies the plain photo rows that share a group name.
    photoVariantIds() {
      return new Set(this.algorithmGroups.filter(group => group.children.length > 1).map(group => group.id));
    },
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
      return Array.from(groups.values(), group => {
        const selectable = group.children.filter(a => this.searchAlgorithmIds.has(a.ID));
        return {
          ...group, selectable,
          allSelected: selectable.length > 0 && selectable.every(a => selected.has(a.ID)),
          someSelected: selectable.some(a => selected.has(a.ID)),
        };
      });
    },
    quorumOptions() {
      return this.selected.map((_, index) => index + 1);
    },
    // stackable excludes exact copies already represented by their library item.
    stackable() {
      return this.groups.filter(group => !group.Stacked && group.Members.some(member => !member.Copy)
        && !group.Members.some(member => member.Evidence?.some(e => e.Algorithm.endsWith("-photo-in-video"))));
    },
    // canStack checks the photo editing permission.
    canStack() {
      return this.kind !== "photo-in-video" && !this.$config.deny("photos", "update");
    },
    checkedGroups() {
      return this.groups.filter(group => this.selectedFindings.includes(group.Version));
    },
    // options identifies every change that invalidates a preview.
    options() {
      return JSON.stringify([this.selected, this.minimum, this.searchMinimum,this.searchMaximum,this.stackMode, this.kind, this.order, this.quorum, this.includeIgnored]);
    },
  },
  watch: {
    // kind restores the previous search choices for this classification.
    kind(current, previous) {
      if (this.loadedScope === "groups/" + previous) this.selectionByKind[previous] = [...this.selected];
      const choices = this.selectionByKind[current] ?? {
        all: ["sha1", "pdq"],
        photo: ["sha1", "pdq"],
        video: ["sha1", "vpdq"],
        audio: ["sha1", "chromaprint"],
        "photo-in-video": ["pdq-photo-in-video"],
      }[current] ?? [];
      this.selectionByKind[current] = choices;
      this.restoreGroupSelection = true;
      this.selected = [];
    },
    // view stops background queries when switching to direct pair search.
    view(current, previous) {
      if (previous === "groups") {
        this.selectionByKind[this.kind] = [...this.selected];
        this.cancelSearch();
      }
    },
    // availabilityScope debounces typed file IDs but loads tabs and media types immediately.
    availabilityScope(current, previous) {
      this.availabilityRequest?.abort();
      clearTimeout(this.availabilityTimer);
      if (current.startsWith("photos/") && previous.startsWith("photos/") && this.pairSource) {
        this.availabilityTimer = setTimeout(() => this.loadAvailability(), 200);
      } else {
        this.loadAvailability();
      }
    },
    // options discards the previous filter and any outstanding response.
    options() {
      this.choices = {};
      this.cancelSearch();
      this.filter = null;
      this.error = "";
      this.page = 1; this.chosenGroup=null; this.bulkDialog=false; this.bulkResult=null;
      this.saved = false;
      this.groups = [];
      this.selectedFindings = [];
      this.preview = false;
      this.searched = false;
      this.total = 0;
      this.pending = [];
      this.partial = [];
      this.preferred = {};
    },
    // selected bounds the confirmation count after an algorithm is removed.
    selected() {
      this.quorum = Math.max(1, Math.min(this.quorum, this.selected.length));
    },
  },
  async mounted() {
    const scope = this.availabilityScope;
    const catalog = this.status(true);
    const available = this.loadAvailability(catalog);
    const published = await catalog;
    await this.$nextTick();
    // Overlap the default search with the visibility checks, but only display confirmed filters.
    const early = !this.availabilityReady && this.availabilityScope === scope && published?.has("pdq") && !this.busy
      ? this.refresh(false, false, available) : null;
    const changed = await available;
    await this.$nextTick();
    if (!this.disposed) {
      this.timer = setInterval(() => this.status(false), 3000);
      if ((!early || changed) && this.availabilityScope === scope && !this.busy && !this.saved) {
        await this.refresh(false);
      } else {
        await early;
      }
    }
  },
  beforeUnmount() {
    this.disposed = true;
    this.cancelSearch();
    clearInterval(this.timer);
    clearTimeout(this.availabilityTimer);
    this.availabilityRequest?.abort();
  },
  methods: {
    // loadAvailability intersects the choices with this user's visible data.
    async loadAvailability(catalog = null) {
      const scope = this.availabilityScope;
      this.availabilityRequest?.abort();
      const request = new AbortController();
      this.availabilityRequest = request;
      this.nextAvailability = Date.now() + 60000;
      const params = this.view === "pairs" ? { view: "photos", file: this.pairSource } : { view: "groups", kind: this.kind };
      try {
        const [{ data }] = await Promise.all([api.get("similarity/algorithms", { params, signal: request.signal }), catalog]);
        if (request.signal.aborted || this.disposed || scope !== this.availabilityScope) return;
        const changedScope = this.loadedScope !== scope;
        this.loadedScope = scope;
        this.availableIds = data;
        if (this.view === "groups") {
          const choices = changedScope || this.restoreGroupSelection ? (this.selectionByKind[this.kind] ?? this.selected) : this.selected;
          this.restoreGroupSelection = false;
          const selected = choices.filter(id => data.includes(id));
          if (choices.length && !selected.length && this.searchAlgorithms.length) selected.push(this.searchAlgorithms[0].ID);
          if (JSON.stringify(selected) !== JSON.stringify(this.selected)) {
            this.selected = selected;
            return true;
          }
        }
      } catch (err) {
        if (!request.signal.aborted) { this.loadedScope = ""; this.nextAvailability = Date.now() + 5000; this.failure(err); }
      } finally {
        if (this.availabilityRequest === request) this.availabilityRequest = null;
      }
    },
    async resizePage(n) {
      if (![25,50,100].includes(n) || n === this.count) return;
      this.count=n;
      this.page=1; if (this.saved) await this.showSaved(true); else await this.refresh(this.preview, true);
    },
    choose(version, choice) {
      if (choice) this.choices[version] = choice;
      else delete this.choices[version];
      if (choice?.Preferred) this.preferred[version] = choice.Preferred;
      else delete this.preferred[version];
    },
    checkGroup(group, checked) {
      this.selectedFindings = checked ? [...this.selectedFindings, group.Version] : this.selectedFindings.filter(version => version !== group.Version);
    },
    checkAllGroups(checked) {
      this.selectedFindings = checked ? this.groups.map(group => group.Version) : [];
    },
    async finishBatch() {
      this.selectedFindings = [];
      await this.refresh(this.preview, true);
    },
    // showComparison reveals the controls before opening a group outside the viewport.
    async showComparison(index) {
      await this.$nextTick();
      const item = this.groups[index];
      if (!item) {
        return;
      }
      await this.$refs["result-" + item.Center.UID]?.[0]?.reveal();
      if (this.groups[index] === item) {
        this.$refs["comparison-" + item.Center.UID]?.[0]?.open();
      }
    },
    async moveComparison(index, direction) {
      const next = index + direction;
      if (next >= 0 && next < this.groups.length) {
        return this.showComparison(next);
      }
      this.page += direction;
      if (this.saved) {
        await this.showSaved(true);
      } else {
        await this.refresh(this.preview, true);
      }
      return this.showComparison(direction > 0 ? 0 : this.groups.length - 1);
    },
    async finishComparison(group, index, result) {
      const current = group.Center.UID;
      const successors = this.groups.slice(index + 1).map(item => item.Center.UID);
      if (result.AlbumUID) {
        this.reviewAlbum = result.AlbumUID;
      }
      this.distinctResult = result.DistinctCount ? result : null;
      await this.refresh(this.preview, true);
      const next = nextFindingIndex(this.groups.map(item => item.Center.UID), current, successors, index);
      if (next < this.groups.length) {
        return this.showComparison(next);
      }
      if (this.page * this.count < this.total) {
        return this.moveComparison(this.groups.length - 1, 1);
      }
      const lastPage = Math.max(1, Math.ceil(this.total / this.count));
      if (this.page > lastPage) {
        this.page = lastPage;
        await this.refresh(this.preview, true);
      }
    },
    setRange(id, range) {
      [this.searchMinimum[id], this.searchMaximum[id]] = range;
    },
    async stackAll() {
      if (this.busy || !this.filter) {
        return;
      }
      this.bulkDialog=false;
      this.busy=true;
      this.error="";
      try {
        const data = await combineResults(this.filter,{...this.choices},false,(i,n)=>{this.combineProgress=i+" / "+n});
        await this.refresh(this.preview);
        this.bulkResult=data;
      } catch (err) {
        this.failure(err);
      } finally {
        this.busy=false; this.combineProgress="";
      }
    },
    stackReason(group) {
      if (group.Members.every(m => m.Copy)) {
        return this.$gettext("Exact copies already share one library item.");
      }
      if (group.Members.every(m => m.Copy || m.Evidence?.some(e => e.Algorithm.endsWith("-photo-in-video")))) {
        return this.$gettext("Photo-in-video matches are for review only.");
      }
      return this.$gettext("More confirmations are required to stack these files.");
    },
    eligibleMembers(group) {
      if (group.Stacked) {
        return [];
      }
      return group.Members.filter(m => !m.Copy && m.Evidence?.length >= (this.filter?.Quorum ?? this.quorum) && !m.Evidence.some(e => e.Algorithm.endsWith("-photo-in-video")));
    },
    reviewStack(group) {
      const items=[group.Center,...this.eligibleMembers(group)];
      const preferred=this.preferred[group.Version] || group.PreferredUID;
      this.chosenDefault=items.find(i=>i.UID===preferred)?.UID || [...items].sort((a,b)=>b.Width*b.Height-a.Width*a.Height || b.Size-a.Size)[0].UID;
      this.chosenGroup=group;
    },
    async stackOne(group) {
      if (this.busy || !this.eligibleMembers(group).length) {
        return;
      }
      this.busy = true;
      try {
        await api.post("similarity/stacks", { Filter:this.filter, Versions:[group.Version], Preferred:{[group.Version]:this.chosenDefault}, Confirmations:this.filter.Quorum });
        this.chosenGroup=null; await this.refresh(this.preview);
      } catch (err) {
        this.chosenGroup=null;this.failure(err);
      } finally {
        this.busy=false;
      }
    },
    threshold(id) {
      return id === "sha1" ? 100 : this.searchMinimum[id] ?? this.minimum[id];
    },
    algorithmTitle(id) {
      return this.photoVariantIds.has(id) ? id + "-photo" : id;
    },
    // toggleExpanded shows or hides the variants without changing their selection.
    toggleExpanded(id) {
      this.collapsed = this.collapsed.includes(id) ? this.collapsed.filter(key => key !== id) : [...this.collapsed, id];
    },
    // selectGroup updates all variants and keeps unrelated selections.
    selectGroup(group, value) {
      const ids = new Set(group.selectable.map(a => a.ID));
      const remaining = this.selected.filter(id => !ids.has(id));
      this.selected = value ? [...remaining, ...ids] : remaining;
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
        const finished = Object.keys(this.jobs).filter(id => this.jobs[id].State === "running" && data.Jobs[id]?.State !== "running");
        if (initial || Object.keys(this.jobs).length || Object.keys(data.Jobs).length) this.jobs = data.Jobs;
        this.windowsShortcuts = !!data.WindowsShortcuts;
        if (initial) {
          this.algorithms = data.Algorithms;
          for (const algorithm of this.algorithms) {
            const setting = data.Settings?.find(s => s.Algorithm === algorithm.ID);
            this.minimum[algorithm.ID] = setting?.Minimum ?? algorithm.Minimum;
            this.incremental[algorithm.ID] = setting?.Incremental ?? false;
          }
          return new Set(data.Settings?.map(setting => setting.Algorithm));
        }
        if ((finished.length || Date.now() >= this.nextAvailability) && !this.availabilityRequest) await this.loadAvailability();
        if (!this.busy && this.view === "groups" && this.searched && !this.saved && finished.some(id => this.selected.includes(id))) {
          await this.refresh(this.preview, true);
        }
      } catch (err) {
        this.failure(err);
      }
    },
    // scan starts one extractor and follows its progress.
    async scan(id, minimum = this.minimum[id]) {
      try {
        await api.post("similarity/scans/" + id, { Minimum: minimum, Incremental: this.incremental[id] });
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
          await this.scan(id, this.threshold(id));
        }
      }
    },
    // cancelSearch restores pagination to the last page that actually loaded.
    cancelSearch() {
      if (!this.request) return;
      this.request.abort();
      this.request = null;
      this.busy = false;
      this.page = this.searched ? this.shownPage : 1;
      if (this.searched) this.count = this.shownCount;
    },
    // showSaved lists the persisted memberships independently of the search thresholds.
    showSaved(keepPage = false) {
      if (!keepPage) this.page = 1;
      return this.loadPage(null, false);
    },
    // refresh uses the same confirmation count for normal searches and stack previews.
    async refresh(preview, keepPage = false, availability = null) {
      if (this.disposed || (!this.availabilityReady && !availability) || this.view !== "groups" || !this.selected.length || !this.algorithms.length) {
        return;
      }
      if (!keepPage) {
        this.page = 1;
      }
      const filter = {
        Minimum: Object.fromEntries(this.selected.map(id => [id, this.threshold(id)])),
        Maximum: Object.fromEntries(this.selected.map(id => [id,id === "sha1" ? 100 : this.searchMaximum[id] ?? 100])),
        Stack: this.stackMode, IncludeIgnored: this.includeIgnored, Quorum: this.quorum,
        Kind: this.kind === "photo-in-video" ? "all" : this.kind,
        Order: this.order,
        Offset: (this.page - 1) * this.count,
        Count: this.count,
      };
      return this.loadPage(filter, preview, availability);
    },
    // loadPage cancels superseded queries and only commits the latest authorized response.
    async loadPage(filter, preview, availability = null) {
      this.request?.abort();
      const request = new AbortController();
      const { signal } = request;
      this.request = request;
      this.busy = true;
      this.error = "";
      try {
        const params = { offset: (this.page - 1) * this.count, count: this.count };
        const response = filter ? api.post("similarity/groups", filter, { signal }) : api.get("similarity/stacks", { params, signal });
        const [{ data }, changed] = await Promise.all([response, availability]);
        if (signal.aborted || changed || (filter && !this.availabilityReady)) return;
        this.saved = !filter;
        this.filter = filter;
        this.preview = preview;
        this.pending = data.Pending || [];
        this.partial = data.Partial || [];
        this.groups = markRaw(data.Groups || []);
        this.selectedFindings = [];
        this.total = data.Total;
        this.searched = true;
        this.shownPage = this.page;
        this.shownCount = this.count;
      } catch (err) {
        if (signal.aborted) return;
        this.cancelSearch();
        if ([401, 403, 409].includes(err.response?.status)) {
          this.groups = [];
          this.selectedFindings = [];
          this.filter = null;
          this.total = 0;
          this.searched = false;
        }
        this.failure(err);
      } finally {
        if (this.request === request) {
          this.request = null;
          this.busy = false;
        }
      }
    },
    // apply saves the exact versions confirmed in the preview.
    async apply() {
      try {
        const versions = this.stackable.map(group => group.Version);
        const preferred = Object.fromEntries(versions.filter(version => this.preferred[version]).map(version => [version, this.preferred[version]]));
        await api.post("similarity/stacks", { Filter: this.filter, Versions: versions, Preferred: preferred });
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
