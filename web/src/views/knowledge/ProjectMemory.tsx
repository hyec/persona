// A project's effective long-term memory (#33599, PR #44155): the outcomes, decisions and pitfalls Persona keeps in
// memory.jsonl and hands to the model on later snapshots and dispatches. The owner reads them on the project page and
// retires one that is stale (DELETE …/memory/{record}, optional reason); a retired record stops reaching the model
// without being deleted from the store. The section is drawn only once the hub answers the list route: an old hub
// without it answers 404/405/501 and the section stays hidden, exactly like the lessons section.
import { useEffect, useId, useRef, useState, type ReactNode } from "react";
import { t } from "../../i18n";
import { ApiError, isAbort } from "../../lib/api";
import { plainErrorText } from "./plain-error";
import { ago } from "../../lib/format";
import { onHubEvent } from "../../lib/store";
import { Button, Dialog } from "../../ui/atoms";
import { Card, MoreRow, SectionTitle } from "./KBParts";
import {
  getProjectMemory,
  isProjectMemoryUnavailableStatus,
  retireProjectMemory,
  type ProjectMemoryAuth,
  type ProjectMemoryRecord,
  type ProjectMemoryRetireResponse,
} from "../../lib/kb-project-memory";

/** Records shown before "Show all". */
const MEMORY_SHOWN = 5;
/** The server clips an owner reason to this many runes (memoryReasonMaxRunes). */
export const MEMORY_REASON_MAX = 500;

const TYPE_KEY: Record<string, string> = {
  outcome: "kind_outcome",
  decision: "kind_decision",
  pitfall: "kind_pitfall",
};

export interface ProjectMemoryViewProps {
  phase: "loading" | "ready" | "error" | "unavailable";
  records: ProjectMemoryRecord[];
  error?: string;
  showAll: boolean;
  retiring: ProjectMemoryRecord | null;
  shownRecord?: ProjectMemoryRecord | null;
  reason: string;
  retireBusy?: boolean;
  retireError?: string;
  now?: number | (() => number);
  formatAgo?: (iso: string) => string;
  onToggleAll: () => void;
  onRetry: () => void;
  onOpenRetire: (record: ProjectMemoryRecord) => void;
  onCloseRetire: () => void;
  onReasonChange: (value: string) => void;
  onConfirmRetire: () => void;
}

export interface RetireMemoryDialogViewProps {
  record: ProjectMemoryRecord | null;
  shownRecord?: ProjectMemoryRecord | null;
  reason: string;
  busy?: boolean;
  error?: string;
  now?: number | (() => number);
  formatAgo?: (iso: string) => string;
  onReasonChange: (value: string) => void;
  onConfirm: () => void;
  onClose: () => void;
}

/** The hub calls and optional test/host seams. */
export interface ProjectMemoryDeps {
  list: (signal?: AbortSignal) => Promise<{ records: ProjectMemoryRecord[] }>;
  retire: (record: string, reason: string, signal?: AbortSignal) => Promise<ProjectMemoryRetireResponse>;
  /** Subscribe to this project's `kb.changed` (`what: "memory"`) frames; defaults to the global hub socket. */
  subscribeChanged?: (listener: () => void) => () => void;
  now?: number | (() => number);
  formatAgo?: (iso: string) => string;
  /** Format thrown errors (defaults to plainErrorText). */
  formatError?: (error: unknown) => string;
  /** Error observer for a failed background read or retire. */
  onError?: (message: string) => void;
  /** Optional custom section renderer (the pilot tabbed page wraps it in a collapsible disclosure). */
  renderView?: (props: ProjectMemoryViewProps) => ReactNode;
}

export interface ProjectMemoryProps {
  deps: ProjectMemoryDeps;
  current: () => boolean;
}

const noopSubscribe = () => () => {};

function resolveNow(now?: number | (() => number)): number | undefined {
  return now === undefined ? undefined : typeof now === "function" ? now() : now;
}

function formatRecordedAt(
  iso: string | undefined,
  formatAgo?: (iso: string) => string,
  now?: number | (() => number),
): string {
  if (!iso) return "";
  if (formatAgo) return formatAgo(iso);
  if (now !== undefined) return ago(iso, resolveNow(now));
  return ago(iso);
}

