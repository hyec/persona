// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { initI18n } from "../../i18n";
import type { AnnualReview } from "../../lib/annual-review";

const mocks = vi.hoisted(() => ({
  fetchAnnualReview: vi.fn(),
  openAnnualReview: vi.fn(),
}));

vi.mock("../../lib/annual-review", async (orig) => {
  const real = await orig<typeof import("../../lib/annual-review")>();
  return {
    ...real,
    fetchAnnualReview: (...args: unknown[]) => mocks.fetchAnnualReview(...args),
  };
});

vi.mock("../../lib/annual-review-handoff", () => ({
  openAnnualReview: (...args: unknown[]) => mocks.openAnnualReview(...args),
}));

import { AnnualReviewBanner } from "./AnnualReviewBanner";

const REVIEW_SEEN: AnnualReview = {
  year: 2026,
  zone: "UTC",
  stored: true,
  in_window: true,
  window_year: 2026,
  window_start: "2026-12-20",
  window_end: "2027-01-10",
  seen: true,
  seen_year: 2026,
  should_auto_show: false,
  total: { in: 100_000, out: 50_000 },
  total_tokens: 150_000,
  active_days: 180,
  longest_streak_days: 24,
  peak_day: null,
  months: [],
  agents: [],
  machines: [],
  models: [],
  projects: [],
};

let container: HTMLDivElement;
let root: Root;

beforeEach(async () => {
  await initI18n("en");
  mocks.fetchAnnualReview.mockReset();
  mocks.openAnnualReview.mockReset();
  container = document.createElement("div");
  document.body.appendChild(container);
  root = createRoot(container);
});

afterEach(() => {
  act(() => root.unmount());
  container.remove();
});

async function mountBanner() {
  await act(async () => {
    root.render(<AnnualReviewBanner />);
    await Promise.resolve();
  });
}

describe("AnnualReviewBanner", () => {
  it("renders re-entry card inside the seasonal window even after seen === true and opens /annual-review on click", async () => {
    mocks.fetchAnnualReview.mockResolvedValueOnce(REVIEW_SEEN);
    await mountBanner();

    const banner = container.querySelector('[data-testid="annual-review-banner"]');
    expect(banner).not.toBeNull();
    expect(banner?.textContent).toContain("2026");

    const btn = container.querySelector<HTMLButtonElement>('[data-testid="annual-review-reopen"]');
    expect(btn).not.toBeNull();
    act(() => {
      btn!.click();
    });
    expect(mocks.openAnnualReview).toHaveBeenCalledWith(REVIEW_SEEN);
  });

  it("stays hidden outside the window, when total_tokens is 0, or on older hubs (null)", async () => {
    mocks.fetchAnnualReview.mockResolvedValueOnce({ ...REVIEW_SEEN, in_window: false });
    await mountBanner();
    expect(container.querySelector('[data-testid="annual-review-banner"]')).toBeNull();

    act(() => root.unmount());
    root = createRoot(container);
    mocks.fetchAnnualReview.mockResolvedValueOnce({ ...REVIEW_SEEN, total_tokens: 0 });
    await mountBanner();
    expect(container.querySelector('[data-testid="annual-review-banner"]')).toBeNull();

    act(() => root.unmount());
    root = createRoot(container);
    mocks.fetchAnnualReview.mockResolvedValueOnce(null);
    await mountBanner();
    expect(container.querySelector('[data-testid="annual-review-banner"]')).toBeNull();
  });
});
