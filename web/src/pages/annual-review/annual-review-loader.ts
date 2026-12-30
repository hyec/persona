// Two-hop lazy loader so AnnualReviewPage's CSS, WebP assets, and transitive chunk map stay completely off app-first.
export const loadAnnualReviewRoute = () =>
  import("./AnnualReviewPage").then((m) => m.AnnualReviewPage);
