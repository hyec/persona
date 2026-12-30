// Idle seasonal probe for Persona Annual Review.
// Dynamically imported from app-after-render.ts ONLY inside the Dec 19 - Jan 11 local date buffer so off-window days
// (~341/yr) download zero extra chunks and send zero requests.
import { stripBase } from "./base";
import { openAnnualReview } from "./annual-review-handoff";
import { pendingShellCheck, webReloadPending } from "./new-version";
import { parse, type Route } from "./router";
import { appSocketReady, getState, onAppSocket } from "./store";

const IDLE_FALLBACK_MS = 1_200;

/** Routes where an automatic jump to /annual-review would interrupt a sensitive auth/handoff flow. */
const SENSITIVE_ROUTES = new Set<Route["name"]>([
  "annual-review",
  "lark-oauth",
  "authorize-browser",
  "artifact-sign-in",
  "file-open",
  "report",
  "request",
]);

function currentRoute(): Route | null {
  if (typeof location === "undefined") return null;
  return parse(stripBase(location.pathname), location.search, location.hash);
}

export function canAutoNavigateAnnualReview(): boolean {
  if (typeof document === "undefined" || typeof location === "undefined") return false;
  if (webReloadPending()) return false;
  if (getState().readOnlySession) return false;
  const route = currentRoute();
  if (!route || SENSITIVE_ROUTES.has(route.name)) return false;
  if (document.querySelector('[role="dialog"][aria-modal="true"]')) return false;
  return true;
}

function scheduleIdle(run: () => void, signal: AbortSignal): () => void {
  if (signal.aborted) return () => {};
  const win = globalThis as typeof globalThis & {
    requestIdleCallback?: (cb: () => void, opts?: { timeout: number }) => number;
    cancelIdleCallback?: (id: number) => void;
  };
  let done = false;
  const invoke = () => {
    if (done || signal.aborted) return;
    done = true;
    run();
  };
  if (typeof win.requestIdleCallback === "function") {
    const id = win.requestIdleCallback(invoke, { timeout: IDLE_FALLBACK_MS });
    return () => {
      done = true;
      win.cancelIdleCallback?.(id);
    };
  }
  const timer = setTimeout(invoke, 250);
  return () => {
    done = true;
    clearTimeout(timer);
  };
}

let probedThisSession = false;

/** Runs one seasonal auto-show check against GET /api/v1/usage/annual-review. */
export async function checkAnnualReviewAutoShow(signal: AbortSignal, now = new Date()): Promise<boolean> {
  if (signal.aborted || !canAutoNavigateAnnualReview()) return false;
  const { fetchAnnualReview, isNearAnnualReviewWindow } = await import("./annual-review");
  if (signal.aborted || !isNearAnnualReviewWindow(now)) return false;
  const review = await fetchAnnualReview(undefined, signal);
  if (signal.aborted || !review || !review.should_auto_show) return false;
  await pendingShellCheck();
  if (signal.aborted || !canAutoNavigateAnnualReview()) return false;
  const returnTo = stripBase(location.pathname) + (location.search || "");
  openAnnualReview(review, { returnTo });
  return true;
}

/** Attaches once after first paint inside the seasonal date buffer; runs when the authenticated socket is ready. */
export function startAnnualReviewProbe(): () => void {
  if (probedThisSession) return () => {};
  let pending: AbortController | undefined;
  let cancelIdle: (() => void) | undefined;

  const trigger = (connected: boolean) => {
    cancelIdle?.();
    cancelIdle = undefined;
    pending?.abort();
    pending = undefined;
    if (!connected || probedThisSession || getState().readOnlySession || webReloadPending()) return;
    const controller = new AbortController();
    pending = controller;
    cancelIdle = scheduleIdle(() => {
      if (probedThisSession || controller.signal.aborted) return;
      probedThisSession = true;
      void checkAnnualReviewAutoShow(controller.signal).catch(() => {});
    }, controller.signal);
  };

  const offSocket = onAppSocket(trigger);
  trigger(appSocketReady());
  return () => {
    offSocket();
    cancelIdle?.();
    pending?.abort();
  };
}

/** Test-only reset helper. */
export function resetAnnualReviewProbeForTest(): void {
  probedThisSession = false;
}
