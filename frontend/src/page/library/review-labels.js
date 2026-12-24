export default {
    textStatus(state) {
      switch (state) {
        case "insufficient": return this.$gettext("Insufficient reliable text");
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
};
