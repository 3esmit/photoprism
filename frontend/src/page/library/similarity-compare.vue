<template>
  <v-btn v-if="visual.length >= 2" color="primary" variant="flat" prepend-icon="mdi-compare" @click="open">{{ $gettext("Show comparison") }}</v-btn>
  <v-dialog v-if="dialog" fullscreen :persistent="applying" :model-value="dialog" @update:model-value="close">
    <v-card class="fullscreen-comparison" @keydown.left="navigateSlide($event, -1)" @keydown.right="navigateSlide($event, 1)">
      <v-card-title class="d-flex align-center">{{ $gettext("Show comparison") }}<v-spacer />
        <v-btn icon="mdi-chevron-left" :aria-label="$gettext('Previous finding')" :disabled="!previousFinding || applying" @click="navigate(-1)" />
        <v-btn icon="mdi-chevron-right" :aria-label="$gettext('Next finding')" :disabled="!nextFinding || applying" @click="navigate(1)" />
        <v-btn :disabled="applying" icon="mdi-close" :aria-label="$gettext('Close')" @click="close" />
      </v-card-title>
      <v-card-text class="comparison-content">
        <v-alert v-if="error" type="warning" density="compact">{{ error }}</v-alert>
        <div v-if="entry" class="comparison-stage">
          <img v-if="entry.item.Kind === 'photo' || (entry.sample != null && !playingVideo)" :key="entry.key"
            :src="still || undefined" :alt="entry.item.Name" />
          <div v-else-if="entry.item.Kind === 'video'" class="comparison-players">
            <div v-for="(item, i) in players" :key="item.FileUID">
              <v-select v-if="videos.length > 2" :model-value="item.FileUID" :items="videos" item-title="Name" item-value="FileUID"
                :aria-label="$gettext('Video')" @update:model-value="chooseVideo(i, $event)" />
              <video :ref="el => nodes[i] = el" :src="videoUrl(item)" :muted="i > 0" playsinline preload="metadata"
                @loadedmetadata="position(i)" @timeupdate="tick(i)" @ended="pauseVideos" @error="mediaError" />
              <div class="text-caption text-wrap">{{ item.Name }}</div>
            </div>
          </div>
          <audio v-else-if="entry.item.Kind === 'audio'" :key="entry.key" :src="audioUrl(entry.item)" controls preload="metadata" />
        </div>
        <div v-if="entry" class="text-wrap mt-2">
          <strong>{{ index + 1 }} / {{ slides.length }}</strong> · {{ entry.item.Name }} · {{ entry.item.Width }} × {{ entry.item.Height }}
          <span v-if="entry.sample != null && times[entry.key] != null"> · {{ times[entry.key].toFixed(3) }} s</span>
          <span v-if="entry.global"> · {{ $gettext("Whole-video match") }}</span>
          <div v-for="proof in entry.proofs" :key="proof.key">{{ proof.algorithm }} · {{ proof.score.toFixed(1) }}% {{ proof.transform }}</div>
        </div>
        <div v-if="entry?.item.Kind === 'video' && (entry.sample == null || playingVideo)" class="d-flex align-center ga-2">
          <v-btn :disabled="loading" @click="toggleVideos">{{ videoRunning ? $gettext("Pause") : $gettext("Play video") }}</v-btn>
          <input type="range" min="0" :max="duration" step="0.05" :value="elapsed" :aria-label="$gettext('Video position')" @input="seek(Number($event.target.value))" />
        </div>
        <v-btn v-else-if="entry?.sample != null" :disabled="loading || !still" @click="playHere">{{ $gettext("Play video from this frame") }}</v-btn>
        <div class="d-flex align-center ga-2 mt-3">
          <v-btn :icon="cycling ? 'mdi-pause' : 'mdi-play'" :aria-label="cycling ? $gettext('Pause sequence') : $gettext('Play sequence')" @click="toggleSequence" />
          <input class="comparison-slider" type="range" :aria-label="$gettext('Comparison position')" min="0" :max="Math.max(0,slides.length-1)" step="1"
            :value="index" @input="select(Number($event.target.value))" />
        </div>
        <v-progress-linear v-if="loading || loadingHits" indeterminate />
        <v-btn v-if="jobs.length" :disabled="loadingHits" @click="loadHits">{{ $gettext("Load more matching frames") }}</v-btn>
      </v-card-text>
      <v-card-actions v-if="review" class="review-actions">
        <template v-if="partitioning">
          <similarity-organizer :items="organizerItems" :busy="applying"
            @preview="showItem" @change="updateParts" />
          <p v-if="partitionPlan" class="text-body-2 mt-2">
            {{ $gettext("Stacks to save") }} {{ partitionPlan.StackCount }} · {{ $gettext("Pairs to mark distinct") }} {{ partitionPlan.DistinctCount }}
          </p>
          <p v-if="reviewError" role="alert" class="text-body-2 text-error">{{ reviewError }}</p>
          <div class="d-flex flex-wrap ga-2 mt-2">
            <v-btn :disabled="applying" @click="cancelPartition">{{ $gettext("Cancel") }}</v-btn>
            <v-btn v-if="!partitionPlan" :disabled="applying || parts.length < 2" color="primary" variant="flat" @click="previewPartition">
              {{ $gettext("Review subgroups") }}
            </v-btn>
            <v-btn v-else :disabled="applying" color="primary" variant="flat" @click="applyReview('partition')">
              {{ $gettext("Confirm subgroups") }}
            </v-btn>
          </div>
        </template>
        <template v-else>
        <div v-if="reviewPlan" class="review-selection">
          <label v-for="item in selectableItems" :key="item.UID" class="review-choice">
            <input type="checkbox" :checked="selected.includes(item.UID)" :disabled="applying"
              @change="toggleItem(item.UID, $event.target.checked)" />
            <button type="button" class="review-file" @click="showItem(item)">{{ item.Name }}</button>
          </label>
        </div>
        <div class="review-controls">
          <p v-if="reviewPlan" class="text-body-2">{{ $gettext("Suggested action") }} · {{ actionName(reviewPlan.Default) }}. {{ reviewReason(reviewPlan.Reason) }}</p>
          <div v-if="reviewPlan?.Text" class="text-body-2" role="status">
            <strong>OCR · {{ textStatus(reviewPlan.Text.State) }}</strong>
            <span v-if="reviewPlan.Text.Score != null"> · {{ reviewPlan.Text.Score }}%</span>
            <div v-if="reviewPlan.Text.LeftText">{{ reviewPlan.Text.Left }} · {{ reviewPlan.Text.LeftText }}</div>
            <div v-if="reviewPlan.Text.RightText">{{ reviewPlan.Text.Right }} · {{ reviewPlan.Text.RightText }}</div>
          </div>
          <p v-if="reviewError" role="alert" class="text-body-2 text-error">{{ reviewError }}</p>
          <v-progress-linear v-if="reviewLoading || applying" indeterminate class="my-2" />
          <div v-if="reviewPlan" class="d-flex flex-wrap ga-2 mt-2">
            <v-btn color="primary" variant="flat" :disabled="reviewLoading || applying || reviewPlan.Default === 'review'" @click="applyReview('default')">
              {{ $gettext("Apply default") }} ({{ actionName(reviewPlan.Default) }})
            </v-btn>
            <v-btn :disabled="reviewLoading || applying || !reviewPlan.CanStack" @click="applyReview('stack')">{{ $gettext("Apply stacking") }}</v-btn>
            <v-btn :disabled="reviewLoading || applying || !reviewPlan.CanSequence" @click="applyReview('sequence')">{{ $gettext("Apply sequence") }}</v-btn>
            <v-btn :disabled="reviewLoading || applying || !reviewPlan.CanDistinct" @click="applyReview('distinct')">
              {{ $gettext("Mark selected photos as distinct") }}
            </v-btn>
            <v-btn v-if="reviewPlan.CanPartition" :disabled="applying" @click="startPartition">{{ $gettext("Organize subgroups") }}</v-btn>
            <v-btn :disabled="reviewLoading || applying" @click="applyReview('ignore')">{{ $gettext("Ignore finding") }}</v-btn>
          </div>
        </div>
        </template>
      </v-card-actions>
    </v-card>
  </v-dialog>