function safeFormatError(fmt: ((error: unknown) => string) | undefined, error: unknown): string {
  if (!fmt) return plainErrorText(error);
  try {
    return fmt(error);
  } catch {
    return plainErrorText(error);
  }
}

function isUnavailable(error: unknown): boolean {
  return error instanceof ApiError && isProjectMemoryUnavailableStatus(error.status);
}

function normalizeRecords(value: unknown): ProjectMemoryRecord[] {
  if (typeof value !== "object" || value === null) return [];
  const records = (value as { records?: unknown }).records;
  return Array.isArray(records) ? records.filter((r): r is ProjectMemoryRecord => typeof r === "object" && r !== null && typeof (r as ProjectMemoryRecord).id === "string") : [];
}

/** Default subscription: the same `kb.changed` project-memory notification settlement and the model tool emit. */
function subscribeProjectMemoryChanged(
  project: string,
  listener: () => void,
  canonicalId?: () => string | undefined,
): () => void {
  return onHubEvent("kb.changed", (msg) => {
    // kb.KindProject is the plural "projects", matching the KB kind used on the project page.
    if (msg.kind !== "projects" || msg.what !== "memory") return;
    const eventId = typeof msg.id === "string" ? msg.id.toLowerCase() : "";
    const known = [project, canonicalId?.()]
      .filter((value): value is string => typeof value === "string" && value.length > 0)
      .map((value) => value.toLowerCase());
    // An id-less frame (or a hub that omits it) is addressed to the open page's project; refetch rather than miss it.
    if (eventId && known.length > 0 && !known.includes(eventId)) return;
    listener();
  });
}

/** Builds the REST deps for one project, matching the lessons route's auth and encoding. */
export function projectMemoryDeps(
  project: string,
  auth: ProjectMemoryAuth,
  options: { canonicalId?: () => string | undefined } = {},
): ProjectMemoryDeps {
  return {
    list: (signal?: AbortSignal) => getProjectMemory(project, auth, signal),
    retire: (record, reason, signal?: AbortSignal) => retireProjectMemory(project, record, reason, auth, signal),
    subscribeChanged: (listener) => subscribeProjectMemoryChanged(project, listener, options.canonicalId),
  };
}

function MemoryRow({
  record,
  now,
  formatAgo,
  onRetire,
}: {
  record: ProjectMemoryRecord;
  now?: number | (() => number);
  formatAgo?: (iso: string) => string;
  onRetire: () => void;
}) {
  const labelKey = TYPE_KEY[record.type] ?? "kind_other";
  const when = formatRecordedAt(record.recorded_at, formatAgo, now);
  return (
    <div className="flex min-w-0 items-start gap-3">
      <div className="min-w-0 flex-1">
        <div className="flex min-w-0 flex-wrap items-baseline gap-x-2 gap-y-0.5 text-submeta">
          <span className="shrink-0 font-semibold text-ink-2">{t(`knowledge-projectmemory.${labelKey}`)}</span>
          {when && <span className="shrink-0 text-ink-3">{when}</span>}
        </div>
        <p className="mt-0.5 break-words text-meta leading-relaxed text-ink select-text">{record.text}</p>
      </div>
      <div className="flex shrink-0 items-center gap-1">
        <Button tone="quiet" icon="trash" onClick={onRetire}>{t("knowledge-projectmemory.retire")}</Button>
      </div>
    </div>
  );
}

