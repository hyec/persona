// Lazy route entry for the standalone /annual-review page.
// Keeps the editorial page, styles, and hero WebP illustrations completely off the first screen and idle tier.
import { createElement, type ReactNode } from "react";
import { lazyPage } from "../../lib/lazy-page";
import type { AnnualReviewPageProps } from "./AnnualReviewPage";

const AnnualReviewRoute = lazyPage(
  () => import("./annual-review-loader").then((m) => m.loadAnnualReviewRoute()),
  { page: true },
);

export function annualReviewRouteNode(props: AnnualReviewPageProps): ReactNode {
  return createElement(AnnualReviewRoute, { key: `annual-review:${props.year ?? "current"}`, ...props });
}