</template>
<script>
import api from "common/api";
import SimilarityOrganizer from "./similarity-organizer.vue";

const frameKey = (file, sample) => file.FileUID + "/" + sample;

export default {
  components: { SimilarityOrganizer },
  props: {
    items: { type: Array, required: true },
    filter: { type: Object, default: null },
    review: { type: Object, default: null },
    previousFinding: Boolean,
    nextFinding: Boolean,
  },
  emits: ["reviewed", "navigate"],
  data() {
    return { dialog: false, slides: [], jobs: [], index: 0, controller: null, cycling: false, timer: null,
      still: "", times: {}, loading: false, loadingHits: false, error: "", epoch: 0, playingVideo: false,
      nodes: [], players: [], starts: [], elapsed: 0, duration: 0, videoRunning: false,
      partitioning: false, parts: [], partitionPlan: null,
      reviewPlan: null, reviewController: null, reviewLoading: false, reviewError: "", applying: false, selected: [] };
  },
  computed: {
    organizerItems() {
      return this.items.filter(item => this.reviewPlan?.PartitionEligible?.includes(item.UID));
    },
    selectableItems() {
      return this.items.filter(item => this.reviewPlan?.Eligible.includes(item.UID));
    },
    visual() {
      return this.items.filter(i => i.Kind === "photo" || i.Kind === "video" || i.Kind === "audio");
    },
    videos() {
      const byId = new Map(this.visual.filter(i => i.Kind === "video").map(i => [i.FileUID, i]));
      this.slides.filter(s => s.item.Kind === "video").forEach(s => byId.set(s.item.FileUID,s.item));
      return [...byId.values()];
    },
    entry() {
      return this.slides[this.index];
    },
  },
  beforeUnmount() {
    this.close();
  },
  methods: {
    textStatus(state) {
      switch (state) {
        case "different": return this.$gettext("Different text detected");
        case "no_text": return this.$gettext("No text detected");
        case "consistent": return this.$gettext("Recognized text agrees");
        case "uncertain": return this.$gettext("Text recognition is uncertain");
        case "pending": return this.$gettext("Text recognition pending");
        default: return this.$gettext("Text recognition unavailable");
      }
    },
    actionName(action) {
      switch (action) {
        case "review": return this.$gettext("Review image text");
        case "sequence": return this.$gettext("Create a sequence");
        case "stack": return this.$gettext("Stack");
        default: return this.$gettext("Ignore");
      }
    },
    reviewReason(reason) {
      if (reason?.startsWith("ocr_")) return this.$gettext("Compare the selected photos before choosing an action.");
      switch (reason) {
        case "burst": return this.$gettext("Same camera, dimensions and capture settings within a short interval.");
        case "no_perceptual_match": return this.$gettext("The selection has no confirmed perceptual match.");
        case "same_hash": return this.$gettext("Some selected files have identical bytes.");
        case "different_dimensions": return this.$gettext("The selected dimensions or orientations differ.");
        case "different_profile": return this.$gettext("The selected formats or color profiles differ.");
        case "missing_metadata": return this.$gettext("Capture metadata is incomplete.");
        case "different_camera": return this.$gettext("The cameras or capture settings differ.");
        case "different_time": return this.$gettext("The capture times are too far apart for a burst.");
        case "sequence_unavailable": return this.$gettext("Sequence creation is unavailable for this selection.");
        case "stack_conflict": return this.$gettext("Files belong to different stacks.");
        default: return this.$gettext("Select at least two eligible files to stack or create a sequence.");
      }
    },
    async loadReview(selection) {
      this.reviewController?.abort();
      const controller = new AbortController();
      this.reviewController = controller;
      this.reviewLoading = true;
      this.reviewError = "";
      try {
        const { data } = await api.post("similarity/review", { ...this.review, Selected: selection }, { signal: controller.signal, timeout: 0 });
        if (!controller.signal.aborted) {
          this.reviewPlan = data;
          this.selected = data.Selected;
        }
      } catch (error) {
        if (!controller.signal.aborted) {
          this.reviewError = error.response?.data?.error || error.message;
          this.reviewPlan = null;
        }
      } finally {
        if (!controller.signal.aborted) {
          this.reviewLoading = false;
        }
      }
    },
    toggleItem(uid, checked) {
      this.selected = checked ? [...this.selected, uid] : this.selected.filter(id => id !== uid);
      return this.loadReview(this.selected);
    },
    showItem(item) {
      const index = this.slides.findIndex(slide => slide.item.UID === item.UID);
      if (index !== -1) {
        this.select(index);
      }
    },
    startPartition() {
      this.stopSequence();
      this.parts = [];
      this.partitionPlan = null;
      this.partitioning = true;
      this.reviewError = "";
    },
    cancelPartition() {
      this.partitioning = false;
      this.reviewError = "";
    },
    updateParts(parts) {
      this.parts = parts;
      this.partitionPlan = null;
      this.reviewError = "";
    },
    async previewPartition() {
      this.applying = true;
      this.reviewError = "";
      try {
        const { data } = await api.post("similarity/review", { ...this.review, Parts: this.parts });
        this.partitionPlan = data;
      } catch (error) {
        this.reviewError = error.response?.data?.error || error.message;
      } finally {
        this.applying = false;
      }
    },
    async applyReview(action) {
      const plan = action === "partition" ? this.partitionPlan : this.reviewPlan;
      if (!plan || this.reviewLoading || this.applying) {
        return;
      }
      this.stopSequence();
      this.applying = true;
      this.reviewError = "";
      try {
        const { data } = await api.post("similarity/review", {
          ...this.review, ...(action === "partition" ? { Parts: this.parts } : { Selected: this.selected }),
          Revision: plan.Revision, Action: action,
        });
        this.close();
        this.$emit("reviewed", data);
      } catch (error) {
        this.reviewError = error.response?.data?.error || error.message;
      } finally {
        this.applying = false;
      }
    },
    navigate(direction) {
      this.close();
      this.$emit("navigate", direction);
    },
    navigateSlide(event, direction) {
      if (event.target instanceof HTMLInputElement || event.target instanceof HTMLButtonElement) {
        return;
      }
      event.preventDefault();
      this.step(direction);
    },
    open() {
      this.controller = new AbortController();
      this.dialog = true;
      this.partitioning = false;
      this.reviewPlan = null;
      this.selected = [];
      this.reviewError = "";
      if (this.review) {
        this.loadReview();
      }
      this.error = "";
      this.times = {};
      this.jobs = [];
      const localVideos = new Set(), globalVideos = new Set();
      for (const member of this.items) {
        for (const e of member.Evidence || []) {
          if (e.Algorithm === "vpdq" || e.Algorithm.endsWith("-photo-in-video")) {
            for (const [left,right] of e.Files || [[e.LeftFile,e.RightFile]]) {
              this.jobs.push({left,right,algorithm:e.Algorithm,offset:0});
              localVideos.add(left);localVideos.add(right);
            }
          } else {
            globalVideos.add(e.LeftFile); globalVideos.add(e.RightFile);
          }
        }
      }
      this.slides = this.visual.filter(i => i.Kind !== "video" || !localVideos.has(i.FileUID) || globalVideos.has(i.FileUID))
        .map(item => ({ item, key: item.FileUID || item.UID, global: item.Kind === "video", proofs: [] }));
      this.index = 0;
      this.present();
      if (this.jobs.length) {
        this.loadHits();
      }
    },
    async loadHits() {
      if (this.loadingHits || !this.jobs.length) {
        return;
      }
      const job = this.jobs[0], signal = this.controller.signal;
      this.loadingHits = true;
      try {
        const { data } = await api.post("similarity/comparison/frames", {
          Algorithm: job.algorithm, Left: job.left, Right: job.right, Minimum: this.filter?.Minimum?.[job.algorithm] ?? 0,
          Maximum: this.filter?.Maximum?.[job.algorithm] ?? 100, Offset: job.offset, Count: 100,
        }, { signal });
        if (signal.aborted) {
          return;
        }
        const wasEmpty = !this.slides.length;
        if (data.Partial) {
          this.error = this.$gettext("Frame signatures are unavailable for this revision.");
        }
        for (const hit of data.Hits || []) {
          for (const [item, sample, peer, other] of [[data.Left,hit.Left,data.Right,hit.Right],[data.Right,hit.Right,data.Left,hit.Left]]) {
            if (item.Kind !== "video") {
              if (!this.slides.some(s => s.item.FileUID === item.FileUID)) {
                this.slides.push({ item, key: item.FileUID, proofs: [] });
              }
              continue;
            }
            const key = frameKey(item,sample);
            let slide = this.slides.find(s => s.key === key);
            if (!slide) {
              this.slides.push({ key, item, sample, peer: peer.Kind === "video" ? peer : null, other, proofs: [] });
              slide = this.slides[this.slides.length - 1];
            }
            const id = job.algorithm + "/" + peer.FileUID + "/" + other;
            if (!slide.proofs.some(p => p.key === id)) {
              slide.proofs.push({ key: id, algorithm: job.algorithm, score: hit.Score, transform: hit.Transform });
            }
          }
        }
        job.offset += (data.Hits || []).length;
        if (!data.Hits?.length || job.offset >= data.Total) {
          this.jobs.shift();
        }
        if (wasEmpty && this.slides.length) {
          await this.present();
        }
      } catch (err) {
        if (!signal.aborted) {
          this.error = err.response?.data?.error || err.message;
        }
      } finally {
        if (!signal.aborted) {
          this.loadingHits = false;
        }
      }
    },
    audioUrl(item) {
      return this.$config.apiUri + "/dl/" + item.Hash + "?t=" + encodeURIComponent(this.$config.downloadToken);
    },
    videoUrl(item) {
      return this.$config.videoUri + "/videos/" + item.Hash + "/" + this.$config.previewToken + "/avc";
    },
    async sample(item,n,signal) {
      const { data, headers } = await api.get("similarity/comparison/frame/" + item.FileUID + "/" + item.Hash + "/" + n,
        { responseType: "blob", signal });
      return { data, time: Number(headers["x-frame-time"]) };
    },
    clearStill() {
      if (this.still.startsWith("blob:")) {
        URL.revokeObjectURL(this.still);
      } this.still = "";
    },
    async present() {
      this.pauseVideos();
      const epoch = ++this.epoch;
      this.clearStill();
      this.playingVideo = false;
      this.loading = false;
      this.elapsed = this.duration = 0;
      const slide = this.entry;
      if (!slide) {
        return;
      }
      if (slide.item.Kind === "photo") {
        this.still = this.$config.contentUri + "/t/" + slide.item.Hash + "/" + this.$config.previewToken + "/fit_1280";
        return;
      }
      if (slide.item.Kind === "audio") {
        return;
      }
      const peer = slide.peer || this.videos.find(v => v.FileUID !== slide.item.FileUID);
      this.players = peer ? [slide.item,peer] : [slide.item];
      this.starts = [0,0];
      if (slide.sample == null) {
        await this.$nextTick(); this.nodes.forEach((_,i) => this.position(i)); return;
      }
      this.loading = true;
      try {
        const frame = await this.sample(slide.item,slide.sample,this.controller.signal);
        if (epoch !== this.epoch) {
          return;
        }
        this.still = URL.createObjectURL(frame.data);
        this.times[slide.key] = frame.time;
        this.starts[0] = frame.time;
        if (slide.peer) {
          const sibling = await this.sample(slide.peer,slide.other,this.controller.signal);
          if (epoch === this.epoch) {
            this.starts[1] = sibling.time;
          }
        }
      } catch {
        if (epoch === this.epoch) {
          this.error = this.$gettext("Unable to load the matching frame.");
        }
      } finally {
        if (epoch === this.epoch) {
          this.loading = false;
        }
      }
    },
    select(i, automatic = false) {
      if (!automatic) {
        this.stopSequence();
      }
      this.index = i;
      return this.present();
    },
    step(n) {
      if (this.slides.length) {
        this.select((this.index + n + this.slides.length) % this.slides.length);
      }
    },
    stopSequence() {
      this.cycling = false; clearTimeout(this.timer);
    },
    toggleSequence() {
      if (this.cycling) {
        this.stopSequence(); return;
      }
      if (!this.slides.length) {
        return;
      }
      this.pauseVideos();
      this.cycling = true;
      const next = async () => {
        if (!this.cycling) {
          return;
        }
        if (this.index === this.slides.length-1 && this.jobs.length && !this.loadingHits) {
          await this.loadHits();
          if (!this.cycling) {
            return;
          }
        }
        await this.select((this.index + 1) % this.slides.length, true);
        if (this.cycling) {
          this.timer = setTimeout(next,750);
        }
      };
      this.timer = setTimeout(next,750);
    },
    pauseVideos() {
      this.nodes.forEach(n => n?.pause()); this.videoRunning = false;
    },
    chooseVideo(i,uid) {
      const j = this.players.findIndex(p => p.FileUID === uid);
      this.pauseVideos();
      if (j >= 0) {
        [this.players[i],this.players[j]] = [this.players[j],this.players[i]];
      } else {
        this.players[i] = this.videos.find(v => v.FileUID === uid);
      }
      this.starts = [0,0]; this.seek(0);
    },
    position(i) {
      const n = this.nodes[i];
      if (!n || !n.readyState) {
        return;
      }
      n.currentTime = (this.starts[i] || 0) + this.elapsed;
      const spans = this.nodes.slice(0,this.players.length).map((v,j) => (v?.duration || 0) - (this.starts[j] || 0));
      this.duration = Math.max(0,Math.min(...spans));
    },
    seek(t) {
      this.elapsed = t; this.players.forEach((_,i) => this.position(i));
    },
    tick(i) {
      if (i || !this.videoRunning || !this.nodes[0]) {
        return;
      }
      this.elapsed = Math.max(0,this.nodes[0].currentTime - this.starts[0]);
      const other = this.nodes[1];
      if (this.elapsed >= this.duration && this.duration > 0) {
        this.pauseVideos();
      } else if (other && Math.abs(other.currentTime-this.starts[1]-this.elapsed)>0.2) {
        other.currentTime=this.starts[1]+this.elapsed;
      }
    },
    async playHere() {
      this.stopSequence(); this.playingVideo=true;
      await this.$nextTick();
      await this.toggleVideos();
    },
    async toggleVideos() {
      this.stopSequence();
      if (this.videoRunning) {
        this.pauseVideos(); return;
      }
      if (this.elapsed >= this.duration) {
        this.seek(0);
      }
      try {
        await Promise.all(this.players.map((_,i) => this.nodes[i].play()));
        this.videoRunning=true;
      } catch {
        this.mediaError();
      }
    },
    mediaError() {
      this.pauseVideos(); this.error=this.$gettext("Unable to play this video.");
    },
    close() {
      this.reviewController?.abort();
      this.reviewLoading = false;
      this.dialog=false; this.epoch++; this.controller?.abort(); this.stopSequence(); this.pauseVideos();
      this.loadingHits=false; this.clearStill(); this.nodes=[]; this.slides=[]; this.jobs=[];
    },
  },
};
</script>
<style scoped>
.fullscreen-comparison { min-height: 100%; }
.comparison-content { display: flex; flex-direction: column; min-height: 0; overflow: auto; }
.comparison-stage { flex: 1 0 auto; min-height: 12rem; height: 58vh; height: min(58dvh, 70vh); background: #101012; display: grid; place-items: center; }
.fullscreen-comparison:has(.review-actions) .comparison-stage { height: clamp(12rem, 54dvh, 65rem); }
.review-actions { display: flex; flex-direction: column; align-items: stretch; padding: 12px 24px 18px; border-top: 1px solid rgba(var(--v-border-color), var(--v-border-opacity)); }
.fullscreen-comparison:has(.subgroup-editor) .comparison-stage { height: clamp(9rem, 42dvh, 52rem); }
.review-selection { display: flex; flex-wrap: wrap; gap: 4px 16px; max-height: 6.5rem; overflow: auto; }
.review-choice { display: inline-flex; gap: 6px; align-items: center; min-width: 0; max-width: 100%; }
.review-file { text-align: start; text-decoration: underline; overflow-wrap: anywhere; }
.comparison-stage img, .comparison-stage video { display: block; width: 100%; height: 100%; object-fit: contain; min-height: 0; }
.comparison-players { display: flex; width: 100%; height: 100%; gap: 8px; color: white; }
.comparison-players > div { flex: 1; min-width: 0; display: flex; flex-direction: column; }
.comparison-slider { flex: 1; min-width: 0; }
</style>
