// @vitest-environment jsdom
import { readFileSync } from "node:fs";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { initI18n } from "../../i18n";
import type { AnnualReview } from "../../lib/annual-review";

const mocks = vi.hoisted(() => ({
  fetchAnnualReview: vi.fn(),
  markAnnualReviewSeen: vi.fn(),
  startAnnualLetterConversation: vi.fn(),
  navigate: vi.fn(),
}));

vi.mock("../../lib/annual-review", async (orig) => {
  const real = await orig<typeof import("../../lib/annual-review")>();
  return {
    ...real,
    fetchAnnualReview: (...args: unknown[]) => mocks.fetchAnnualReview(...args),
    markAnnualReviewSeen: (...args: unknown[]) => mocks.markAnnualReviewSeen(...args),
    startAnnualLetterConversation: (...args: unknown[]) => mocks.startAnnualLetterConversation(...args),
  };
});

vi.mock("../../lib/router", async (orig) => {
  const real = await orig<typeof import("../../lib/router")>();
  return {
    ...real,
    navigate: (...args: unknown[]) => mocks.navigate(...args),
  };
});

import { openAnnualReview, resetAnnualReviewHandoffForTest } from "../../lib/annual-review-handoff";
import { AnnualReviewPage } from "./AnnualReviewPage";

const REVIEW_FIXTURE: AnnualReview = {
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
  total: { in: 120_000_000, out: 80_000_000, cache_read: 950_000_000, cache_write: 130_000_000, req: 9800 },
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
  months: [
    { month: 1, total_tokens: 60_000_000, input: 5_000_000, output: 4_000_000, cache_read: 46_000_000, cache_write: 5_000_000 },
    { month: 10, total_tokens: 280_000_000, input: 25_000_000, output: 18_000_000, cache_read: 217_000_000, cache_write: 20_000_000 },
  ],
  agents: [
    { agent: "claude", total_tokens: 800_000_000, input: 70_000_000, output: 50_000_000, cache_read: 620_000_000, cache_write: 60_000_000 },
    { agent: "codex", total_tokens: 480_000_000, input: 50_000_000, output: 30_000_000, cache_read: 330_000_000, cache_write: 70_000_000 },
  ],
  machines: [
    { id: "m1", name: "Studio Mac", total_tokens: 1_000_000_000, input: 90_000_000, output: 60_000_000, cache_read: 760_000_000, cache_write: 90_000_000 },
  ],
  models: [
    { model: "claude-sonnet-4-6", total_tokens: 720_000_000, input: 60_000_000, output: 45_000_000, cache_read: 565_000_000, cache_write: 50_000_000 },
  ],
  projects: [
    { key: "repo:persona", kind: "repo", name: "persona", total_tokens: 640_000_000, input: 50_000_000, output: 40_000_000, cache_read: 500_000_000, cache_write: 50_000_000 },
  ],
};

let container: HTMLDivElement;
let root: Root;

beforeEach(async () => {
  await initI18n("en");
  mocks.fetchAnnualReview.mockReset();
  mocks.markAnnualReviewSeen.mockReset().mockResolvedValue(2026);
  mocks.startAnnualLetterConversation.mockReset().mockResolvedValue({ session_id: "letter-1", machine_id: "m1" });
  mocks.navigate.mockReset();
  resetAnnualReviewHandoffForTest();
  document.documentElement.classList.remove("dark");
  container = document.createElement("div");
  document.body.appendChild(container);
  root = createRoot(container);
});

afterEach(() => {
  act(() => root.unmount());
  container.remove();
  document.documentElement.classList.remove("dark");
});