/** Pure presentational retire confirmation dialog with an optional reason. */
export function RetireMemoryDialogView({
  record,
  shownRecord,
  reason,
  busy = false,
  error = "",
  now,
  formatAgo,
  onReasonChange,
  onConfirm,
  onClose,
}: RetireMemoryDialogViewProps) {
  const label = useId();
  const shown = record ?? shownRecord ?? null;
  const over = [...reason].length > MEMORY_REASON_MAX;
  const when = shown ? formatRecordedAt(shown.recorded_at, formatAgo, now) : "";
  return (
    <Dialog
      open={!!record}
      onClose={() => !busy && onClose()}
      title={t("knowledge-projectmemory.retire_title")}
      width={460}
      footer={
        <>
          <Button tone="quiet" disabled={busy} onClick={onClose}>{t("common.cancel")}</Button>
          <Button tone="danger" icon="trash" busy={busy} disabled={over} onClick={onConfirm}>
            {t("knowledge-projectmemory.retire")}
          </Button>
        </>
      }
    >
      {shown && (
        <div className="rounded-control bg-field p-3">
          <div className="flex flex-wrap items-baseline gap-x-2 text-submeta">
            <span className="font-semibold text-ink-2">{t(`knowledge-projectmemory.${TYPE_KEY[shown.type] ?? "kind_other"}`)}</span>
            {when && <span className="text-ink-3">{when}</span>}
          </div>
          <p className="mt-1 break-words text-meta leading-relaxed text-ink">{shown.text}</p>
        </div>
      )}
      <p className="mt-3 text-label leading-relaxed text-ink-2">{t("knowledge-projectmemory.retire_body")}</p>
      <label htmlFor={label} className="mt-3 block text-label text-ink-2">{t("knowledge-projectmemory.reason_label")}</label>
      <textarea
        id={label}
        value={reason}
        onChange={(event) => onReasonChange(event.target.value)}
        disabled={busy}
        rows={2}
        maxLength={MEMORY_REASON_MAX * 2}
        placeholder={t("knowledge-projectmemory.reason_placeholder")}
        className="mt-1 w-full resize-y rounded-control bg-field p-3 text-sm leading-relaxed text-ink shadow-btn outline-none focus:ring-1 focus:ring-accent disabled:opacity-70"
      />
      <p className="mt-1 text-submeta leading-relaxed text-ink-3">
        {over
          ? t("knowledge-projectmemory.reason_too_long", { max: MEMORY_REASON_MAX })
          : t("knowledge-projectmemory.reason_hint", { max: MEMORY_REASON_MAX })}
      </p>
      {error && (
        <p role="alert" className="mt-2 break-words text-label text-red">
          {t("knowledge-projectmemory.retire_failed", { error })}
        </p>
      )}
    </Dialog>
  );
}

/** Pure presentational section for a project's memory and its retire dialog. */
export function ProjectMemoryView({
  phase,
  records,
  error = "",
  showAll,
  retiring,
  shownRecord,
  reason,
  retireBusy = false,
  retireError = "",
  now,
  formatAgo,
  onToggleAll,
  onRetry,
  onOpenRetire,
  onCloseRetire,
  onReasonChange,
  onConfirmRetire,
}: ProjectMemoryViewProps) {
  const titleId = useId();
  if (phase === "unavailable" || phase === "loading") return null;

  return (
    <section aria-labelledby={titleId}>
      <SectionTitle title={<span id={titleId}>{t("knowledge-projectmemory.title")}</span>} count={phase === "ready" ? records.length : undefined} />
      {phase === "error" ? (
        <Card>
          <div className="flex flex-col gap-3 px-4 py-4">
            <p role="alert" className="break-words text-label leading-relaxed text-red">
              {t("knowledge-projectmemory.load_failed", { error })}
            </p>
            <div>
              <Button tone="quiet" onClick={onRetry}>{t("knowledge-projectmemory.retry")}</Button>
            </div>
          </div>
        </Card>
      ) : records.length === 0 ? (
        <Card>
          <p className="px-4 py-4 text-meta leading-relaxed text-ink-3">{t("knowledge-projectmemory.empty")}</p>
        </Card>
      ) : (
        <Card>
          <ul className="divide-y divide-line">
            {(showAll ? records : records.slice(0, MEMORY_SHOWN)).map((record) => (
              <li key={record.id} className="px-4 py-3">
                <MemoryRow record={record} now={now} formatAgo={formatAgo} onRetire={() => onOpenRetire(record)} />
              </li>
            ))}
          </ul>
          {records.length > MEMORY_SHOWN && (
            <MoreRow
              open={showAll}
              label={t("knowledge-projectmemory.show_all", { count: records.length })}
              onClick={onToggleAll}
            />
          )}
        </Card>
      )}
      <p className="mt-2 px-1 text-submeta leading-relaxed text-ink-3">{t("knowledge-projectmemory.footer")}</p>
      <RetireMemoryDialogView
        record={retiring}
        shownRecord={shownRecord}
        reason={reason}
        busy={retireBusy}
        error={retireError}
        now={now}
        formatAgo={formatAgo}
        onReasonChange={onReasonChange}
        onConfirm={onConfirmRetire}
        onClose={onCloseRetire}
      />
    </section>
  );
}

