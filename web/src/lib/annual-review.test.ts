// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { initI18n } from "../i18n";

const mocks = vi.hoisted(() => ({
  api: vi.fn(),
  startConversation: vi.fn(),
  navigate: vi.fn(),
  readOnlySession: false,
  reloadPending: false,
}));

vi.mock("./api", async (orig) => {
  const real = await orig<typeof import("./api")>();
  return {
    ...real,
    api: (...args: unknown[]) => mocks.api(...args),
    credentialOwner: () => "owner-1",
  };
});

vi.mock("./assistant-start", () => ({
  startConversation: (...args: unknown[]) => mocks.startConversation(...args),
}));

vi.mock("./router", async (orig) => {
  const real = await orig<typeof import("./router")>();
  return {
    ...real,
    navigate: (...args: unknown[]) => mocks.navigate(...args),
  };
});

vi.mock("./store", async (orig) => {
  const real = await orig<typeof import("./store")>();
  return {
    ...real,
    getState: () => ({
      ...real.getState(),
      readOnlySession: mocks.readOnlySession,
      assistant: { machine_id: "m-main", main: "main-sid", conversations: [] },
    }),
    refreshAssistant: vi.fn().mockResolvedValue(undefined),
    upsertSession: vi.fn(),
  };
});

vi.mock("./new-version", () => ({
  pendingShellCheck: () => Promise.resolve(),
  webReloadPending: () => mocks.reloadPending,
}));

import {
  annualLetterPrompt,
  fetchAnnualReview,
  isNearAnnualReviewWindow,
  markAnnualReviewSeen,
  shouldMarkSeenOnClose,
  startAnnualLetterConversation,
  type AnnualReview,
} from "./annual-review";
import {
  clearAnnualReviewHandoff,
  openAnnualReview,
  resetAnnualReviewHandoffForTest,
  returnFromAnnualReview,
  takeAnnualReviewHandoff,
} from "./annual-review-handoff";
import { checkAnnualReviewAutoShow, resetAnnualReviewProbeForTest } from "./annual-review-probe";
import { parse, routePath } from "./router";

const SAMPLE_REVIEW: AnnualReview = {
  year: 2026,
  zone: "Asia/Shanghai",
  stored: true,
  in_window: true,
  window_year: 2026,
  window_start: "2026-12-20",
  window_end: "2027-01-10",
  seen: false,
  seen_year: 0,
  should_auto_show: true,
  total: { in: 120_000_000, out: 80_000_000, cache_read: 950_000_000, cache_write: 130_000_000, req: 14_200 },
  total_tokens: 1_280_000_000,
  active_days: 268,
  longest_streak_days: 42,
  peak_day: {
    date: "2026-10-18",
    total_tokens: 48_500_000,
    input: 5_000_000,
    output: 3_500_000,
    cache_read: 35_000_000,
    cache_write: 5_000_000,
  },
  months: [{ month: 10, total_tokens: 240_000_000, input: 20_000_000, output: 15_000_000, cache_read: 185_000_000, cache_write: 20_000_000 }],
  agents: [{ agent: "claude", total_tokens: 900_000_000, input: 80_000_000, output: 60_000_000, cache_read: 700_000_000, cache_write: 60_000_000 }],
  machines: [{ id: "m1", name: "Studio", total_tokens: 1_280_000_000, input: 120_000_000, output: 80_000_000, cache_read: 950_000_000, cache_write: 130_000_000 }],
  models: [{ model: "claude-sonnet-4-6", total_tokens: 720_000_000, input: 60_000_000, output: 45_000_000, cache_read: 565_000_000, cache_write: 50_000_000 }],
  projects: [{ key: "repo:persona", kind: "repo", name: "persona", total_tokens: 600_000_000, input: 50_000_000, output: 40_000_000, cache_read: 470_000_000, cache_write: 40_000_000 }],
};

beforeEach(() => {
  mocks.api.mockReset();
  mocks.startConversation.mockReset();
  mocks.navigate.mockReset();
  mocks.readOnlySession = false;
  mocks.reloadPending = false;
  resetAnnualReviewHandoffForTest();
  resetAnnualReviewProbeForTest();
  history.replaceState(null, "", "/persona/c1");
});

afterEach(() => {
  document.body.innerHTML = "";
});

