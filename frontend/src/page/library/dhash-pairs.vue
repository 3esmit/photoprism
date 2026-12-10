<template>
  <v-container fluid class="pa-0">
    <v-form @submit.prevent="search('')">
      <v-row density="compact">
        <v-col cols="12" sm="3"><v-number-input v-model="minimum" :label="$gettext('Minimum Similarity')" :min="0" :max="100" :precision="1" suffix="%" control-variant="hidden" /></v-col>
        <v-col cols="12" sm="6"><v-text-field v-model.trim="fileUID" :label="$gettext('File UID (optional)')" clearable /></v-col>
        <v-col class="d-flex align-center"><v-btn type="submit" :disabled="minimum == null || busy">{{ $gettext("Search") }}</v-btn></v-col>
      </v-row>
    </v-form>
    <v-alert v-if="error" type="error" density="compact">{{ error }}</v-alert>
    <v-progress-linear v-if="busy" indeterminate />
    <template v-if="result">
      <p role="status">{{ $gettext("Indexed files") }}: {{ result.Indexed }} / {{ result.Eligible }}
        <span v-if="result.Missing"> · {{ $gettext("Missing signatures") }}: {{ result.Missing }}</span>
        <span v-if="result.Verifying"> · {{ $gettext("Verifying saved preview signatures") }}: {{ result.Verifying }}</span>
        <span v-if="result.Stale"> · {{ $gettext("Outdated or invalid signatures") }}: {{ result.Stale }}</span>
      </p>
      <p v-if="!result.SourceReady">{{ $gettext("The selected file has no current dHash signature.") }}</p>
      <p v-else-if="!result.Pairs.length">{{ $gettext("No matching items found.") }}</p>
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
      </v-card>
    </template>
  </v-container>
</template>
<script>
import api from "common/api";

export default {
  name: "PLibraryDHashPairs",
  props: { source: { type: String, default: "" } },
  data() {
    return { fileUID: this.source, minimum: 90, result: null, cursor: "", history: [], busy: false, error: "", request: null };
  },
  watch: {
    minimum: "reset",
    fileUID: "reset",
  },
  mounted() {
    this.search("");
  },
  beforeUnmount() {
    this.request?.abort();
  },
  methods: {
    reset() {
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
        const { data } = await api.post("similarity/pairs/dhash", { Minimum: this.minimum, FileUID: this.fileUID || "", Cursor: cursor, Count: 25 }, { signal: request.signal });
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
