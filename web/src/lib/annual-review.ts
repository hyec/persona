// Persona Annual Review (Year in Review): GET /api/v1/usage/annual-review[?year=YYYY] and
// PUT /api/v1/usage/annual-review/seen. Loaded on demand only inside the seasonal window or when opened from Token
// Usage so off-window days download zero extra chunks and add zero bytes to first-screen or idle budgets.
import { t } from "../i18n";
import { api, credentialOwner } from "./api";
import { startConversation } from "./assistant-start";
import { conversationPage } from "./conversation-page";
import { uuid } from "./format";
import { chosenManager, noteConversation, ownerHeaders, shownManager } from "./manager-choice";
import { noteSent } from "./outbox-ask";
import { navigate } from "./router";
import { getState, refreshAssistant, upsertSession } from "./store";
import type { UsageTokens } from "./tokens";
import type { Session } from "./types";
import type { ProjectKind } from "./usage-projects";

export interface AnnualReviewTokens {
  total_tokens: number;
  input: number;
  output: number;
  cache_read: number;
  cache_write: number;
}

export interface AnnualReviewPeakDay extends AnnualReviewTokens {
  date: string;
}

export interface AnnualReviewMonth extends AnnualReviewTokens {
  month: number;
}

export interface AnnualReviewAgent extends AnnualReviewTokens {
  agent: string;
}

export interface AnnualReviewMachine extends AnnualReviewTokens {
  id: string;
  name: string;
}

export interface AnnualReviewModel extends AnnualReviewTokens {
  model: string;
}

export interface AnnualReviewProject extends AnnualReviewTokens {
  key: string;
  kind: ProjectKind;
  name: string;
}

export interface AnnualReview {
  year: number;
  zone: string;
  stored: boolean;
  in_window: boolean;
  window_year: number;
  window_start: string;
  window_end: string;
  seen: boolean;
  seen_year: number;
  should_auto_show: boolean;
  total: UsageTokens;
  total_tokens: number;
  active_days: number;
  longest_streak_days: number;
  peak_day?: AnnualReviewPeakDay | null;
  months: AnnualReviewMonth[];
  agents: AnnualReviewAgent[];
  machines: AnnualReviewMachine[];
  models: AnnualReviewModel[];
  projects: AnnualReviewProject[];
}

export interface AnnualReviewSeenReply {
  seen_year: number;
}

/** Local date gate with a 1-day timezone buffer around the server's Dec 20 – Jan 10 window so off-window days make no requests. */
export function isNearAnnualReviewWindow(now = new Date()): boolean {
  const month = now.getMonth();
  const day = now.getDate();
  return (month === 11 && day >= 19) || (month === 0 && day <= 11);
}

/** Reads GET /api/v1/usage/annual-review; silently returns null on older hubs (404/501), read errors, or network loss. */
export async function fetchAnnualReview(year?: number, signal?: AbortSignal): Promise<AnnualReview | null> {
  const path = year !== undefined ? `/usage/annual-review?year=${encodeURIComponent(String(year))}` : "/usage/annual-review";
  try {
    const res = await api<Partial<AnnualReview> | null>(path, signal ? { signal } : undefined);
    if (!res || typeof res !== "object" || typeof res.year !== "number" || typeof res.total_tokens !== "number") {
      return null;
    }
    return {
      year: res.year,
      zone: typeof res.zone === "string" ? res.zone : "",
      stored: Boolean(res.stored),
      in_window: Boolean(res.in_window),
      window_year: typeof res.window_year === "number" ? res.window_year : 0,
      window_start: typeof res.window_start === "string" ? res.window_start : "",
      window_end: typeof res.window_end === "string" ? res.window_end : "",
      seen: Boolean(res.seen),
      seen_year: typeof res.seen_year === "number" ? res.seen_year : 0,
      should_auto_show: Boolean(res.should_auto_show),
      total: res.total && typeof res.total === "object" ? res.total : {},
      total_tokens: res.total_tokens,
      active_days: typeof res.active_days === "number" ? res.active_days : 0,
      longest_streak_days: typeof res.longest_streak_days === "number" ? res.longest_streak_days : 0,
      peak_day: res.peak_day && typeof res.peak_day.date === "string" ? res.peak_day : null,
      months: Array.isArray(res.months) ? res.months : [],
      agents: Array.isArray(res.agents) ? res.agents : [],
      machines: Array.isArray(res.machines) ? res.machines : [],
      models: Array.isArray(res.models) ? res.models : [],
      projects: Array.isArray(res.projects) ? res.projects : [],
    };
  } catch {
    return null;
  }
}

/** Records that the user has seen the annual review for `year`; silently returns null on older hubs, read-only sessions, or network loss. */
export async function markAnnualReviewSeen(year: number): Promise<number | null> {
  try {
    const res = await api<Partial<AnnualReviewSeenReply> | null>("/usage/annual-review/seen", {
      method: "PUT",
      body: JSON.stringify({ year }),
    });
    return typeof res?.seen_year === "number" ? res.seen_year : null;
  } catch {
    return null;
  }
}

/** Closing or deferring only marks the review seen during the active window for that review's year while still unseen. */
export function shouldMarkSeenOnClose(review: Pick<AnnualReview, "in_window" | "year" | "window_year" | "seen">): boolean {
  return Boolean(review.in_window && review.year === review.window_year && !review.seen);
}

/** Returns the localized annual letter prompt for `year`. */
export function annualLetterPrompt(year: number): string {
  return t("annual-review.letter_prompt", { year });
}

/** Marks the review seen (best effort), starts a dedicated non-main conversation with the annual letter prompt, and navigates into it. */
export async function startAnnualLetterConversation(prompt: string, review: Pick<AnnualReview, "year">): Promise<Session> {
  const credential = credentialOwner();
  const chosen = chosenManager() ?? undefined;
  const from = shownManager();
  const assistant = getState().assistant;
  const opId = uuid();

  void markAnnualReviewSeen(review.year);

  const started = await startConversation({ prompt, main: false }, ownerHeaders(chosen), opId);
  const session = started.session;
  if (credentialOwner() !== credential) {
    throw new DOMException("aborted", "AbortError");
  }
  noteConversation(session.session_id, chosen);
  if (session.machine_id && session.session_id) {
    upsertSession(chosen && !session.manager ? { ...session, manager: chosen } : session);
  }
  noteSent(session.machine_id, session.session_id, { text: prompt });
  void refreshAssistant().catch(() => {});
  navigate(
    conversationPage(
      session.session_id,
      session.machine_id,
      from,
      undefined,
      Boolean(session.machine_id && session.machine_id !== assistant?.machine_id),
    ),
  );
  return session;
}
