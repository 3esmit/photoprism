<template>
  <v-container fluid class="pa-0">
    <v-form @submit.prevent="search('')">
      <v-row density="compact">
        <v-col cols="12" md="4"><score-range label="dHash" :model-value="[minimum,maximum]" @update:model-value="setRange" /></v-col>
        <v-col cols="12" md="3"><stack-filter v-model="stackMode" /></v-col>
        <v-col cols="12" md="3"><v-text-field v-model.trim="fileUID" :label="$gettext('File UID (optional)')" clearable /></v-col>
        <v-col class="d-flex align-center"><v-btn type="submit" :disabled="minimum == null || busy">{{ $gettext("Search") }}</v-btn></v-col>
      </v-row>
    </v-form>
    <v-alert v-if="error" type="error" density="compact">{{ error }}</v-alert>
    <v-progress-linear v-if="busy" indeterminate />
    <v-alert v-if="bulkResult" type="success" density="compact" closable>
      {{ $gettext("Stacks changed") }} {{ bulkResult.Groups }} · {{ $gettext("Files added") }} {{ bulkResult.Added }} · {{ $gettext("Skipped") }} {{ bulkResult.Skipped }}
    </v-alert>
    <template v-if="result">
      <p role="status">{{ $gettext("Indexed files") }}: {{ result.Indexed }} / {{ result.Eligible }}
        <span v-if="result.Missing"> · {{ $gettext("Missing signatures") }}: {{ result.Missing }}</span>
        <span v-if="result.Verifying"> · {{ $gettext("Verifying saved preview signatures") }}: {{ result.Verifying }}</span>
        <span v-if="result.Stale"> · {{ $gettext("Outdated or invalid signatures") }}: {{ result.Stale }}</span>
      </p>
      <p v-if="!result.SourceReady">{{ $gettext("The selected file has no current dHash signature.") }}</p>
      <p v-else-if="!result.Pairs.length">{{ $gettext("No matching items found.") }}</p>
      <v-btn v-if="result.Pairs.length && !$config.deny('photos','update')" :disabled="busy || stackMode === 'stacked'" color="primary" @click="bulkDialog=true">{{ $gettext("Stack all") }}</v-btn>
      <div class="d-flex align-center ga-2">
        <v-btn :disabled="!history.length || busy" @click="previous">{{ $gettext("Previous") }}</v-btn>
        <span>{{ history.length + 1 }}</span>
        <v-btn :disabled="!result.Next || busy" @click="search(result.Next, 'next')">{{ $gettext("Next") }}</v-btn>
      </div>
      <v-card v-for="pair in result.Pairs" :key="pair.Left.FileUID + '/' + pair.Right.FileUID" class="my-3 pa-3" variant="outlined">
        <strong>dHash · {{ pair.Score }}% · {{ pair.Distance }} / 64 bits</strong>
        <v-list>
          <v-list-item v-for="item in [pair.Left, pair.Right]" :key="item.FileUID">
            <template #prepend><img loading="lazy" class="me-3" width="80" height="64" style="object-fit:contain" :src="$config.contentUri + '/t/' + item.Hash + '/' + $config.previewToken + '/tile_224'" :alt="item.Name" /></template>
            <a :href="$config.apiUri + '/dl/' + item.Hash + '?t=' + encodeURIComponent($config.downloadToken)" target="_blank" rel="noopener" class="text-wrap">{{ item.Name }}</a>
            <div>{{ Math.round(item.Size / 1024) }} KB · {{ item.Width }} × {{ item.Height }}</div>
            <v-btn v-if="fileUID !== item.FileUID" size="small" variant="text" @click="neighbors(item.FileUID)">{{ $gettext("Find matches for this file") }}</v-btn>
          </v-list-item>
        </v-list>
        <similarity-compare :items="[pair.Left,pair.Right]" />
        <v-btn v-if="!pair.Stacked && !$config.deny('photos','update')" :disabled="busy || pair.StackConflict" @click="selectPair(pair)">{{ $gettext("Stack selected files") }}</v-btn>
        <span v-if="pair.Stacked">{{ $gettext("Already stacked") }}</span>
        <span v-if="pair.StackConflict">{{ $gettext("Files belong to different stacks.") }}</span>
      </v-card>
    </template>
    <v-dialog v-model="bulkDialog" :persistent="false" max-width="600">
      <v-card :title="$gettext('Stack all')">
        <v-card-text>
          {{ $gettext("Stack eligible results from every page using the current filters?") }}
          <p class="mt-3">{{ $gettext("Matches that would join different stacks or overlapping groups are skipped.") }}</p>
          <p v-if="result && (result.Missing || result.Stale || result.Verifying)" class="mt-3">{{ $gettext("The search has partial coverage. Only results found so far will be considered.") }}</p>
        </v-card-text>
        <v-card-actions><v-btn @click="bulkDialog=false">{{ $gettext("Cancel") }}</v-btn><v-btn :disabled="busy" color="primary" @click="stackAll">{{ $gettext("Stack all") }}</v-btn></v-card-actions>
      </v-card>
    </v-dialog>
    <v-dialog :persistent="false" :model-value="!!chosen" max-width="600" @update:model-value="chosen=null">
      <v-card v-if="chosen" :title="$gettext('Stack selected files')">
        <v-card-text><p v-if="chosen.ExtendsStack">{{ $gettext("The existing stack keeps its default.") }}</p><v-radio-group v-else v-model="preferred" :label="$gettext('Default Photo')">
          <v-radio v-for="item in [chosen.Left,chosen.Right]" :key="item.FileUID" :value="item.UID" :label="item.Name" />
        </v-radio-group></v-card-text>
        <v-card-actions><v-btn @click="chosen=null">{{ $gettext("Cancel") }}</v-btn><v-btn :disabled="busy" @click="stackPair">{{ $gettext("Stack selected files") }}</v-btn></v-card-actions>
      </v-card>
    </v-dialog>
  </v-container>
