<template>
  <v-container fluid class="pa-0">
    <v-form :disabled="saving" @submit.prevent="search('')">
      <v-row density="compact">
        <v-col cols="12" md="4">
          <v-autocomplete v-model="selected" :items="photoAlgorithms" :loading="!ready" :no-data-text="$gettext('No algorithms with searchable data')" item-value="ID" item-title="ID"
            :label="$gettext('Search Algorithms')" multiple chips closable-chips clearable hide-details />
          <span v-if="ready && !photoAlgorithms.length" class="text-caption" role="status">{{ $gettext("No algorithms with searchable data") }}</span>
        </v-col>
        <v-col cols="12" sm="6" md="2">
          <v-select v-model="quorum" :items="quorumOptions" :disabled="!selected.length"
            :label="$gettext('Required Confirmations')" hide-details />
        </v-col>
        <v-col cols="12" sm="6" md="3"><stack-filter v-model="stackMode" /></v-col>
        <v-col cols="auto"><v-checkbox v-model="includeIgnored" :label="$gettext('Include ignored results')" density="compact" hide-details /></v-col>
        <v-col cols="12" md="3">
          <v-text-field v-model.trim="fileUID" :label="$gettext('File UID (optional)')" clearable hide-details />
        </v-col>
        <v-col v-for="id in selected.filter(id => photoAlgorithms.some(a => a.ID === id))" :key="id" cols="12" sm="6" lg="4">
          <score-range :label="id" :model-value="range(id)" @update:model-value="ranges[id] = $event" />
        </v-col>
        <v-col class="d-flex align-center ga-2">
          <v-btn type="submit" :disabled="!ready || !selected.length || busy">{{ $gettext("Search") }}</v-btn>
          <v-btn v-if="request" @click="cancel">{{ $gettext("Cancel Search") }}</v-btn>
        </v-col>
      </v-row>
    </v-form>
    <v-alert v-if="error" type="error" density="compact">{{ error }}</v-alert>
    <div v-if="busy" class="my-3" role="status">
      <v-progress-linear :indeterminate="!progress?.Total" :model-value="progress?.Total ? progress.Processed * 100 / progress.Total : 0" />
      <span v-if="progress?.Total" class="text-caption">{{ $gettext("Search Progress") }} · {{ progress.Processed }} / {{ progress.Total }}</span>
    </div>
    <similarity-batch v-if="canUpdate" :count="checkedPairs.length" :total="result?.Pairs.length || 0"
      :payload="{ Pairs: checkedPairs.map(pair => reviewPair(pair).Pair) }"
      :choices="choices" :disabled="busy"
      @select-all="checkAllPairs" @done="finishBatch" />
    <v-alert v-if="distinctResult" type="success" density="compact" closable @click:close="distinctResult = null">
      {{ $gettext("Pairs marked distinct") }} {{ distinctResult.DistinctCount }}
    </v-alert>
    <v-alert v-if="reviewAlbum" type="success" density="compact" closable @click:close="reviewAlbum = ''">
      {{ $gettext("Sequence created") }}
      <v-btn variant="text" :to="{name: 'album', params: {album: reviewAlbum, slug: 'view'}}">{{ $gettext("Open sequence") }}</v-btn>
    </v-alert>
    <div v-if="combineProgress" role="status">{{ $gettext("Combine all results") }} · {{ combineProgress }}</div>
    <v-alert v-if="bulkResult" :type="bulkResult.Error ? 'warning' : 'success'" density="compact" closable>
      {{ $gettext("Stacks changed") }} {{ bulkResult.Stacks }} · {{ $gettext("Sequences") }} {{ bulkResult.Sequences }} · {{ $gettext("Skipped") }} {{ bulkResult.Skipped }}
      <div v-for="(n, reason) in bulkResult.Reasons" :key="reason">{{ reason }} · {{ n }}</div>
      <div v-if="bulkResult.Error" role="alert">{{ bulkResult.Error }}</div>
    </v-alert>
    <v-select :model-value="count" :items="[25,50,100]" :label="$gettext('Items per page')" density="compact" hide-details style="max-width:12rem" @update:model-value="resizePage" />
    <template v-if="result">
      <section v-if="result.Coverage" class="my-3" :aria-label="$gettext('Signature Coverage')">
        <strong>{{ $gettext("Signature Coverage") }}</strong>
        <div v-for="(coverage, id) in result.Coverage" :key="id" class="text-body-2">
          {{ id }} · {{ $gettext("Indexed files") }} {{ coverage.Indexed }} / {{ coverage.Eligible }}
          <span v-if="coverage.Missing"> · {{ $gettext("Missing signatures") }} {{ coverage.Missing }}</span>
          <span v-if="coverage.Verifying"> · {{ $gettext("Verifying saved preview signatures") }} {{ coverage.Verifying }}</span>
          <span v-if="coverage.Stale"> · {{ $gettext("Outdated or invalid signatures") }} {{ coverage.Stale }}</span>
        </div>
      </section>
      <p v-if="fileUID && !result.SourceReady">{{ $gettext("The selected file has too few valid signatures for this confirmation count.") }}</p>
      <p v-else-if="!result.Pairs.length">{{ $gettext("No matching items found.") }}</p>
      <div class="d-flex align-center ga-2 flex-wrap">
        <v-btn v-if="result.Pairs.length && canUpdate && stackMode !== 'stacked'" :disabled="busy" color="primary" @click="bulkDialog = true">{{ $gettext("Combine all results") }}</v-btn>
        <v-btn :disabled="!history.length || busy" @click="previous">{{ $gettext("Previous") }}</v-btn>
        <span>{{ history.length + 1 }}</span>
        <v-btn :disabled="!result.Next || busy" @click="search(result.Next, 'next')">{{ $gettext("Next") }}</v-btn>
      </div>
      <deferred-result v-for="(pair, index) in result.Pairs" :key="comparisonKey(pair)" :ref="'result-' + comparisonKey(pair)"
        v-slot="{ interactive }" v-memo="[pair, applied, busy, saving, canUpdate, $config.previewToken, $config.downloadToken, selectedFindings.includes(pair.Version), choices[pair.Version]]"
        :eager="index < 2" class="pa-3">
        <div class="d-flex align-center ga-3 mb-2">
          <input v-if="canUpdate" type="checkbox" :checked="selectedFindings.includes(pair.Version)"
            :aria-label="$gettext('Select result') + ' · ' + pair.Left.Name + ' / ' + pair.Right.Name" @change="checkPair(pair, $event.target.checked)" />
          <similarity-compare v-if="interactive" :ref="comparisonKey(pair)" :initial-review="() => $refs['suggestion-'+pair.Version]?.[0]?.load()" :items="[pair.Left,pair.Right]" :review="reviewPair(pair)"
            :previous-finding="index > 0 || history.length > 0" :next-finding="index + 1 < result.Pairs.length || !!result.Next"
            @navigate="moveComparison(index, $event)" @reviewed="finishComparison(pair, index, $event)" />
        </div>
        <review-suggestion v-if="interactive && canUpdate" :ref="'suggestion-'+pair.Version" :items="[pair.Left,pair.Right]"
          :choice="choices[pair.Version]" :review="reviewPair(pair)" @choose="choose(pair.Version,$event)" />
        <strong>{{ $gettext("Confirmations") }} {{ pair.Votes.length }} / {{ selected.length }} · {{ $gettext("Mean Similarity") }} {{ formatScore(pair.Score) }}%</strong>
        <div v-for="vote in pair.Votes" :key="vote.Algorithm" class="text-body-2">
          {{ vote.Algorithm }} · {{ formatScore(vote.Score) }}% · {{ $gettext("Raw Score") }} {{ vote.Native }}
          <span v-if="vote.Detail"> · {{ vote.Detail }}</span>
        </div>
        <ul class="similarity-files">
          <li v-for="item in [pair.Left, pair.Right]" :key="item.FileUID">
            <img :loading="index === 0 ? 'eager' : 'lazy'" decoding="async" class="me-3" width="80" height="64"
              :src="$config.contentUri + '/t/' + item.Hash + '/' + $config.previewToken + '/tile_224'" :alt="item.Name" />
            <div>
              <a :href="$config.apiUri + '/dl/' + item.Hash + '?t=' + encodeURIComponent($config.downloadToken)" target="_blank" rel="noopener" class="text-wrap">{{ item.Name }}</a>
              <div>{{ formatSize(item.Size) }} KB · {{ item.Width }} × {{ item.Height }}<span v-if="!canUpdate"> · SHA-1 {{ item.Hash }}</span></div>
              <v-btn v-if="interactive && fileUID !== item.FileUID" :disabled="saving" size="small" variant="text" @click="neighbors(item.FileUID)">{{ $gettext("Find matches for this file") }}</v-btn>
            </div>
          </li>
        </ul>
        <v-btn v-if="interactive && !pair.Stacked && canUpdate" :disabled="busy || pair.StackConflict" @click="selectPair(pair)">{{ $gettext("Stack selected files") }}</v-btn>
        <span v-if="pair.Stacked">{{ $gettext("Already stacked") }}</span>
        <span v-if="pair.StackConflict">{{ $gettext("Files belong to different stacks.") }}</span>
      </deferred-result>
    </template>
    <v-dialog ref="dialog" :model-value="bulkDialog || !!chosen" max-width="600" @update:model-value="closeDialog"
      @after-enter="afterEnter" @after-leave="afterLeave">
      <v-card v-if="bulkDialog" :title="$gettext('Combine all results')">
        <v-card-text>
          {{ $gettext("Combine results from every page using the suggested actions and your changes?") }}
          <p class="mt-3">{{ $gettext("Results requiring manual review are skipped. The server checks each finding again before applying it.") }}</p>
          <p v-if="partialCoverage" class="mt-3">{{ $gettext("The search has partial coverage. Only results found so far will be considered.") }}</p>
        </v-card-text>
        <v-card-actions><v-btn @click="closeDialog">{{ $gettext("Cancel") }}</v-btn><v-btn :disabled="busy" color="primary" @click="stackAll">{{ $gettext("Combine all results") }}</v-btn></v-card-actions>
      </v-card>
      <v-card v-else-if="chosen" :title="$gettext('Stack selected files')">
        <v-card-text>
          <p v-if="chosen.ExtendsStack">{{ $gettext("The existing stack keeps its default.") }}</p>
          <v-radio-group v-else v-model="preferred" :label="$gettext('Default Photo')">
            <v-radio v-for="item in [chosen.Left,chosen.Right]" :key="item.FileUID" :value="item.UID" :label="item.Name" />
          </v-radio-group>
        </v-card-text>
        <v-card-actions><v-btn @click="closeDialog">{{ $gettext("Cancel") }}</v-btn><v-btn :disabled="busy" @click="stackPair">{{ $gettext("Stack selected files") }}</v-btn></v-card-actions>
      </v-card>
    </v-dialog>
  </v-container>
