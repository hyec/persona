// Editorial Persona Annual Review (Year in Review) standalone route page (/annual-review).
// Strictly lazy-loaded on demand via AnnualReviewEntry.tsx + annual-review-loader.ts so neither its markup, CSS,
// nor WebP hero illustrations touch first-screen or idle budgets.
import { useCallback, useEffect, useId, useMemo, useRef, useState } from "react";
import heroDark from "./annual-review-hero-dark.webp?no-inline";
import heroLight from "./annual-review-hero-light.webp?no-inline";
import { formatDate, formatNumber, t } from "../../i18n";
import { agentName } from "../../lib/agent-kind";
import {
  annualLetterPrompt,
  fetchAnnualReview,
  markAnnualReviewSeen,
  shouldMarkSeenOnClose,
  startAnnualLetterConversation,
  type AnnualReview,
  type AnnualReviewMonth,
} from "../../lib/annual-review";
import {
  clearAnnualReviewHandoff,
  returnFromAnnualReview,
  takeAnnualReviewHandoff,
} from "../../lib/annual-review-handoff";
import { useShownManager } from "../../lib/manager-choice";
import { modelDisplayName } from "../../lib/model-display";
import { setCurrentNavTitle } from "../../lib/nav-stack";
import { formatTokens, USAGE_COLOR } from "../../lib/tokens";
import { projectName, sharePercent } from "../../lib/usage-projects";
import { AgentMark } from "../../ui/AgentMark";
import { IconButton, Spinner } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { TabPanel, Tabs, type TabItem } from "../../ui/Tabs";
import { useDark } from "../../ui/use-dark";
import "./annual-review.css";

type BreakdownTab = "agents" | "machines" | "models" | "projects";

export interface AnnualReviewPageProps {
  year?: number;
  onToggleSidebar?: () => void;
}

const MAX_BREAKDOWN_ITEMS = 6;

function parseYmdUtc(ymd: string): Date | null {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(ymd.trim());
  if (!m) return null;
  const dt = new Date(Date.UTC(Number(m[1]), Number(m[2]) - 1, Number(m[3]), 12, 0, 0));
  return Number.isNaN(dt.getTime()) ? null : dt;
}

function formatCalendarDay(ymd: string): string {
  const dt = parseYmdUtc(ymd);
  if (!dt) return ymd;
  return formatDate(dt, { month: "short", day: "numeric", timeZone: "UTC" });
}

function formatMonthLabel(year: number, month: number): string {
  const dt = new Date(Date.UTC(year, month - 1, 15, 12, 0, 0));
  return formatDate(dt, { month: "short", timeZone: "UTC" });
}

function normalizeMonths(months: AnnualReviewMonth[]): AnnualReviewMonth[] {
  const byMonth = new Map<number, AnnualReviewMonth>();
  for (const item of months) {
    if (item.month >= 1 && item.month <= 12) byMonth.set(item.month, item);
  }
  return Array.from({ length: 12 }, (_, idx) => {
    const month = idx + 1;
    return byMonth.get(month) ?? { month, total_tokens: 0, input: 0, output: 0, cache_read: 0, cache_write: 0 };
  });
}

function pickInitialTab(review: AnnualReview): BreakdownTab {
  if (review.agents.length) return "agents";
  if (review.machines.length) return "machines";
  if (review.models.length) return "models";
  if (review.projects.length) return "projects";
  return "agents";
}

interface BreakdownRow {
  key: string;
  label: string;
  tokens: number;
  agent?: string;
}