</template>
<script>
import ScoreRange from "./score-range.vue";
import StackFilter from "./stack-filter.vue";
import SimilarityCompare from "./similarity-compare.vue";
import api from "common/api";

export default {
  name: "PLibraryDHashPairs",
  components: { ScoreRange, StackFilter, SimilarityCompare },
  props: { source: { type: String, default: "" } },
  data() {
    return { fileUID: this.source, minimum: 90, maximum:100,stackMode:"all",chosen:null,preferred:"",bulkDialog:false,bulkResult:null, result: null, cursor: "", history: [], busy: false, error: "", request: null };
  },
  watch: {
    minimum: "reset", maximum:"reset", stackMode:"reset",
    fileUID: "reset",
  },
  mounted() {
    this.search("");
  },
  beforeUnmount() {
    this.request?.abort();
  },
  methods: {
    async stackAll() {
      if (this.busy || !this.result) {
        return;
      }
      this.bulkDialog=false;
      this.busy=true;
      this.error="";
      try {
        const { data } = await api.post("similarity/pairs/dhash/stack-all", { Minimum:this.minimum, Maximum:this.maximum, Stack:this.stackMode, FileUID:this.fileUID || "", Count:25 });
        await this.search("");
        this.bulkResult=data;
      } catch (err) {
        this.error=err.response?.data?.error || err.message;
      } finally {
        this.busy=false;
      }
    },
    setRange(range) {
      [this.minimum,this.maximum]=range;
    },
    selectPair(pair) {
      const {Left:a,Right:b}=pair;
      const pixels=i=>i.Width*i.Height;
      const best=pixels(a)>pixels(b) || pixels(a)===pixels(b) && a.Size>=b.Size ? a : b;
      this.preferred=best.UID; this.chosen=pair;
    },
    async stackPair() {
      const pair=this.chosen;
      if (!pair || this.busy) {
        return;
      }
      this.busy=true;
      try {
        await api.post("similarity/pairs/dhash/stack",{Filter:{Minimum:this.minimum,Maximum:this.maximum,Stack:this.stackMode,FileUID:this.fileUID||""},
          Left:pair.Left.FileUID,Right:pair.Right.FileUID,LeftHash:pair.Left.Hash,RightHash:pair.Right.Hash,Preferred:this.preferred});
        this.chosen=null;await this.search("");
      } catch (err) {
        this.error=err.response?.data?.error || err.message;this.chosen=null;
      } finally {
        this.busy=false;
      }
    },
    reset() {
      this.chosen=null;
      this.bulkDialog=false;
      this.bulkResult=null;
      this.request?.abort();
      this.result = null;
      this.history = [];
      this.cursor = "";
      this.error = "";
      this.busy = false;
    },
    async neighbors(uid) {
      this.fileUID = uid;
      await this.$nextTick();
      await this.search("");
    },
    previous() {
      this.search(this.history[this.history.length - 1], "previous");
    },
    async search(cursor, move = "") {
      this.request?.abort();
      const request = new AbortController();
      this.request = request;
      this.busy = true;
      this.error = "";
      try {
        const { data } = await api.post("similarity/pairs/dhash", { Minimum: this.minimum, Maximum:this.maximum, Stack:this.stackMode, FileUID: this.fileUID || "", Cursor: cursor, Count: 25 }, { signal: request.signal });
        if (request.signal.aborted) {
          return;
        }
        if (move === "next") {
          this.history.push(this.cursor);
        } else if (move === "previous") {
          this.history.pop();
        } else {
          this.history = [];
        }
        this.cursor = cursor;
        this.result = data;
      } catch (err) {
        if (!request.signal.aborted) {
          if (err.response?.status === 409) {
            this.result = null; this.history = [];
          }
          this.error = err.response?.data?.error || err.message;
        }
      } finally {
        if (!request.signal.aborted) {
          this.busy = false;
        }
      }
    },
  },
};
</script>