</template>
<script>
import { markRaw } from "vue";
import DeferredResult from "./deferred-result.vue";
import ScoreRange from "./score-range.vue";
import StackFilter from "./stack-filter.vue";
import SimilarityCompare from "./similarity-compare.vue";
import SimilarityBatch from "./similarity-batch.vue";
import { combineResults } from "./combine-results";
import ReviewSuggestion from "./review-suggestion.vue";
import { nextFindingIndex } from "./next-similarity-finding";
import api from "common/api";

const endpoint = "similarity/pairs/photos";

// getRandomValues also works for a library served over HTTP on the local network.
function requestID() {
  const bytes = crypto.getRandomValues(new Uint8Array(16));
  bytes[6] = (bytes[6] & 15) | 64;
  bytes[8] = (bytes[8] & 63) | 128;
  const hex = Array.from(bytes, (byte) => byte.toString(16).padStart(2, "0")).join("");
  return [hex.slice(0, 8), hex.slice(8, 12), hex.slice(12, 16), hex.slice(16, 20), hex.slice(20)].join("-");
}

export default {
  name: "PhotoPairs",
  components: { DeferredResult, ReviewSuggestion, SimilarityBatch, ScoreRange, StackFilter, SimilarityCompare },
  emits: ["source-change"],
  props: {
    ready: { type: Boolean, required: true },
    source: { type: String, default: "" },
    algorithms: { type: Array, required: true },
  },
  data() {
    return {
      count: 25, initialSearch: true, selected: ["dhash"], ranges: { dhash: [90, 100] }, quorum: 1, stackMode: "all", fileUID: this.source,
      result: null, applied: null, cursor: "", history: [], error: "", request: null, progress: null, timer: null,
      chosen: null, includeIgnored: false, selectedFindings: [], distinctResult: null, reviewAlbum: "", preferred: "", choices: {}, combineProgress: "", bulkDialog: false, bulkResult: null, saving: false, disposed: false,
    };
  },
  computed: {
    // formatters shares locale-aware number formatters across all rows in the page.
    formatters() {
      const locale = document.documentElement.lang.replace(/_/g, "-") || undefined;
      return {
        score: new Intl.NumberFormat(locale, { maximumFractionDigits: 4 }),
        size: new Intl.NumberFormat(locale, { maximumFractionDigits: 1 }),
      };
    },
    photoAlgorithms() {
      return this.algorithms.filter(a => a.Kind === "image");
    },
    availableKey() { return this.ready ? JSON.stringify(this.photoAlgorithms.map(a => a.ID)) : ""; },
    quorumOptions() {
      return this.selected.map((_, i) => i + 1);
    },
    filter() {
      const Minimum = {}, Maximum = {};
      for (const id of this.selected) {
        [Minimum[id], Maximum[id]] = this.range(id);
      }
      return { Algorithms: [...this.selected], Minimum, Maximum, Quorum: this.quorum, Stack: this.stackMode, IncludeIgnored: this.includeIgnored, FileUID: this.fileUID || "", Count: this.count };
    },
    checkedPairs() {
      return (this.result?.Pairs || []).filter(pair => this.selectedFindings.includes(pair.Version));
    },
    busy() {
      return !!this.request || this.saving;
    },
    canUpdate() {
      return !this.$config.deny("photos", "update");
    },
    partialCoverage() {
      return Object.values(this.result?.Coverage || {}).some(c => c.Missing || c.Verifying || c.Stale);
    },
  },
  watch: {
    fileUID(value) { this.$emit("source-change", value || ""); },
    source(value) { this.fileUID = value; },
    availableKey() { this.syncOptions(); },
    selected() {
      this.quorum = Math.max(1, Math.min(this.quorum, this.selected.length));
    },
    filter(current, previous) {
      if (JSON.stringify({ ...current, Count: 0 }) !== JSON.stringify({ ...previous, Count: 0 })) this.choices = {};
      this.reset();
    },
  },
  mounted() {
    this.syncOptions();
  },
  beforeUnmount() {
    this.disposed = true;
    this.cancel();
  },
  methods: {
    syncOptions() {
      if (!this.ready) return;
      const ids = this.photoAlgorithms.map(a => a.ID);
      const selected = this.selected.filter(id => ids.includes(id));
      if ((this.initialSearch || this.selected.length) && !selected.length && ids.length) selected.push(ids[0]);
      if (JSON.stringify(selected) !== JSON.stringify(this.selected)) this.selected = selected;
      if (this.initialSearch && selected.length) {
        this.initialSearch = false;
        this.$nextTick(() => this.search(""));
      }
    },
    async resizePage(n) {
      if (![25,50,100].includes(n) || n === this.count) return;
      this.count=n;
      await this.$nextTick(); await this.search("");
    },
    choose(version,choice) { if (choice) this.choices[version]=choice; else delete this.choices[version]; },
    checkPair(pair, checked) {
      this.selectedFindings = checked ? [...this.selectedFindings, pair.Version] : this.selectedFindings.filter(version => version !== pair.Version);
    },
    checkAllPairs(checked) {
      this.selectedFindings = checked ? this.result.Pairs.map(pair => pair.Version) : [];
    },
    async finishBatch() {
      this.selectedFindings = [];
      await this.search(this.cursor, "current");
    },
    comparisonKey(pair) {
      return pair.Left.FileUID + "/" + pair.Right.FileUID;
    },
    reviewPair(pair) {
      if (!this.applied || !this.canUpdate) {
        return null;
      }
      return { Pair: {
        Filter: this.applied, Version: pair.Version, Left: pair.Left.FileUID, Right: pair.Right.FileUID,
        LeftHash: pair.Left.Hash, RightHash: pair.Right.Hash,
      } };
    },
    // showComparison reveals the controls before opening a pair outside the viewport.
    async showComparison(index) {
      await this.$nextTick();
      const item = this.result?.Pairs[index];
      if (!item) {
        return;
      }
      await this.$refs["result-" + this.comparisonKey(item)]?.[0]?.reveal();
      if (this.result?.Pairs[index] === item) {
        this.$refs[this.comparisonKey(item)]?.[0]?.open();
      }
    },
    async moveComparison(index, direction) {
      const next = index + direction;
      if (next >= 0 && next < this.result.Pairs.length) {
        return this.showComparison(next);
      }
      if (direction > 0) {
        await this.search(this.result.Next, "next");
      } else {
        await this.previous();
      }
      return this.showComparison(direction > 0 ? 0 : (this.result?.Pairs.length || 0) - 1);
    },
    findingKey(pair) {
      const [left, right] = [pair.Left.LibraryUID || pair.Left.UID, pair.Right.LibraryUID || pair.Right.UID].sort();
      return left === right ? this.comparisonKey(pair) : left + "/" + right;
    },
    async finishComparison(pair, index, result) {
      const current = this.findingKey(pair);
      const successors = (this.result?.Pairs || []).slice(index + 1).map(this.findingKey);
      if (result.AlbumUID) {
        this.reviewAlbum = result.AlbumUID;
      }
      this.distinctResult = result.DistinctCount ? result : null;
      await this.search(this.cursor, "current");
      const pairs = this.result?.Pairs || [];
      const next = nextFindingIndex(pairs.map(this.findingKey), current, successors, index);
      if (next < pairs.length) {
        return this.showComparison(next);
      }
      if (this.result?.Next) {
        return this.moveComparison(pairs.length - 1, 1);
      }
      if (!pairs.length && this.history.length) {
        await this.previous();
      }
    },
    afterEnter() {
      this.$view.enter(this);
    },
    afterLeave() {
      this.$view.leave(this);
    },
    formatScore(n) {
      return this.formatters.score.format(n);
    },
    formatSize(n) {
      return this.formatters.size.format(n / 1024);
    },
    range(id) {
      return this.ranges[id] || [this.photoAlgorithms.find(a => a.ID === id)?.Minimum ?? 90, 100];
    },
    closeDialog() {
      this.chosen = null;
      this.bulkDialog = false;
    },
    selectPair(pair) {
      const { Left: a, Right: b } = pair;
      const pixels = i => i.Width * i.Height;
      const best = pixels(a) > pixels(b) || pixels(a) === pixels(b) && a.Size >= b.Size ? a : b;
      this.preferred = best.UID;
      this.chosen = pair;
    },
    stackPair() {
      const p = this.chosen;
      if (!p || !this.applied || this.busy) {
        return;
      }
      return this.save("stack", {
        Filter: this.applied, Version: p.Version, Left: p.Left.FileUID, Right: p.Right.FileUID,
        LeftHash: p.Left.Hash, RightHash: p.Right.Hash, Preferred: this.preferred,
      });
    },
    async stackAll() {
      if (!this.applied || this.busy) {
        return;
      }
      this.bulkDialog=false; this.saving=true;
      try {
        const result=await combineResults(this.applied,{...this.choices},true,(i,n)=>{this.combineProgress=i+" / "+n});
        await this.search(""); this.bulkResult=result;
      } catch (err) { this.error=err.response?.data?.error || err.message; }
      finally {this.saving=false; this.combineProgress="";}
      return;
    },
    async save(action, payload) {
      this.closeDialog();
      this.saving = true;
      this.error = "";
      try {
        const { data } = await api.post(endpoint + "/" + action, payload);
        if (!this.disposed) {
          await this.search("");
          this.bulkResult = action === "stack-all" ? data : null;
        }
      } catch (err) {
        if (!this.disposed) {
          if ([403, 409].includes(err.response?.status)) {
            this.reset();
          }
          this.error = err.response?.data?.error || err.message;
        }
      } finally {
        this.saving = false;
      }
    },
    cancel() {
      this.request?.abort();
      this.request = null;
      clearTimeout(this.timer);
      this.progress = null;
    },
    reset() {
      this.cancel();
      this.closeDialog();
      this.bulkResult = null;
      this.result = null;
      this.selectedFindings = [];
      this.applied = null;
      this.history = [];
      this.cursor = "";
      this.error = "";
    },
    // neighbors lets syncOptions search once the new source's available algorithms arrive.
    neighbors(uid) {
      this.initialSearch = true;
      this.fileUID = uid;
    },
    previous() {
      return this.search(this.history[this.history.length - 1], "previous");
    },
    pollProgress(request, id) {
      // Fast queries finish before the first poll. A slow poll never replaces a later search.
      this.timer = setTimeout(async () => {
        try {
          const response = await api.get(endpoint + "/progress/" + id, {
            signal: request.signal,
            validateStatus: status => status === 200 || status === 404,
          });
          if (this.request === request && response.status !== 404) {
            this.progress = response.data;
          }
        } catch {
          // The search response reports authorization and query errors.
        }
        if (this.request === request) {
          this.pollProgress(request, id);
        }
      }, 1500);
    },
    async search(cursor, move = "") {
      if (!this.ready || !this.selected.length || this.disposed) {
        return;
      }
      this.cancel();
      const request = new AbortController();
      const id = requestID();
      const filter = this.filter;
      this.request = request;
      this.error = "";
      this.pollProgress(request, id);
      try {
        const { data } = await api.post(endpoint, { ...filter, Cursor: cursor, RequestID: id }, { signal: request.signal });
        if (request.signal.aborted) {
          return;
        }
        if (move === "next") {
          this.history.push(this.cursor);
        } else if (move === "previous") {
          this.history.pop();
        } else if (move !== "current") {
          this.history = [];
        }
        this.cursor = cursor;
        this.applied = filter;
        this.result = markRaw(data);
        this.selectedFindings = [];
      } catch (err) {
        if (!request.signal.aborted) {
          if ([403, 409].includes(err.response?.status)) {
            this.reset();
          }
          this.error = err.response?.data?.error || err.message;
        }
      } finally {
        if (this.request === request) {
          this.cancel();
        }
      }
    },
  },
};
</script>
