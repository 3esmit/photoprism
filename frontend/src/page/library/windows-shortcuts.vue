<template>
  <v-dialog v-model="visible" :persistent="working" max-width="900">
    <v-card>
      <v-card-title class="text-wrap">{{ $gettext("Replace exact copies with Windows shortcuts") }}</v-card-title>
      <v-card-text>
        <p>{{ $gettext("Each confirmed copy is replaced by a .lnk file next to its old location. The shortcut opens the indexed original in Windows.") }}</p>
        <v-progress-linear v-if="working" :indeterminate="!result" :model-value="progress" class="my-3" />
        <v-alert v-if="error" type="error" density="compact" class="my-3">{{ error }}</v-alert>
        <template v-if="plan">
          <p class="my-2">{{ $gettext("Exact copies to check") }} · {{ plan.Total }} · {{ $gettext("Estimated space, up to") }} {{ formatSize(plan.Bytes) }}</p>
          <p v-if="result" class="my-2">
            {{ $gettext("Checked") }} {{ result.Processed }}/{{ plan.Total }} ·
            {{ $gettext("Shortcuts created") }} {{ result.Replaced }} ·
            {{ $gettext("Skipped") }} {{ result.Skipped }} ·
            {{ $gettext("File data removed") }} {{ formatSize(result.Bytes) }}
          </p>
          <ul v-if="result?.Skipped" class="ms-5">
            <li v-for="(total, reason) in result.Reasons" :key="reason">{{ reasonText(reason) }} · {{ total }}</li>
          </ul>
          <v-list v-if="!result" max-height="420" class="overflow-y-auto">
            <v-list-item v-for="item in plan.Items" :key="item.Copy" class="mb-1">
              <template #title><div class="text-wrap">{{ item.Copy }}.lnk</div></template>
              <template #subtitle><div class="text-wrap">{{ $gettext("Opens") }} {{ item.Original }} · {{ formatSize(item.Bytes) }}</div></template>
            </v-list-item>
          </v-list>
          <v-pagination v-if="!result && plan.Total > 25" v-model="page" :length="Math.ceil(plan.Total / 25)" :disabled="working" @update:model-value="loadPage" />
        </template>
      </v-card-text>
      <v-card-actions>
        <v-btn :disabled="working" @click="visible = false">{{ $gettext("Close") }}</v-btn>
        <v-spacer />
        <v-btn v-if="plan && plan.Total > (result?.Processed || 0)" color="primary" variant="flat" :disabled="working || !pageReady" @click="apply">
          {{ $gettext("Confirm replacement") }}
        </v-btn>
      </v-card-actions>
    </v-card>
  </v-dialog>
</template>

<script>
import api from "common/api";

export default {
  name: "PWindowsShortcuts",
  emits: ["applied"],
  data() {
    return { visible: false, working: false, pageReady: false, error: "", plan: null, result: null, page: 1 };
  },
  computed: {
    progress() {
      return this.plan?.Total ? 100 * (this.result?.Processed || 0) / this.plan.Total : 0;
    },
  },
  methods: {
    open(hash = "") {
      this.plan = null;
      this.result = null;
      this.page = 1;
      this.visible = true;
      return this.loadPage(1, hash);
    },
    async loadPage(page, hash = "") {
      this.working = true;
      this.pageReady = false;
      this.error = "";
      try {
        const { data } = await api.post("similarity/duplicates/shortcuts/preview", {
          Hash: hash, Token: this.plan?.Token || "", Offset: (page - 1) * 25,
        });
        this.plan = data;
        this.pageReady = true;
      } catch {
        this.error = this.$gettext("The Windows shortcut preview is unavailable.");
      } finally {
        this.working = false;
      }
    },
    async apply() {
      this.working = true;
      this.error = "";
      let processed = this.result?.Processed || 0;
      try {
        while (processed < this.plan.Total) {
          const { data } = await api.post("similarity/duplicates/shortcuts/apply", {
            Token: this.plan.Token, Offset: processed,
          }, { timeout: 100000 });
          if (data.Processed <= processed) {
            throw new Error("No shortcut progress");
          }
          this.result = data;
          processed = data.Processed;
        }
      } catch {
        this.error = this.$gettext("Replacement paused. Refresh the preview if the operation cannot resume.");
      } finally {
        this.working = false;
        this.$emit("applied");
      }
    },
    formatSize(bytes) {
      if (bytes >= 1073741824) {
        return new Intl.NumberFormat(undefined, { maximumFractionDigits: 2 }).format(bytes / 1073741824) + " GiB";
      }
      return new Intl.NumberFormat(undefined, { maximumFractionDigits: 2 }).format(bytes / 1048576) + " MiB";
    },
    reasonText(reason) {
      switch (reason) {
        case "content_changed": return this.$gettext("File contents changed");
        case "extra_streams": return this.$gettext("Copy contains extra NTFS data");
        case "permissions_differ": return this.$gettext("Copy has different permissions");
        case "shortcut_exists": return this.$gettext("A shortcut already exists");
        case "file_in_use": return this.$gettext("File is in use or protected");
        case "missing": return this.$gettext("File is missing");
        case "unsafe_attributes": return this.$gettext("File is encrypted, offline, or redirected");
        default: return this.$gettext("Windows could not replace the file");
      }
    },
  },
};
</script>
