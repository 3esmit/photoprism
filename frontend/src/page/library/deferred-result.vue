<template>
  <article class="v-card v-card--variant-outlined similarity-result-card my-3" @focusin="reveal" @pointerenter="reveal">
    <slot :interactive="ready" />
  </article>
</template>

<script>
export default {
  name: "DeferredResult",
  props: { eager: Boolean },
  data() {
    return { ready: this.eager || typeof IntersectionObserver !== "function", observer: null };
  },
  mounted() {
    if (this.ready) {
      return;
    }
    this.observer = new IntersectionObserver(entries => {
      if (entries.some(entry => entry.isIntersecting)) {
        this.reveal();
      }
    }, { rootMargin: "480px 0px" });
    this.observer.observe(this.$el);
  },
  beforeUnmount() {
    this.observer?.disconnect();
  },
  methods: {
    // reveal mounts interactive controls once, including when navigating directly to an offscreen finding.
    reveal() {
      if (this.ready) {
        return;
      }
      this.observer?.disconnect();
      this.observer = null;
      this.ready = true;
      return this.$nextTick();
    },
  },
};
</script>
