// Lightweight handoff between auto-trigger / Token Usage re-entry and the standalone /annual-review route.
// Carries the originating app-relative return path and an optional prefetched AnnualReview snapshot so the page
// renders immediately without a duplicate GET and returns cleanly when dismissed.
import { stripBase } from "./base";
import { navigate } from "./router";
import type { AnnualReview } from "./annual-review";

export interface AnnualReviewHandoff {
  returnTo: string | null;
  review: AnnualReview | null;
}

let pendingReturnTo: string | null = null;
let pendingReview: AnnualReview | null = null;

function sanitizeReturnPath(path: string | null | undefined): string | null {
  if (!path) return null;
  const trimmed = path.trim();
  if (!trimmed.startsWith("/") || trimmed.startsWith("//")) return null;
  const bare = trimmed.split(/[?#]/, 1)[0];
  if (bare === "/annual-review") return null;
  return trimmed;
}

function currentAppPath(): string | null {
  if (typeof location === "undefined") return null;
  const path = stripBase(location.pathname) + (location.search || "");
  return sanitizeReturnPath(path);
}

/** Records where to return and an optional prefetched review, then navigates to /annual-review. */
export function openAnnualReview(
  review: AnnualReview | null,
  options?: { returnTo?: string | null; explicitYear?: number },
): void {
  const nextReturn = sanitizeReturnPath(options?.returnTo) ?? currentAppPath();
  if (nextReturn) pendingReturnTo = nextReturn;
  pendingReview = review;
  const year = options?.explicitYear;
  navigate(year !== undefined ? { name: "annual-review", year } : { name: "annual-review" });
}

/** Takes any prefetched review matching `expectedYear` (or any year when omitted) and returns the stored return path. */
export function takeAnnualReviewHandoff(expectedYear?: number): AnnualReviewHandoff {
  const review =
    pendingReview && (expectedYear === undefined || pendingReview.year === expectedYear)
      ? pendingReview
      : null;
  pendingReview = null;
  return { returnTo: pendingReturnTo, review };
}

/** Returns to the recorded originating path, or the default Persona main route if visited directly. */
export function returnFromAnnualReview(explicitReturnTo?: string | null): void {
  const target = sanitizeReturnPath(explicitReturnTo) ?? sanitizeReturnPath(pendingReturnTo);
  pendingReturnTo = null;
  pendingReview = null;
  if (target) {
    navigate(target, true);
  } else {
    navigate({ name: "persona" }, true);
  }
}

/** Clears any stored handoff (used when navigating onward into a newly started annual letter conversation). */
export function clearAnnualReviewHandoff(): void {
  pendingReturnTo = null;
  pendingReview = null;
}

/** Test-only reset helper. */
export function resetAnnualReviewHandoffForTest(): void {
  pendingReturnTo = null;
  pendingReview = null;
}