export function AnnualReviewContent({
  review,
  headingId,
  onClose,
  onToggleSidebar,
  onMarkedSeen,
  onLetterSent,
}: {
  review: AnnualReview;
  headingId: string;
  onClose: () => void;
  onToggleSidebar?: () => void;
  onMarkedSeen?: (year: number) => void;
  onLetterSent?: () => void;
}) {
  const dark = useDark();
  const promptFieldId = useId();
  const tabsIdBase = useId();
  const defaultPrompt = useMemo(() => annualLetterPrompt(review.year), [review.year]);
  const [prompt, setPrompt] = useState(defaultPrompt);
  const [promptExpanded, setPromptExpanded] = useState(false);
  const [sending, setSending] = useState(false);
  const [sendFailed, setSendFailed] = useState(false);
  const [tab, setTab] = useState<BreakdownTab>(() => pickInitialTab(review));
  const seenNotedRef = useRef(review.seen);

  useEffect(() => {
    setPrompt(defaultPrompt);
    setPromptExpanded(false);
    setSendFailed(false);
    setTab(pickInitialTab(review));
    seenNotedRef.current = review.seen;
  }, [review.year, review.seen, defaultPrompt]);

  const months = useMemo(() => normalizeMonths(review.months), [review.months]);
  const maxMonthTokens = useMemo(() => months.reduce((max, m) => Math.max(max, m.total_tokens), 0), [months]);
  const peakMonth = useMemo(
    () => (maxMonthTokens > 0 ? months.find((m) => m.total_tokens === maxMonthTokens) ?? null : null),
    [months, maxMonthTokens],
  );
  const [activeMonth, setActiveMonth] = useState<number | null>(null);
  const inspectedMonth = useMemo(() => {
    const num = activeMonth ?? peakMonth?.month ?? null;
    return num !== null ? months[num - 1] ?? null : null;
  }, [activeMonth, peakMonth, months]);

  const markSeenOnce = useCallback(() => {
    if (seenNotedRef.current || !shouldMarkSeenOnClose(review)) return;
    seenNotedRef.current = true;
    void markAnnualReviewSeen(review.year);
    onMarkedSeen?.(review.year);
  }, [review, onMarkedSeen]);

  const handleDismiss = useCallback(() => {
    markSeenOnce();
    onClose();
  }, [markSeenOnce, onClose]);

  const handleSendLetter = useCallback(async () => {
    if (sending) return;
    const text = prompt.trim() || defaultPrompt;
    setSending(true);
    setSendFailed(false);
    try {
      seenNotedRef.current = true;
      onMarkedSeen?.(review.year);
      clearAnnualReviewHandoff();
      await startAnnualLetterConversation(text, review);
      onLetterSent?.();
    } catch {
      setSendFailed(true);
    } finally {
      setSending(false);
    }
  }, [sending, prompt, defaultPrompt, review, onMarkedSeen, onLetterSent]);

  const composition = useMemo(() => {
    const input = Math.max(0, review.total.in ?? 0);
    const output = Math.max(0, review.total.out ?? 0);
    const cacheRead = Math.max(0, review.total.cache_read ?? 0);
    const cacheWrite = Math.max(0, review.total.cache_write ?? 0);
    const sum = input + output + cacheRead + cacheWrite;
    const segments = [
      { key: "in", label: t("annual-review.token_input"), value: input, color: USAGE_COLOR.in },
      { key: "out", label: t("annual-review.token_output"), value: output, color: USAGE_COLOR.out },
      { key: "cache_read", label: t("annual-review.token_cache_read"), value: cacheRead, color: USAGE_COLOR.cache_read },
      { key: "cache_write", label: t("annual-review.token_cache_write"), value: cacheWrite, color: USAGE_COLOR.cache_write },
    ].filter((s) => s.value > 0);
    return { sum, segments };
  }, [review.total]);

  const rows: BreakdownRow[] = useMemo(() => {
    switch (tab) {
      case "agents":
        return review.agents.slice(0, MAX_BREAKDOWN_ITEMS).map((a) => ({
          key: `agent:${a.agent}`,
          label: agentName(a.agent),
          tokens: a.total_tokens,
          agent: a.agent,
        }));
      case "machines":
        return review.machines.slice(0, MAX_BREAKDOWN_ITEMS).map((m) => ({
          key: `machine:${m.id}`,
          label: m.name?.trim() || t("annual-review.unnamed_machine"),
          tokens: m.total_tokens,
        }));
      case "models":
        return review.models.slice(0, MAX_BREAKDOWN_ITEMS).map((m) => ({
          key: `model:${m.model}`,
          label: modelDisplayName(m.model) || m.model || t("annual-review.unnamed_model"),
          tokens: m.total_tokens,
        }));
      case "projects":
        return review.projects.slice(0, MAX_BREAKDOWN_ITEMS).map((p) => ({
          key: `project:${p.key}`,
          label: projectName({ kind: p.kind, name: p.name }),
          tokens: p.total_tokens,
        }));
    }
  }, [tab, review.agents, review.machines, review.models, review.projects]);

  const breakdownTabs: readonly TabItem<BreakdownTab>[] = useMemo(
    () => [
      { id: "agents", label: t("annual-review.tab_agents"), testId: "annual-review-tab-agents" },
      { id: "machines", label: t("annual-review.tab_machines"), testId: "annual-review-tab-machines" },
      { id: "models", label: t("annual-review.tab_models"), testId: "annual-review-tab-models" },
      { id: "projects", label: t("annual-review.tab_projects"), testId: "annual-review-tab-projects" },
    ],
    [],
  );

  const maxRowTokens = rows[0]?.tokens ?? 0;
  const totalForShare = Math.max(review.total_tokens, 1);
  const rangeStart = `${review.year}-01-01`;
  const rangeEnd = `${review.year}-12-31`;
  const excerptText = prompt.split("\n").slice(0, 2).join("\n");
  const promptModified = prompt !== defaultPrompt;

  return (
    <article className="ar-root" aria-labelledby={headingId} data-annual-review-page data-year={review.year}>
      <header className="ar-topbar">
        <div className="ar-topbar-left">
          {onToggleSidebar && (
            <IconButton icon="sidebar" label={t("app.sidebar")} onClick={onToggleSidebar} className="lg:hidden" />
          )}
          <span className="ar-kicker">
            <span className="ar-kicker-dot" aria-hidden="true" />
            {t("annual-review.kicker", { year: review.year })}
          </span>
        </div>
        <button
          type="button"
          className="ar-close-btn"
          aria-label={t("annual-review.close")}
          onClick={handleDismiss}
          data-testid="annual-review-close"
        >
          <Icon name="x" size={16} />
        </button>
      </header>

      {/* ── Editorial 16:9 Hero ───────────────────────────────────────── */}
      <section className="ar-hero">
        <div className="ar-hero-copy">
          <div>
            <h1 id={headingId} className="ar-hero-title">
              {t("annual-review.title", { year: review.year })}
            </h1>
            <p className="ar-hero-sub">{t("annual-review.subtitle")}</p>
          </div>

          <div className="ar-hero-total-wrap">
            <span className="ar-hero-total-label">{t("annual-review.total_tokens_label")}</span>
            <span className="ar-hero-total" data-testid="annual-review-total-tokens">
              {formatTokens(review.total_tokens)}
            </span>
            <span className="ar-hero-exact">
              {t("annual-review.exact_tokens", { count: formatNumber(review.total_tokens) })}
            </span>
            <span className="ar-hero-range">
              {t("annual-review.range_note", { start: rangeStart, end: rangeEnd })}
            </span>
          </div>

          {composition.sum > 0 && (
            <div className="ar-comp">
              <div className="ar-comp-bar" aria-hidden="true">
                {composition.segments.map((seg) => (
                  <span
                    key={seg.key}
                    className="ar-comp-seg"
                    style={{
                      width: `${(seg.value / composition.sum) * 100}%`,
                      background: seg.color,
                    }}
                  />
                ))}
              </div>
              <div className="ar-comp-legend">
                {composition.segments.map((seg) => (
                  <span key={seg.key} className="ar-comp-item">
                    <span className="ar-comp-dot" style={{ background: seg.color }} aria-hidden="true" />
                    <span>{seg.label}</span>
                    <span className="ar-comp-val">{formatTokens(seg.value)}</span>
                  </span>
                ))}
              </div>
            </div>
          )}
        </div>

        <div className="ar-hero-art">
          <img
            src={dark ? heroDark : heroLight}
            alt={t("annual-review.hero_alt", { year: review.year })}
            className="ar-hero-img"
            width={1280}
            height={720}
            decoding="async"
            data-testid="annual-review-hero-img"
          />
        </div>
      </section>

      {/* ── Core Rhythm KPIs (3 columns) ──────────────────────────────── */}
      <section className="ar-kpis" aria-label={t("annual-review.months_heading")}>
        <div className="ar-kpi" data-testid="annual-review-kpi-active-days">
          <span className="ar-kpi-label">
            <Icon name="calendar" size={14} />
            {t("annual-review.kpi_active_days")}
          </span>
          <span className="ar-kpi-value">
            {t("annual-review.kpi_active_days_value", { count: formatNumber(review.active_days) })}
          </span>
        </div>

        <div className="ar-kpi" data-testid="annual-review-kpi-streak">
          <span className="ar-kpi-label">
            <Icon name="trending-up" size={14} />
            {t("annual-review.kpi_longest_streak")}
          </span>
          <span className="ar-kpi-value">
            {t("annual-review.kpi_longest_streak_value", { count: formatNumber(review.longest_streak_days) })}
          </span>
        </div>

        <div className="ar-kpi" data-testid="annual-review-kpi-peak-day">
          <span className="ar-kpi-label">
            <Icon name="sparkles" size={14} />
            {t("annual-review.kpi_peak_day")}
          </span>
          {review.peak_day ? (
            <>
              <span className="ar-kpi-value">{formatCalendarDay(review.peak_day.date)}</span>
              <span className="ar-kpi-sub">{formatTokens(review.peak_day.total_tokens)}</span>
            </>
          ) : (
            <span className="ar-kpi-value">{t("annual-review.kpi_peak_day_empty")}</span>
          )}
        </div>
      </section>

      {/* ── 12-Month Rhythm Chart ─────────────────────────────────────── */}
      <section className="ar-section">
        <div className="ar-section-head">
          <h2 className="ar-section-title">{t("annual-review.months_heading")}</h2>
          <span className="ar-readout" data-testid="annual-review-month-readout" aria-live="polite">
            {inspectedMonth ? (
              <span className={peakMonth && inspectedMonth.month === peakMonth.month ? "ar-readout-peak" : undefined}>
                {t("annual-review.months_detail", {
                  month: formatMonthLabel(review.year, inspectedMonth.month),
                  tokens: formatTokens(inspectedMonth.total_tokens),
                  share: sharePercent(inspectedMonth.total_tokens / totalForShare),
                })}
              </span>
            ) : (
              t("annual-review.months_hover_hint")
            )}
          </span>
        </div>

        <div className="ar-months" role="list">
          {months.map((m) => {
            const isPeak = peakMonth !== null && m.month === peakMonth.month && m.total_tokens > 0;
            const isEmpty = m.total_tokens <= 0;
            const pct = maxMonthTokens > 0 ? Math.max(8, Math.round((m.total_tokens / maxMonthTokens) * 100)) : 0;
            const monthText = formatMonthLabel(review.year, m.month);
            const active = inspectedMonth?.month === m.month;
            return (
              <button
                key={m.month}
                type="button"
                role="listitem"
                className="ar-month-btn"
                data-month={m.month}
                data-peak={isPeak || undefined}
                data-active={active || undefined}
                aria-label={t("annual-review.months_detail", {
                  month: monthText,
                  tokens: formatTokens(m.total_tokens),
                  share: sharePercent(m.total_tokens / totalForShare),
                })}
                onMouseEnter={() => setActiveMonth(m.month)}
                onFocus={() => setActiveMonth(m.month)}
                onClick={() => setActiveMonth(m.month)}
              >
                <span className="ar-month-track" aria-hidden="true">
                  <span
                    className="ar-month-bar"
                    data-peak={isPeak || undefined}
                    data-empty={isEmpty || undefined}
                    style={isEmpty ? undefined : { height: `${pct}%` }}
                  />
                </span>
                <span className="ar-month-label">{monthText}</span>
              </button>
            );
          })}
        </div>
      </section>

      {/* ── Multi-Dimensional Breakdowns ──────────────────────────────── */}
      <section className="ar-section">
        <div className="ar-section-head">
          <h2 className="ar-section-title">{t("annual-review.breakdown_heading")}</h2>
        </div>
        <Tabs
          items={breakdownTabs}
          value={tab}
          onChange={setTab}
          label={t("annual-review.breakdown_heading")}
          idBase={tabsIdBase}
          className="ar-tabs-bar"
        />

        <TabPanel idBase={tabsIdBase} id={tab} className="ar-rank-list">
          {rows.length === 0 ? (
            <p className="ar-empty">{t("annual-review.empty_breakdown")}</p>
          ) : (
            rows.map((row, idx) => {
              const barPct = maxRowTokens > 0 ? Math.max(4, Math.round((row.tokens / maxRowTokens) * 100)) : 0;
              return (
                <div key={row.key} className="ar-rank-row" data-testid="annual-review-breakdown-row">
                  <div className="ar-rank-meta">
                    <span className="ar-rank-name">
                      {row.agent !== undefined && <AgentMark agent={row.agent} size={18} decorative />}
                      <span className="ar-rank-name-text">{row.label}</span>
                    </span>
                    <span className="ar-rank-nums">
                      <span className="ar-rank-tokens">{formatTokens(row.tokens)}</span>
                      <span className="ar-rank-share">{sharePercent(row.tokens / totalForShare)}</span>
                    </span>
                  </div>
                  <div className="ar-rank-track" aria-hidden="true">
                    <div
                      className="ar-rank-fill"
                      data-top={idx === 0 || undefined}
                      style={{ width: `${barPct}%` }}
                    />
                  </div>
                </div>
              );
            })
          )}
        </TabPanel>
      </section>

      {/* ── One-Click Annual Letter Stationery Card ───────────────────── */}
      <section className="ar-letter" data-testid="annual-review-letter-card">
        <div className="ar-letter-head">
          <span className="ar-kicker">
            <span className="ar-kicker-dot" aria-hidden="true" />
            {t("annual-review.letter_kicker")}
          </span>
          <h2 className="ar-letter-heading">{t("annual-review.letter_heading", { year: review.year })}</h2>
          <p className="ar-letter-desc">{t("annual-review.letter_description")}</p>
        </div>

        {!promptExpanded ? (
          <blockquote className="ar-letter-excerpt">{excerptText}</blockquote>
        ) : (
          <div className="ar-letter-editor">
            <label htmlFor={promptFieldId} className="sr-only">
              {t("annual-review.letter_prompt_label")}
            </label>
            <textarea
              id={promptFieldId}
              className="ar-letter-textarea"
              value={prompt}
              onChange={(e) => setPrompt(e.target.value)}
              disabled={sending}
              data-testid="annual-review-prompt-input"
            />
          </div>
        )}

        <div className="ar-letter-toggle-row">
          <button
            type="button"
            className="ar-link-btn"
            aria-expanded={promptExpanded}
            onClick={() => setPromptExpanded((v) => !v)}
            data-testid="annual-review-prompt-toggle"
          >
            <Icon name={promptExpanded ? "chevron-up" : "chevron-down"} size={14} />
            {promptExpanded ? t("annual-review.letter_preview_hide") : t("annual-review.letter_preview_show")}
          </button>
          {promptExpanded && promptModified && (
            <button
              type="button"
              className="ar-link-btn"
              onClick={() => setPrompt(defaultPrompt)}
              data-testid="annual-review-prompt-reset"
            >
              {t("annual-review.letter_reset")}
            </button>
          )}
        </div>

        {sendFailed && (
          <p role="alert" className="ar-letter-error" data-testid="annual-review-send-error">
            {t("annual-review.letter_send_failed")}
          </p>
        )}

        <div className="ar-letter-actions">
          <button
            type="button"
            className="ar-cta-btn"
            disabled={sending}
            onClick={() => void handleSendLetter()}
            data-testid="annual-review-send-letter"
          >
            <Icon name="mail" size={16} />
            {sending
              ? t("annual-review.letter_sending")
              : t("annual-review.letter_cta", { year: review.year })}
          </button>
          <button
            type="button"
            className="ar-later-btn"
            disabled={sending}
            onClick={handleDismiss}
            data-testid="annual-review-later"
          >
            {t("annual-review.later")}
          </button>
        </div>
      </section>
    </article>
  );
}