interface MemoryState {
  phase: "loading" | "ready" | "error" | "unavailable";
  records: ProjectMemoryRecord[];
  error: string;
}

interface DialogState {
  target: ProjectMemoryRecord;
  reason: string;
  busy: boolean;
  error: string;
}

export function ProjectMemory({ deps, current }: ProjectMemoryProps) {
  const [state, setState] = useState<MemoryState>({ phase: "loading", records: [], error: "" });
  const [showAll, setShowAll] = useState(false);
  const [dialog, setDialog] = useState<DialogState | null>(null);
  const [shownRecord, setShownRecord] = useState<ProjectMemoryRecord | null>(null);

  const depsRef = useRef(deps);
  depsRef.current = deps;
  const currentRef = useRef(current);
  currentRef.current = current;
  const stateRef = useRef(state);
  stateRef.current = state;
  const dialogRef = useRef<DialogState | null>(dialog);
  dialogRef.current = dialog;

  const listAbortRef = useRef<AbortController | null>(null);
  const retireAbortRef = useRef<AbortController | null>(null);
  const loadSeqRef = useRef(0);
  const busyRef = useRef(false);
  /**
   * A list read was fenced at retirement start or a kb.changed frame arrived while the retire request owned the
   * section. The fence/discard can swallow that write's refresh, so one catch-up runLoad is queued after settle.
   */
  const refreshQueuedRef = useRef(false);

  const formatError = (error: unknown) => safeFormatError(depsRef.current.formatError, error);
  const reportError = (message: string) => {
    try {
      depsRef.current.onError?.(message);
    } catch {
      // Observers must never break the view.
    }
  };

  /**
   * Retirement is authoritative: abort any list read already in flight and retire its sequence so a slow GET cannot
   * paint a pre-retire list over the DELETE result or over a failure rollback. Mirrors ProjectLessons' pending-list
   * fence (abort the controller and bump the list sequence when a remove settles).
   */
  const fenceListLoad = (): boolean => {
    const pending = listAbortRef.current;
    if (pending) {
      pending.abort();
      listAbortRef.current = null;
    }
    loadSeqRef.current += 1;
    return pending !== null;
  };

  const runLoad = async () => {
    const controller = new AbortController();
    listAbortRef.current?.abort();
    listAbortRef.current = controller;
    const seq = ++loadSeqRef.current;
    try {
      const list = await depsRef.current.list(controller.signal);
      if (seq !== loadSeqRef.current || !currentRef.current()) return;
      setState({ phase: "ready", records: normalizeRecords(list), error: "" });
    } catch (error) {
      if (seq !== loadSeqRef.current) return;
      if (isAbort(error)) return;
      if (isUnavailable(error)) {
        setState({ phase: "unavailable", records: [], error: "" });
        return;
      }
      if (stateRef.current.phase === "ready") {
        // A background refresh failure keeps the list already shown.
        reportError(formatError(error));
        return;
      }
      setState({ phase: "error", records: [], error: formatError(error) });
    } finally {
      if (listAbortRef.current === controller) listAbortRef.current = null;
    }
  };

  useEffect(() => {
    void runLoad();
    const unsubscribe = deps.subscribeChanged
      ? deps.subscribeChanged(() => {
          // The retire request's own response is authoritative while it is in flight. Remember the frame so its
          // external write is re-read once retirement settles instead of being dropped by the busy fence.
          if (busyRef.current) {
            refreshQueuedRef.current = true;
            return;
          }
          void runLoad();
        })
      : noopSubscribe();
    return () => {
      listAbortRef.current?.abort();
      unsubscribe();
      refreshQueuedRef.current = false;
    };
    // deps is memoized by the page; runLoad reads deps through depsRef.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [deps]);

  const toggleAll = () => setShowAll((open) => !open);

  const openRetire = (record: ProjectMemoryRecord) => {
    if (!currentRef.current() || busyRef.current) return;
    setShownRecord(record);
    setDialog({ target: record, reason: "", busy: false, error: "" });
  };

  const closeRetire = () => {
    if (dialogRef.current?.busy) return;
    retireAbortRef.current?.abort();
    retireAbortRef.current = null;
    setDialog(null);
  };

  const changeReason = (value: string) => {
    setDialog((prev) => (prev && !prev.busy ? { ...prev, reason: value } : prev));
  };

  const confirmRetire = async () => {
    const active = dialogRef.current;
    if (!active || active.busy || !currentRef.current()) return;
    const target = active.target;
    if ([...active.reason].length > MEMORY_REASON_MAX) return;

    // Cancel and invalidate a list GET that a kb.changed refresh started before retirement: it must not resolve later
    // and overwrite the optimistic list, the DELETE answer or the failure rollback. The aborted read may already carry
    // an external write, so queue one catch-up read after the request settles.
    if (fenceListLoad()) refreshQueuedRef.current = true;

    // Remove immediately for feedback; restore the snapshot if the request fails (rollback).
    const snapshot = stateRef.current.records;
    busyRef.current = true;
    setState((prev) => (prev.phase === "ready" ? { ...prev, records: prev.records.filter((r) => r.id !== target.id) } : prev));
    setDialog((prev) => (prev ? { ...prev, busy: true, error: "" } : prev));

    const controller = new AbortController();
    retireAbortRef.current = controller;
    try {
      const result = await depsRef.current.retire(target.id, active.reason, controller.signal);
      if (!currentRef.current()) return;
      // Re-fence at settle so a list read that was somehow still pending cannot clobber the authoritative answer.
      fenceListLoad();
      const records = normalizeRecords(result);
      setState({ phase: "ready", records, error: "" });
      setDialog(null);
    } catch (error) {
      if (!currentRef.current()) return;
      fenceListLoad();
      if (isAbort(error)) {
        // Close was requested: restore so the list stays consistent with the server.
        setState((prev) => ({ ...prev, phase: "ready", records: snapshot, error: "" }));
        setDialog(null);
        return;
      }
      setState((prev) => ({ ...prev, phase: "ready", records: snapshot, error: "" }));
      const message = formatError(error);
      setDialog((prev) => (prev ? { ...prev, busy: false, error: message } : prev));
      reportError(message);
    } finally {
      busyRef.current = false;
      if (retireAbortRef.current === controller) retireAbortRef.current = null;
      // Re-read any external write the fence or the busy guard swallowed. runLoad only replaces the list state; it
      // never closes the retire dialog or clears its error, so a failed DELETE keeps showing the error underneath.
      if (!currentRef.current()) {
        refreshQueuedRef.current = false;
      } else if (refreshQueuedRef.current) {
        refreshQueuedRef.current = false;
        void runLoad();
      }
    }
  };

  const viewProps: ProjectMemoryViewProps = {
    phase: state.phase,
    records: state.records,
    error: state.error,
    showAll,
    retiring: dialog?.target ?? null,
    shownRecord,
    reason: dialog?.reason ?? "",
    retireBusy: dialog?.busy ?? false,
    retireError: dialog?.error ?? "",
    now: deps.now,
    formatAgo: deps.formatAgo,
    onToggleAll: toggleAll,
    onRetry: () => void runLoad(),
    onOpenRetire: openRetire,
    onCloseRetire: closeRetire,
    onReasonChange: changeReason,
    onConfirmRetire: () => void confirmRetire(),
  };

  if (deps.renderView) return <>{deps.renderView(viewProps)}</>;
  return <ProjectMemoryView {...viewProps} />;
}