describe("AnnualReviewPage", () => {
  it("renders prefetched editorial spread immediately, switches hero WebP on dark mode, and inspects months & breakdown tabs", async () => {
    openAnnualReview(REVIEW_FIXTURE, { returnTo: "/machines" });
    mocks.navigate.mockReset();

    await act(async () => {
      root.render(<AnnualReviewPage />);
      await Promise.resolve();
    });

    // Zero duplicate fetch when handoff carries the review
    expect(mocks.fetchAnnualReview).not.toHaveBeenCalled();
    expect(container.querySelector('[data-testid="annual-review-total-tokens"]')?.textContent).toContain("1.28B");
    expect(container.querySelector('[data-testid="annual-review-kpi-active-days"]')?.textContent).toContain("268");
    expect(container.querySelector('[data-testid="annual-review-kpi-streak"]')?.textContent).toContain("42");
    expect(container.querySelector('[data-testid="annual-review-kpi-peak-day"]')?.textContent).toContain("48.5M");

    // Hero WebP switches between light and dark artwork
    const heroImg = container.querySelector<HTMLImageElement>('[data-testid="annual-review-hero-img"]');
    expect(heroImg?.getAttribute("src")).toContain("annual-review-hero-light");
    await act(async () => {
      document.documentElement.classList.add("dark");
      await Promise.resolve();
    });
    expect(heroImg?.getAttribute("src")).toContain("annual-review-hero-dark");

    // 12 monthly bars rendered with month 10 highlighted as peak
    const monthButtons = container.querySelectorAll<HTMLButtonElement>(".ar-month-btn");
    expect(monthButtons.length).toBe(12);
    expect(container.querySelector('.ar-month-btn[data-month="10"]')?.getAttribute("data-peak")).toBe("true");

    act(() => {
      container.querySelector<HTMLButtonElement>('.ar-month-btn[data-month="1"]')?.click();
    });
    expect(container.querySelector('[data-testid="annual-review-month-readout"]')?.textContent).toContain("60M");

    // Breakdown tabs switch dimensions cleanly via shared ui/Tabs (click + keyboard ArrowRight)
    const machinesTab = container.querySelector<HTMLButtonElement>('[data-testid="annual-review-tab-machines"]');
    act(() => {
      machinesTab?.click();
    });
    expect(container.textContent).toContain("Studio Mac");
    act(() => {
      machinesTab?.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowRight", bubbles: true }));
    });
    expect(container.querySelector('[data-testid="annual-review-tab-models"]')?.getAttribute("aria-selected")).toBe("true");
    act(() => {
      container.querySelector<HTMLButtonElement>('[data-testid="annual-review-tab-projects"]')?.click();
    });
    expect(container.textContent).toContain("persona");
  });

  it("marks seen and restores returnTo on Esc and Close, but skips marking seen when already seen", async () => {
    openAnnualReview(REVIEW_FIXTURE, { returnTo: "/inbox" });
    mocks.navigate.mockReset();

    await act(async () => {
      root.render(<AnnualReviewPage />);
      await Promise.resolve();
    });

    act(() => {
      window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
    });
    expect(mocks.markAnnualReviewSeen).toHaveBeenCalledWith(2026);
    expect(mocks.navigate).toHaveBeenCalledWith("/inbox", true);

    // Re-open with already-seen review: dismissing must not re-PUT seen
    act(() => root.unmount());
    root = createRoot(container);
    mocks.markAnnualReviewSeen.mockReset();
    mocks.navigate.mockReset();
    openAnnualReview({ ...REVIEW_FIXTURE, seen: true, seen_year: 2026, should_auto_show: false }, { returnTo: "/machines" });
    mocks.navigate.mockReset();

    await act(async () => {
      root.render(<AnnualReviewPage />);
      await Promise.resolve();
    });
    act(() => {
      container.querySelector<HTMLButtonElement>('[data-testid="annual-review-later"]')?.click();
    });
    expect(mocks.markAnnualReviewSeen).not.toHaveBeenCalled();
    expect(mocks.navigate).toHaveBeenCalledWith("/machines", true);
  });

  it("expands, edits, resets prompt, and sends one-click annual letter into a dedicated conversation", async () => {
    await initI18n("zh-Hans");
    openAnnualReview(REVIEW_FIXTURE, { returnTo: "/persona" });
    mocks.navigate.mockReset();

    await act(async () => {
      root.render(<AnnualReviewPage />);
      await Promise.resolve();
    });

    act(() => {
      container.querySelector<HTMLButtonElement>('[data-testid="annual-review-prompt-toggle"]')?.click();
    });
    const textarea = container.querySelector<HTMLTextAreaElement>('[data-testid="annual-review-prompt-input"]');
    expect(textarea?.value).toContain("2026年快要结束了，从我机器里面全部harness全部Session里面进行总结，请给我写一封信吧。");
    expect(textarea?.value).toContain("我想读一封真正写给我的、属于2026年的信。");

    // Edit prompt and reset back to default
    act(() => {
      const setter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")?.set;
      setter?.call(textarea, "Custom letter prompt");
      textarea!.dispatchEvent(new Event("input", { bubbles: true }));
    });
    expect(container.querySelector('[data-testid="annual-review-prompt-reset"]')).not.toBeNull();
    act(() => {
      container.querySelector<HTMLButtonElement>('[data-testid="annual-review-prompt-reset"]')?.click();
    });
    expect(textarea?.value).toContain("属于2026年的信。");

    // Primary CTA sends letter
    await act(async () => {
      container.querySelector<HTMLButtonElement>('[data-testid="annual-review-send-letter"]')?.click();
      await Promise.resolve();
    });
    expect(mocks.startAnnualLetterConversation).toHaveBeenCalledWith(
      expect.stringContaining("属于2026年的信。"),
      REVIEW_FIXTURE,
    );
  });

  it("shows an error alert if starting the letter conversation fails and recovers cleanly", async () => {
    mocks.startAnnualLetterConversation.mockRejectedValueOnce(new Error("boom"));
    openAnnualReview(REVIEW_FIXTURE, { returnTo: "/persona" });

    await act(async () => {
      root.render(<AnnualReviewPage />);
      await Promise.resolve();
    });

    await act(async () => {
      container.querySelector<HTMLButtonElement>('[data-testid="annual-review-send-letter"]')?.click();
      await Promise.resolve();
    });
    expect(container.querySelector('[data-testid="annual-review-send-error"]')).not.toBeNull();
  });

  it("fetches directly on /annual-review?year=2025 and shows unavailable state when hub returns null", async () => {
    mocks.fetchAnnualReview.mockResolvedValueOnce(null);

    await act(async () => {
      root.render(<AnnualReviewPage year={2025} />);
      await Promise.resolve();
    });

    expect(mocks.fetchAnnualReview).toHaveBeenCalledWith(2025, expect.any(AbortSignal));
    expect(container.querySelector('[data-testid="annual-review-unavailable"]')).not.toBeNull();

    act(() => {
      container.querySelector<HTMLButtonElement>('[data-testid="annual-review-back"]')?.click();
    });
    expect(mocks.navigate).toHaveBeenCalledWith({ name: "persona" }, true);
  });

  it("keeps AnnualReviewPage, CSS, hero WebPs, and i18n namespace off first-screen and idle startup paths", () => {
    const read = (rel: string) => readFileSync(new URL(rel, import.meta.url), "utf8");
    const startupNs = JSON.parse(read("../../i18n/startup-namespaces.json")) as string[];
    const earlyNs = JSON.parse(read("../../i18n/early-namespaces.json")) as string[];

    expect(startupNs.some((x) => x.includes("annual-review"))).toBe(false);
    expect(earlyNs.some((x) => x.includes("annual-review"))).toBe(false);

    for (const file of ["../../main.tsx", "../../App.tsx", "../../app-after-render.ts"]) {
      const src = read(file);
      expect(src, file).not.toMatch(/AnnualReviewPage|annual-review\.css|annual-review-hero/);
    }
    expect(read("../../app-after-render.ts")).not.toMatch(/^import\s+.*annual-review/m);
  });
});