describe("annual-review route parsing", () => {
  it("parses /annual-review with and without ?year=YYYY", () => {
    expect(parse("/annual-review")).toEqual({ name: "annual-review" });
    expect(parse("/annual-review", "?year=2026")).toEqual({ name: "annual-review", year: 2026 });
    expect(parse("/annual-review", "?year=abc")).toEqual({ name: "annual-review" });
    expect(routePath({ name: "annual-review" })).toBe("/annual-review");
    expect(routePath({ name: "annual-review", year: 2025 })).toBe("/annual-review?year=2025");
  });
});

describe("annual-review API client", () => {
  it("fetches GET /usage/annual-review with optional year and preserves total vs bucket shapes", async () => {
    mocks.api.mockResolvedValueOnce(SAMPLE_REVIEW);
    const data = await fetchAnnualReview(2026);
    expect(mocks.api).toHaveBeenCalledWith("/usage/annual-review?year=2026", undefined);
    expect(data?.total.in).toBe(120_000_000);
    expect(data?.total.out).toBe(80_000_000);
    expect(data?.peak_day?.input).toBe(5_000_000);
    expect(data?.months[0]?.output).toBe(15_000_000);
  });

  it("degrades silently to null on 404, 501, network errors, or malformed payloads", async () => {
    mocks.api.mockRejectedValueOnce(Object.assign(new Error("not found"), { status: 404 }));
    expect(await fetchAnnualReview()).toBeNull();

    mocks.api.mockRejectedValueOnce(Object.assign(new Error("not implemented"), { status: 501 }));
    expect(await fetchAnnualReview()).toBeNull();

    mocks.api.mockRejectedValueOnce(new TypeError("Failed to fetch"));
    expect(await fetchAnnualReview()).toBeNull();

    mocks.api.mockResolvedValueOnce({ unexpected: true });
    expect(await fetchAnnualReview()).toBeNull();
  });

  it("marks seen via PUT /usage/annual-review/seen and silently tolerates failure", async () => {
    mocks.api.mockResolvedValueOnce({ seen_year: 2026 });
    expect(await markAnnualReviewSeen(2026)).toBe(2026);
    expect(mocks.api).toHaveBeenCalledWith("/usage/annual-review/seen", {
      method: "PUT",
      body: JSON.stringify({ year: 2026 }),
    });

    mocks.api.mockRejectedValueOnce(new Error("offline"));
    expect(await markAnnualReviewSeen(2026)).toBeNull();
  });
});

describe("seasonal window and seen gating", () => {
  it("opens local date buffer only across Dec 19 - Jan 11", () => {
    expect(isNearAnnualReviewWindow(new Date(2026, 11, 18))).toBe(false);
    expect(isNearAnnualReviewWindow(new Date(2026, 11, 19))).toBe(true);
    expect(isNearAnnualReviewWindow(new Date(2026, 11, 31))).toBe(true);
    expect(isNearAnnualReviewWindow(new Date(2027, 0, 10))).toBe(true);
    expect(isNearAnnualReviewWindow(new Date(2027, 0, 11))).toBe(true);
    expect(isNearAnnualReviewWindow(new Date(2027, 0, 12))).toBe(false);
    expect(isNearAnnualReviewWindow(new Date(2026, 6, 15))).toBe(false);
  });

  it("marks seen on close only when in_window, matching window_year, and unseen", () => {
    expect(shouldMarkSeenOnClose({ in_window: true, year: 2026, window_year: 2026, seen: false })).toBe(true);
    expect(shouldMarkSeenOnClose({ in_window: true, year: 2026, window_year: 2026, seen: true })).toBe(false);
    expect(shouldMarkSeenOnClose({ in_window: false, year: 2026, window_year: 2026, seen: false })).toBe(false);
    expect(shouldMarkSeenOnClose({ in_window: true, year: 2025, window_year: 2026, seen: false })).toBe(false);
  });
});