export function AnnualReviewPage({ year, onToggleSidebar }: AnnualReviewPageProps) {
  const headingId = useId();
  const manager = useShownManager();
  const initialHandoff = useRef<ReturnType<typeof takeAnnualReviewHandoff> | null>(null);
  if (initialHandoff.current === null) {
    initialHandoff.current = takeAnnualReviewHandoff(year);
  }

  const returnToRef = useRef<string | null>(initialHandoff.current.returnTo);
  const [review, setReview] = useState<AnnualReview | null>(() => initialHandoff.current?.review ?? null);
  const [loading, setLoading] = useState<boolean>(() => initialHandoff.current?.review === null);
  const skippedInitialFetchRef = useRef(Boolean(initialHandoff.current.review));
  const seenNotedRef = useRef(Boolean(initialHandoff.current.review?.seen));

  useEffect(() => {
    if (skippedInitialFetchRef.current) {
      skippedInitialFetchRef.current = false;
      return;
    }
    const controller = new AbortController();
    let live = true;
    setLoading(true);
    void fetchAnnualReview(year, controller.signal).then((data) => {
      if (!live || controller.signal.aborted) return;
      setReview(data && data.total_tokens > 0 ? data : null);
      seenNotedRef.current = Boolean(data?.seen);
      setLoading(false);
    });
    return () => {
      live = false;
      controller.abort();
    };
  }, [year, manager]);

  useEffect(() => {
    if (review) {
      setCurrentNavTitle(t("annual-review.title", { year: review.year }));
    }
  }, [review]);

  const handleClose = useCallback(() => {
    if (review && !seenNotedRef.current && shouldMarkSeenOnClose(review)) {
      seenNotedRef.current = true;
      void markAnnualReviewSeen(review.year);
    }
    returnFromAnnualReview(returnToRef.current);
  }, [review]);

  const handleMarkedSeen = useCallback((seenYear: number) => {
    seenNotedRef.current = true;
    setReview((prev) =>
      prev && prev.year === seenYear
        ? { ...prev, seen: true, seen_year: Math.max(prev.seen_year, seenYear), should_auto_show: false }
        : prev,
    );
  }, []);

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key !== "Escape" || e.defaultPrevented || e.isComposing) return;
      if (document.querySelector('[role="dialog"], [role="menu"]')) return;
      e.preventDefault();
      handleClose();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [handleClose]);

  return (
    <div className="ar-page">
      <div className="ar-shell">
        {loading ? (
          <div className="ar-state-card" role="status" aria-live="polite" data-testid="annual-review-loading">
            <Spinner />
            <p className="ar-state-body">{t("annual-review.loading")}</p>
          </div>
        ) : !review ? (
          <div className="ar-state-card" data-testid="annual-review-unavailable">
            <Icon name="sparkles" size={22} />
            <h1 className="ar-state-title">{t("annual-review.unavailable_title")}</h1>
            <p className="ar-state-body">{t("annual-review.unavailable_body")}</p>
            <button
              type="button"
              className="ar-later-btn"
              onClick={handleClose}
              data-testid="annual-review-back"
            >
              <Icon name="arrow-left" size={15} />
              {t("annual-review.back")}
            </button>
          </div>
        ) : (
          <AnnualReviewContent
            review={review}
            headingId={headingId}
            onClose={handleClose}
            onToggleSidebar={onToggleSidebar}
            onMarkedSeen={handleMarkedSeen}
          />
        )}
      </div>
    </div>
  );
}

export default AnnualReviewPage;