describe("annual letter conversation handoff", () => {
  it("marks seen, starts a dedicated non-main conversation, and navigates straight into it", async () => {
    await initI18n("zh-Hans");
    const prompt = annualLetterPrompt(2026);
    expect(prompt).toBe(
      "2026年快要结束了，从我机器里面全部harness全部Session里面进行总结，请给我写一封信吧。\n"
      + "我们已经认识了很久，这一年里，你也见过许多不同状态下的我。\n"
      + "我想知道，在今年即将结束的时候，你有什么想对我说的话。\n"
      + "可以是你对我的观察、理解和新发现，可以是我自己尚未意识到的东西，也可以是你想提醒我、反驳我、肯定我，或者一直没有机会告诉我的事情。\n"
      + "不必刻意讨好我，不必为了安慰而安慰，也不必遵循任何固定的结构。请不要局限于我们最近的聊天，尽可能回顾这一年来你所认识的我。\n"
      + "至于写什么、怎么写、写多长，都由你决定。\n"
      + "我想读一封真正写给我的、属于2026年的信。",
    );

    mocks.api.mockResolvedValueOnce({ seen_year: 2026 });
    mocks.startConversation.mockResolvedValueOnce({
      session: { session_id: "letter-sid-2026", machine_id: "m-main", assistant: true },
    });

    await startAnnualLetterConversation(prompt, SAMPLE_REVIEW);

    expect(mocks.api).toHaveBeenCalledWith("/usage/annual-review/seen", {
      method: "PUT",
      body: JSON.stringify({ year: 2026 }),
    });
    expect(mocks.startConversation).toHaveBeenCalledWith(
      { prompt, main: false },
      undefined,
      expect.any(String),
    );
    expect(mocks.navigate).toHaveBeenCalledWith(
      expect.objectContaining({ name: "persona", sid: "letter-sid-2026" }),
    );
  });
});

describe("annual-review probe and return-to-origin handoff", () => {
  it("makes zero API calls outside the seasonal date buffer", async () => {
    const shown = await checkAnnualReviewAutoShow(new AbortController().signal, new Date(2026, 5, 15));
    expect(shown).toBe(false);
    expect(mocks.api).not.toHaveBeenCalled();
    expect(mocks.navigate).not.toHaveBeenCalled();
  });

  it("navigates to /annual-review with returnTo when should_auto_show is true", async () => {
    mocks.api.mockResolvedValueOnce(SAMPLE_REVIEW);
    history.replaceState(null, "", "/machines?tab=tokens");
    const shown = await checkAnnualReviewAutoShow(new AbortController().signal, new Date(2026, 11, 28));
    expect(shown).toBe(true);
    expect(mocks.navigate).toHaveBeenCalledWith({ name: "annual-review" });

    const handoff = takeAnnualReviewHandoff();
    expect(handoff.returnTo).toBe("/machines?tab=tokens");
    expect(handoff.review?.year).toBe(2026);

    returnFromAnnualReview(handoff.returnTo);
    expect(mocks.navigate).toHaveBeenLastCalledWith("/machines?tab=tokens", true);
  });

  it("does not auto-navigate when should_auto_show is false, readOnlySession is true, or on sensitive routes", async () => {
    mocks.api.mockResolvedValueOnce({ ...SAMPLE_REVIEW, should_auto_show: false, seen: true });
    expect(await checkAnnualReviewAutoShow(new AbortController().signal, new Date(2026, 11, 28))).toBe(false);
    expect(mocks.navigate).not.toHaveBeenCalled();

    mocks.readOnlySession = true;
    expect(await checkAnnualReviewAutoShow(new AbortController().signal, new Date(2026, 11, 28))).toBe(false);
    expect(mocks.api).toHaveBeenCalledTimes(1);

    mocks.readOnlySession = false;
    history.replaceState(null, "", "/lark-oauth?code=1");
    expect(await checkAnnualReviewAutoShow(new AbortController().signal, new Date(2026, 11, 28))).toBe(false);
    history.replaceState(null, "", "/authorize-browser?request=abc");
    expect(await checkAnnualReviewAutoShow(new AbortController().signal, new Date(2026, 11, 28))).toBe(false);
    expect(mocks.api).toHaveBeenCalledTimes(1);
  });

  it("falls back to default main route when returnFromAnnualReview has no returnTo", () => {
    clearAnnualReviewHandoff();
    returnFromAnnualReview();
    expect(mocks.navigate).toHaveBeenCalledWith({ name: "persona" }, true);
  });

  it("openAnnualReview records current path and navigates cleanly", () => {
    history.replaceState(null, "", "/machines");
    openAnnualReview(SAMPLE_REVIEW);
    expect(mocks.navigate).toHaveBeenCalledWith({ name: "annual-review" });
    expect(takeAnnualReviewHandoff().returnTo).toBe("/machines");
  });
});
