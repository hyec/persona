// @vitest-environment jsdom
// Project memory section (#33599, PR #44155): lists effective records with type/time/text; retires with an optional
// reason and confirmation, removes immediately, rolls back on failure and shows the hub's list; an old hub without the
// route (404/405/501) hides the section silently; kb.changed memory frames refresh it.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const hub = vi.hoisted(() => {
  const listeners = new Map<string, Set<(message: Record<string, unknown>) => void>>();
  return {
    listeners,
    onHubEvent: vi.fn((type: string, listener: (message: Record<string, unknown>) => void) => {
      if (!listeners.has(type)) listeners.set(type, new Set());
      listeners.get(type)!.add(listener);
      return () => listeners.get(type)?.delete(listener);
    }),
  };
});

vi.mock("../../lib/store", () => ({ onHubEvent: hub.onHubEvent }));

import { initI18n, t } from "../../i18n";
import { ApiError } from "../../lib/api";
import { ago } from "../../lib/format";
import { projectMemoryDeps, ProjectMemory } from "./ProjectMemory";
import type { ProjectMemoryDeps } from "./ProjectMemory";
import type { ProjectMemoryRecord, ProjectMemoryRetireResponse } from "../../lib/kb-project-memory";
import { runMbtAsync, type AsyncMbtModel } from "../../test/mbt-engine";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: Root;
let host: HTMLDivElement;

const NOW = Date.UTC(2026, 11, 27, 8, 0, 0);
const WHEN = new Date(NOW - 2 * 3600_000).toISOString();

const MEMORY: ProjectMemoryRecord[] = [
  { id: "dec-1", type: "decision", text: "Ship the memory route behind full credentials.", recorded_at: WHEN },
  { id: "pit-1", type: "pitfall", text: "Never fetch the personal fork.", recorded_at: WHEN },
  { id: "out-1", type: "outcome", text: "Owner route merged.", recorded_at: WHEN },
  { id: "dec-2", type: "decision", text: "Keep the UI in web/.", recorded_at: WHEN },
  { id: "pit-2", type: "pitfall", text: "Avoid the shared git stash.", recorded_at: WHEN },
  { id: "out-2", type: "outcome", text: "Gates green.", recorded_at: WHEN },
];

const listOf = (records: ProjectMemoryRecord[] = MEMORY) => vi.fn(async () => ({ records }));

interface PendingListGet {
  signal: AbortSignal;
  resolve: (value: { records: ProjectMemoryRecord[] }) => void;
  reject: (error: unknown) => void;
}

/** Each list call stays pending until the test settles its own handle, so reads can be settled out of order. */
function deferredList() {
  const gets: PendingListGet[] = [];
  const list = vi.fn((signal?: AbortSignal) =>
    new Promise<{ records: ProjectMemoryRecord[] }>((resolve, reject) => {
      gets.push({ signal: signal!, resolve, reject });
    }),
  );
  return { list, gets };
}

const retireResult = (records: ProjectMemoryRecord[]): ProjectMemoryRetireResponse => ({
  status: "created",
  record: { id: records[0]?.id ?? "x" },
  records,
});

const flush = async () => {
  for (let i = 0; i < 8; i++) await act(async () => { await Promise.resolve(); });
};

const buttons = (label: string) =>
  [...document.querySelectorAll<HTMLButtonElement>("button")].filter((b) => b.textContent?.trim() === label);
const dialog = () => document.querySelector<HTMLElement>('[role="dialog"]');

async function mount(deps: ProjectMemoryDeps) {
  await act(async () => root.render(<ProjectMemory deps={deps} current={() => true} />));
  await flush();
}

function setValue(el: HTMLTextAreaElement, value: string) {
  const set = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!;
  set.call(el, value);
  el.dispatchEvent(new Event("input", { bubbles: true }));
}

beforeEach(async () => {
  await initI18n("en");
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  document.body.innerHTML = "";
  hub.listeners.clear();
  hub.onHubEvent.mockClear();
});

describe("ProjectMemory", () => {
  it("lists type label, time and text for each record", async () => {
    await mount({ list: listOf(MEMORY.slice(0, 3)), retire: vi.fn(), formatAgo: () => ago(WHEN, NOW) });
    const text = host.textContent ?? "";
    expect(text).toContain(t("knowledge-projectmemory.title"));
    expect(text).toContain(t("knowledge-projectmemory.kind_decision"));
    expect(text).toContain(t("knowledge-projectmemory.kind_pitfall"));
    expect(text).toContain(t("knowledge-projectmemory.kind_outcome"));
    expect(text).toContain("Ship the memory route behind full credentials.");
    expect(text).toContain(ago(WHEN, NOW));
    expect(host.querySelectorAll("li")).toHaveLength(3);
    expect(buttons(t("knowledge-projectmemory.retire"))).toHaveLength(3);
  });

  it("shows an empty state when the project has no effective memory", async () => {
    await mount({ list: listOf([]), retire: vi.fn() });
    expect(host.textContent).toContain(t("knowledge-projectmemory.title"));
    expect(host.textContent).toContain(t("knowledge-projectmemory.empty"));
    expect(host.querySelectorAll("li")).toHaveLength(0);
  });

  it("caps the list at five with Show all", async () => {
    await mount({ list: listOf(MEMORY), retire: vi.fn() });
    expect(host.querySelectorAll("li")).toHaveLength(5);
    const more = buttons(t("knowledge-projectmemory.show_all", { count: MEMORY.length }))[0];
    expect(more).toBeDefined();
    await act(async () => more.click());
    await flush();
    expect(host.querySelectorAll("li")).toHaveLength(6);
  });

  it.each([404, 405, 501])("hides completely on old hub status %s without an error", async (status) => {
    await mount({
      list: vi.fn(async () => { throw new ApiError(status, "not supported", {}); }),
      retire: vi.fn(),
    });
    expect(host.innerHTML).toBe("");
    expect(host.textContent).not.toContain(t("knowledge-projectmemory.load_failed", { error: "" }));
  });

  it("shows a retryable load error for other failures and recovers", async () => {
    let fail = true;
    const list = vi.fn(async () => {
      if (fail) throw new ApiError(500, "boom", {});
      return { records: MEMORY.slice(0, 1) };
    });
    await mount({ list, retire: vi.fn(), formatError: (e) => (e instanceof ApiError ? e.message : String(e)) });
    expect(host.textContent).toContain(t("knowledge-projectmemory.load_failed", { error: "boom" }));
    expect(buttons(t("knowledge-projectmemory.retry"))).toHaveLength(1);
    fail = false;
    await act(async () => buttons(t("knowledge-projectmemory.retry"))[0].click());
    await flush();
    expect(host.textContent).toContain("Ship the memory route behind full credentials.");
  });

  it("strips a trailing HTTP status tail from the default load error text", async () => {
    await mount({
      list: vi.fn(async () => { throw new ApiError(500, "boom", { user_message: "Project memory could not be loaded." }); }),
      retire: vi.fn(),
    });
    expect(host.textContent).toContain("Project memory could not be loaded.");
    expect(host.textContent).not.toContain("HTTP 500");
  });

  it("asks before retiring, sends the optional reason, removes immediately and adopts the hub list", async () => {
    let resolveDelete!: (value: ProjectMemoryRetireResponse) => void;
    const pending = new Promise<ProjectMemoryRetireResponse>((res) => { resolveDelete = res; });
    const retire = vi.fn(() => pending);
    await mount({ list: listOf(MEMORY.slice(0, 2)), retire });

    await act(async () => buttons(t("knowledge-projectmemory.retire"))[0].click());
    expect(retire).not.toHaveBeenCalled();
    expect(dialog()).toBeTruthy();
    expect(document.body.textContent).toContain(t("knowledge-projectmemory.retire_body"));
    const area = document.querySelector<HTMLTextAreaElement>("textarea")!;
    await act(async () => setValue(area, "  obsolete now  "));

    await act(async () => buttons(t("knowledge-projectmemory.retire")).at(-1)!.click());
    expect(retire).toHaveBeenCalledWith("dec-1", "  obsolete now  ", expect.any(AbortSignal));
    // Immediate optimistic removal before the answer arrives.
    expect(host.textContent).not.toContain("Ship the memory route behind full credentials.");

    await act(async () => resolveDelete(retireResult([MEMORY[1]])));
    await flush();
    expect(dialog()).toBeNull();
    expect(host.textContent).toContain("Never fetch the personal fork.");
    expect(host.textContent).not.toContain("Ship the memory route behind full credentials.");
  });

  it("retries without a reason and disables confirm over the reason limit", async () => {
    const retire = vi.fn(async () => retireResult([]));
    await mount({ list: listOf(MEMORY.slice(0, 1)), retire });
    await act(async () => buttons(t("knowledge-projectmemory.retire"))[0].click());
    const area = document.querySelector<HTMLTextAreaElement>("textarea")!;
    await act(async () => setValue(area, "x".repeat(501)));
    expect(buttons(t("knowledge-projectmemory.retire")).at(-1)!.disabled).toBe(true);
    await act(async () => setValue(area, ""));
    await act(async () => buttons(t("knowledge-projectmemory.retire")).at(-1)!.click());
    await flush();
    expect(retire).toHaveBeenCalledWith("dec-1", "", expect.any(AbortSignal));
  });

  it("rolls the row back and shows the failure, then succeeds on retry", async () => {
    let fail = true;
    const retire = vi.fn(async () => {
      if (fail) throw new Error("Synthetic failure");
      return retireResult([MEMORY[1]]);
    });
    await mount({ list: listOf(MEMORY.slice(0, 2)), retire });
    await act(async () => buttons(t("knowledge-projectmemory.retire"))[0].click());
    await act(async () => buttons(t("knowledge-projectmemory.retire")).at(-1)!.click());
    await flush();
    // The optimistic removal is rolled back and the dialog stays with an error.
    expect(host.textContent).toContain("Ship the memory route behind full credentials.");
    expect(document.body.textContent).toContain(t("knowledge-projectmemory.retire_failed", { error: "Synthetic failure" }));
    expect(dialog()).toBeTruthy();

    fail = false;
    await act(async () => buttons(t("knowledge-projectmemory.retire")).at(-1)!.click());
    await flush();
    expect(dialog()).toBeNull();
    expect(host.textContent).toContain("Never fetch the personal fork.");
  });

  it("fences an in-flight list read so a slow GET cannot resurrect a retired record", async () => {
    const { list, gets } = deferredList();
    const retire = vi.fn(async () => retireResult([MEMORY[1]!]));
    let notify: () => void = () => {};
    await mount({ list, retire, subscribeChanged: (listener) => { notify = listener; return () => {}; } });

    await act(async () => gets[0]!.resolve({ records: MEMORY.slice(0, 2) }));
    await flush();

    // A kb.changed refresh is already in flight when the owner confirms retirement.
    await act(async () => notify());
    await flush();
    expect(list).toHaveBeenCalledTimes(2);
    const fencedGet = gets[1]!;
    expect(fencedGet.signal.aborted).toBe(false);

    await act(async () => buttons(t("knowledge-projectmemory.retire"))[0]!.click());
    await act(async () => buttons(t("knowledge-projectmemory.retire")).at(-1)!.click());

    // Starting retirement cancels and invalidates that older list read.
    expect(fencedGet.signal.aborted).toBe(true);
    await flush();
    expect(dialog()).toBeNull();
    expect(host.textContent).toContain("Never fetch the personal fork.");

    // The fence queues one catch-up read after settle; it must be a fresh, non-aborted GET.
    const catchUp = gets[gets.length - 1]!;
    expect(catchUp.signal).not.toBe(fencedGet.signal);
    expect(catchUp.signal.aborted).toBe(false);

    // The slow fenced GET answers after the fast DELETE; its stale list must not repaint the retired row.
    await act(async () => fencedGet.resolve({ records: MEMORY.slice(0, 2) }));
    await flush();
    expect(host.textContent).not.toContain("Ship the memory route behind full credentials.");
    expect(host.textContent).toContain("Never fetch the personal fork.");

    // The catch-up read converges to the hub's authoritative list.
    await act(async () => catchUp.resolve({ records: [MEMORY[1]!] }));
    await flush();
    expect(host.textContent).not.toContain("Ship the memory route behind full credentials.");
    expect(host.textContent).toContain("Never fetch the personal fork.");
  });

  it("keeps the failure rollback authoritative over a list read already in flight", async () => {
    const { list, gets } = deferredList();
    const retire = vi.fn(async () => {
      throw new Error("Synthetic failure");
    });
    let notify: () => void = () => {};
    await mount({ list, retire, subscribeChanged: (listener) => { notify = listener; return () => {}; } });

    await act(async () => gets[0]!.resolve({ records: MEMORY.slice(0, 2) }));
    await flush();

    await act(async () => notify());
    await flush();
    const fencedGet = gets[1]!;

    await act(async () => buttons(t("knowledge-projectmemory.retire"))[0]!.click());
    await act(async () => buttons(t("knowledge-projectmemory.retire")).at(-1)!.click());
    expect(fencedGet.signal.aborted).toBe(true);
    await flush();
    // The DELETE failed: the snapshot is restored and the dialog keeps the error.
    expect(dialog()).toBeTruthy();
    expect(host.textContent).toContain("Ship the memory route behind full credentials.");
    expect(document.body.textContent).toContain(t("knowledge-projectmemory.retire_failed", { error: "Synthetic failure" }));

    // The fence still queues a catch-up read after the failed settle.
    const catchUp = gets[gets.length - 1]!;
    expect(catchUp.signal).not.toBe(fencedGet.signal);
    expect(catchUp.signal.aborted).toBe(false);

    // The old read resolves late with a list that also has a newer record; it must not overwrite the rollback.
    await act(async () => fencedGet.resolve({ records: [MEMORY[0]!, MEMORY[1]!, MEMORY[2]!] }));
    await flush();
    expect(host.textContent).toContain("Ship the memory route behind full credentials.");
    expect(host.textContent).not.toContain("Owner route merged.");
    expect(dialog()).toBeTruthy();
    expect(document.body.textContent).toContain(t("knowledge-projectmemory.retire_failed", { error: "Synthetic failure" }));

    // The catch-up read converges to the hub truth without dismissing the error dialog.
    await act(async () => catchUp.resolve({ records: [MEMORY[0]!, MEMORY[1]!, MEMORY[2]!] }));
    await flush();
    expect(host.textContent).toContain("Owner route merged.");
    expect(dialog()).toBeTruthy();
    expect(document.body.textContent).toContain(t("knowledge-projectmemory.retire_failed", { error: "Synthetic failure" }));
  });

  it("queues a catch-up refresh after retirement fences a GET or suppresses a change event", async () => {
    const server: ProjectMemoryRecord[] = [MEMORY[0]!, MEMORY[1]!];
    const gets: Array<{
      signal: AbortSignal;
      resolve: (value: { records: ProjectMemoryRecord[] }) => void;
    }> = [];
    const list = vi.fn((signal?: AbortSignal) =>
      new Promise<{ records: ProjectMemoryRecord[] }>((resolve) => {
        gets.push({ signal: signal!, resolve });
      }),
    );
    let resolveDelete!: (value: ProjectMemoryRetireResponse) => void;
    const retire = vi.fn(
      () => new Promise<ProjectMemoryRetireResponse>((resolve) => { resolveDelete = resolve; }),
    );
    let notify: () => void = () => {};
    await mount({ list, retire, subscribeChanged: (listener) => { notify = listener; return () => {}; } });

    await act(async () => gets[0]!.resolve({ records: server }));
    await flush();

    // A kb.changed refresh is in flight when retirement starts and gets fenced.
    server.push(MEMORY[2]!);
    await act(async () => notify());
    await flush();
    expect(gets).toHaveLength(2);
    const fencedGet = gets[1]!;

    await act(async () => buttons(t("knowledge-projectmemory.retire"))[0]!.click());
    await act(async () => buttons(t("knowledge-projectmemory.retire")).at(-1)!.click());
    expect(fencedGet.signal.aborted).toBe(true);

    // Another write arrives while the DELETE is busy; the event is suppressed but must not be forgotten.
    server.push(MEMORY[3]!);
    await act(async () => notify());
    await flush();

    // The DELETE answer is built before those concurrent writes; the hub truth has already dropped the target.
    await act(async () => resolveDelete(retireResult([MEMORY[1]!])));
    server.splice(server.findIndex((record) => record.id === MEMORY[0]!.id), 1);
    await flush();
    expect(dialog()).toBeNull();

    // A single catch-up GET after settle must converge to the latest server truth.
    expect(gets.length).toBeGreaterThan(2);
    const catchUp = gets[gets.length - 1]!;
    expect(catchUp.signal.aborted).toBe(false);
    await act(async () => catchUp.resolve({ records: server }));
    await flush();
    expect(host.textContent).toContain(MEMORY[1]!.text);
    expect(host.textContent).toContain(MEMORY[2]!.text);
    expect(host.textContent).toContain(MEMORY[3]!.text);
    expect(host.textContent).not.toContain(MEMORY[0]!.text);
  });

  it("keeps the failure dialog and error while the catch-up refresh converges the list", async () => {
    const server: ProjectMemoryRecord[] = [MEMORY[0]!, MEMORY[1]!];
    const gets: Array<{
      signal: AbortSignal;
      resolve: (value: { records: ProjectMemoryRecord[] }) => void;
    }> = [];
    const list = vi.fn((signal?: AbortSignal) =>
      new Promise<{ records: ProjectMemoryRecord[] }>((resolve) => {
        gets.push({ signal: signal!, resolve });
      }),
    );
    let rejectDelete!: (error: unknown) => void;
    const retire = vi.fn(
      () => new Promise<ProjectMemoryRetireResponse>((_resolve, reject) => { rejectDelete = reject; }),
    );
    let notify: () => void = () => {};
    await mount({ list, retire, subscribeChanged: (listener) => { notify = listener; return () => {}; } });

    await act(async () => gets[0]!.resolve({ records: server }));
    await flush();

    server.push(MEMORY[2]!);
    await act(async () => notify());
    await flush();
    const fencedGet = gets[1]!;

    await act(async () => buttons(t("knowledge-projectmemory.retire"))[0]!.click());
    await act(async () => buttons(t("knowledge-projectmemory.retire")).at(-1)!.click());
    expect(fencedGet.signal.aborted).toBe(true);
    server.push(MEMORY[3]!);
    await act(async () => notify());
    await flush();

    await act(async () => rejectDelete(new Error("Synthetic failure")));
    await flush();
    expect(dialog()).toBeTruthy();
    expect(document.body.textContent).toContain(
      t("knowledge-projectmemory.retire_failed", { error: "Synthetic failure" }),
    );
    expect(host.textContent).toContain(MEMORY[0]!.text);

    // The post-settle catch-up read updates only the list; the open error dialog survives it.
    expect(gets.length).toBeGreaterThan(2);
    const catchUp = gets[gets.length - 1]!;
    await act(async () => catchUp.resolve({ records: server }));
    await flush();
    expect(host.textContent).toContain(MEMORY[2]!.text);
    expect(host.textContent).toContain(MEMORY[3]!.text);
    expect(host.textContent).toContain(MEMORY[0]!.text);
    expect(dialog()).toBeTruthy();
    expect(document.body.textContent).toContain(
      t("knowledge-projectmemory.retire_failed", { error: "Synthetic failure" }),
    );

    // The fenced pre-DELETE GET answers late with an extra ghost record; it must not paint it or clear the error.
    await act(async () => fencedGet.resolve({ records: [MEMORY[0]!, MEMORY[1]!, MEMORY[4]!] }));
    await flush();
    expect(host.textContent).not.toContain(MEMORY[4]!.text);
    expect(dialog()).toBeTruthy();
    expect(document.body.textContent).toContain(
      t("knowledge-projectmemory.retire_failed", { error: "Synthetic failure" }),
    );
  });

  it("refreshes when the subscribed project memory change event fires", async () => {
    let current = MEMORY.slice(0, 1);
    const list = vi.fn(async () => ({ records: current }));
    let notify: () => void = () => {};
    await mount({ list, retire: vi.fn(), subscribeChanged: (listener) => { notify = listener; return () => {}; } });
    expect(list).toHaveBeenCalledTimes(1);
    current = MEMORY.slice(0, 2);
    await act(async () => notify());
    await flush();
    expect(list).toHaveBeenCalledTimes(2);
    expect(host.textContent).toContain("Never fetch the personal fork.");
  });

  it("default subscription accepts only this project's kb.changed memory frames", () => {
    const deps = projectMemoryDeps("proj", { token: "t", tokenOwner: "o", headers: {} });
    const listener = vi.fn();
    const off = deps.subscribeChanged!(listener);
    const frame = (message: Record<string, unknown>) =>
      hub.listeners.get("kb.changed")!.forEach((l) => l(message));

    frame({ type: "kb.changed", kind: "projects", id: "proj", what: "memory" });
    expect(listener).toHaveBeenCalledTimes(1);
    frame({ type: "kb.changed", kind: "projects", id: "other", what: "memory" });
    frame({ type: "kb.changed", kind: "topics", id: "proj", what: "memory" });
    frame({ type: "kb.changed", kind: "project", id: "proj", what: "memory" });
    frame({ type: "kb.changed", kind: "projects", id: "proj", what: "facts" });
    expect(listener).toHaveBeenCalledTimes(1);

    // Canonical slug matches even when the route id was an alias.
    const depsAlias = projectMemoryDeps("alias-name", { token: "t", tokenOwner: "o", headers: {} }, {
      canonicalId: () => "proj",
    });
    const aliasListener = vi.fn();
    depsAlias.subscribeChanged!(aliasListener);
    frame({ type: "kb.changed", kind: "projects", id: "proj", what: "memory" });
    expect(aliasListener).toHaveBeenCalledTimes(1);
    off();
  });

  // -----------------------------------------------------------------------------------------------------------
  // Bounded seeded model-based verification of the list/retire fence (REVIEW.md "New-FSM anti-rot"). The harness
  // drives the real ProjectMemory with deferred list/retire requests and an independent server-truth reference
  // model. Every step performs one legal interleaving (external write + kb.changed, arbitrary GET/DELETE settle
  // order, abort/cancel) and checks the fence invariants; a final drain proves zero missing/ghost records.
  // -----------------------------------------------------------------------------------------------------------
  type ModelDeleteStatus = "inflight" | "success" | "failure" | "canceled";

  interface ModelGet {
    seq: number;
    signal: AbortSignal;
    snapshot: ProjectMemoryRecord[];
    resolve: (value: { records: ProjectMemoryRecord[] }) => void;
    reject: (error: unknown) => void;
    settled: boolean;
  }

  interface ModelDelete {
    id: string;
    signal: AbortSignal;
    startSnapshot: ProjectMemoryRecord[];
    resolve: (value: ProjectMemoryRetireResponse) => void;
    reject: (error: unknown) => void;
    settled: boolean;
    interrupted: boolean;
    busyEvents: number;
  }

  interface MemoryObserved {
    uiIds: string[];
    dialogOpen: boolean;
    dialogError: string;
  }

  interface MemoryState {
    serverIds: string[];
    activeId: string | null;
    failureId: string | null;
    statuses: Array<[string, ModelDeleteStatus]>;
  }

  type MemoryAction =
    | { kind: "emit_change" }
    | { kind: "external_add"; id: string }
    | { kind: "external_remove"; id: string }
    | { kind: "get_ok"; seq: number }
    | { kind: "get_fail"; seq: number }
    | { kind: "start_retire"; id: string }
    | { kind: "settle_delete_ok"; id: string; early: boolean }
    | { kind: "settle_delete_fail"; id: string }
    | { kind: "cancel_delete"; id: string }
    | { kind: "retry_delete"; id: string }
    | { kind: "close_error_dialog" };

  interface MemoryCoverage {
    steps: number;
    startRetire: number;
    interruptedAtStart: number;
    busyEvents: number;
    deleteOk: number;
    deleteFail: number;
    deleteCancel: number;
    retry: number;
    closeError: number;
    addDuringBusy: number;
    removeDuringBusy: number;
    abortedGetSettled: number;
    outOfOrderGetSettled: number;
    getFail: number;
    earlyResponse: number;
    dirtySettle: number;
    failureDialogRefreshed: number;
  }

  const MODEL_FAIL_MESSAGE = "synthetic model failure";

  function createMemoryFenceHarness(coverage: MemoryCoverage) {
    const host = document.createElement("div");
    document.body.appendChild(host);
    const root = createRoot(host);
    const initial: ProjectMemoryRecord[] = [
      { id: "m-1", type: "decision", text: "Seeded decision one.", recorded_at: WHEN },
      { id: "m-2", type: "pitfall", text: "Seeded pitfall two.", recorded_at: WHEN },
      { id: "m-3", type: "outcome", text: "Seeded outcome three.", recorded_at: WHEN },
    ];
    const cloneRecords = (records: ProjectMemoryRecord[]) => records.map((record) => ({ ...record }));
    let server = cloneRecords(initial);
    const known = new Map(initial.map((record) => [record.id, { ...record }]));
    const gets: ModelGet[] = [];
    let live: ModelDelete | null = null;
    let failureId: string | null = null;
    const statusById = new Map<string, ModelDeleteStatus>();
    let nextNote = 0;
    let notify: () => void = () => {};
    let lastGetCheck: { aborted: boolean; before: string[] } | null = null;
    let lastSettle: { dirty: boolean; getsBefore: number } | null = null;

    const retireLabel = () => t("knowledge-projectmemory.retire");

    const list = vi.fn((signal?: AbortSignal) =>
      new Promise<{ records: ProjectMemoryRecord[] }>((resolve, reject) => {
        gets.push({
          seq: gets.length + 1,
          signal: signal!,
          snapshot: cloneRecords(server),
          resolve,
          reject,
          settled: false,
        });
      }),
    );
    const retire = vi.fn((id: string, _reason: string, signal?: AbortSignal) =>
      new Promise<ProjectMemoryRetireResponse>((resolve, reject) => {
        // The component tracks only the latest list controller: the start fence aborted it just before retire().
        // Older handles can stay unsettled while already sequence-invalidated, so count only a pending latest read.
        const interrupted = gets.length > 0 && !gets[gets.length - 1]!.settled;
        live = {
          id,
          signal: signal!,
          startSnapshot: cloneRecords(server),
          resolve,
          reject,
          settled: false,
          interrupted,
          busyEvents: 0,
        };
        statusById.set(id, "inflight");
      }),
    );
    const deps: ProjectMemoryDeps = {
      list,
      retire,
      subscribeChanged: (listener) => {
        notify = listener;
        return () => {
          notify = () => {};
        };
      },
    };

    const emit = () => {
      if (live && !live.settled) {
        live.busyEvents += 1;
        coverage.busyEvents++;
      }
      notify();
    };

    const uiIds = (): string[] => {
      const listEl = host.querySelector("ul");
      if (!listEl) return [];
      const ids: string[] = [];
      for (const li of listEl.querySelectorAll("li")) {
        const text = li.textContent ?? "";
        const match = [...known.keys()].find((id) => text.includes(known.get(id)!.text));
        if (match) ids.push(match);
      }
      return ids;
    };

    const dialogError = (): string => dialog()?.querySelector('[role="alert"]')?.textContent ?? "";

    const observed = (): MemoryObserved => ({
      uiIds: uiIds(),
      dialogOpen: !!dialog(),
      dialogError: dialogError(),
    });

    const snapshot = (): MemoryState => ({
      serverIds: server.map((record) => record.id),
      activeId: live?.id ?? null,
      failureId,
      statuses: [...statusById.entries()],
    });

    async function settleGet(get: ModelGet, mode: "ok" | "fail") {
      if (get.settled) return;
      if (gets.some((other) => !other.settled && other.seq !== get.seq)) coverage.outOfOrderGetSettled++;
      const before = uiIds();
      get.settled = true;
      if (mode === "fail") {
        coverage.getFail++;
        await act(async () => get.reject(new ApiError(500, "model get failure", {})));
      } else {
        await act(async () => get.resolve({ records: cloneRecords(get.snapshot) }));
      }
      await flush();
      lastGetCheck = { aborted: get.signal.aborted, before };
      if (get.signal.aborted) coverage.abortedGetSettled++;
      else if (failureId) coverage.failureDialogRefreshed++;
    }

    function rowButton(id: string): HTMLButtonElement | undefined {
      const record = known.get(id);
      if (!record) return undefined;
      const li = [...host.querySelectorAll("li")].find((el) => (el.textContent ?? "").includes(record.text));
      return li
        ? [...li.querySelectorAll<HTMLButtonElement>("button")].find((button) => button.textContent?.trim() === retireLabel())
        : undefined;
    }

    async function clickDialogConfirm() {
      const confirm = buttons(retireLabel()).at(-1);
      if (!confirm) throw new Error("model: retire confirm button missing");
      await act(async () => confirm.click());
      await flush();
    }

    async function clickDialogCancel() {
      const cancel = [...(dialog()?.querySelectorAll<HTMLButtonElement>("button") ?? [])].find(
        (button) => button.textContent?.trim() === t("common.cancel"),
      );
      if (!cancel) throw new Error("model: dialog cancel button missing");
      await act(async () => cancel.click());
      await flush();
    }

    async function startRetire(id: string) {
      const row = rowButton(id);
      if (!row) throw new Error(`model: retire row for ${id} missing`);
      await act(async () => row.click());
      await flush();
      await clickDialogConfirm();
      if (!live) throw new Error(`model: DELETE for ${id} did not start`);
      coverage.startRetire++;
      if (live.interrupted) coverage.interruptedAtStart++;
    }

    async function settleDeleteOk(action: Extract<MemoryAction, { kind: "settle_delete_ok" }>) {
      const deleteCall = live;
      if (!deleteCall || deleteCall.id !== action.id) return;
      const dirty = deleteCall.interrupted || deleteCall.busyEvents > 0;
      const getsBefore = gets.length;
      server = server.filter((record) => record.id !== deleteCall.id);
      deleteCall.settled = true;
      live = null;
      statusById.set(deleteCall.id, "success");
      coverage.deleteOk++;
      if (action.early) coverage.earlyResponse++;
      const payload = action.early
        ? deleteCall.startSnapshot.filter((record) => record.id !== deleteCall.id)
        : server;
      await act(async () => deleteCall.resolve(retireResult(cloneRecords(payload))));
      await flush();
      lastSettle = { dirty, getsBefore };
      if (dirty) coverage.dirtySettle++;
    }

    async function settleDeleteFail(action: Extract<MemoryAction, { kind: "settle_delete_fail" }>) {
      const deleteCall = live;
      if (!deleteCall || deleteCall.id !== action.id) return;
      const dirty = deleteCall.interrupted || deleteCall.busyEvents > 0;
      const getsBefore = gets.length;
      deleteCall.settled = true;
      live = null;
      failureId = deleteCall.id;
      statusById.set(deleteCall.id, "failure");
      coverage.deleteFail++;
      await act(async () => deleteCall.reject(new Error(MODEL_FAIL_MESSAGE)));
      await flush();
      lastSettle = { dirty, getsBefore };
      if (dirty) coverage.dirtySettle++;
    }

    async function cancelDelete(action: Extract<MemoryAction, { kind: "cancel_delete" }>) {
      const deleteCall = live;
      if (!deleteCall || deleteCall.id !== action.id) return;
      const dirty = deleteCall.interrupted || deleteCall.busyEvents > 0;
      const getsBefore = gets.length;
      deleteCall.settled = true;
      live = null;
      failureId = null;
      statusById.set(deleteCall.id, "canceled");
      coverage.deleteCancel++;
      // The UI disables cancel while busy; rejecting with AbortError exercises the same abort branch an unmount or
      // request teardown takes, without reaching past the busy guard.
      await act(async () => deleteCall.reject(new DOMException("The operation was aborted.", "AbortError")));
      await flush();
      lastSettle = { dirty, getsBefore };
      if (dirty) coverage.dirtySettle++;
    }

    const model: AsyncMbtModel<MemoryState, MemoryAction, MemoryObserved> = {
      name: "ProjectMemoryRetireFence",
      initial: async () => {
        await act(async () => root.render(<ProjectMemory deps={deps} current={() => true} />));
        await flush();
        await settleGet(gets[0]!, "ok");
        return snapshot();
      },
      actions() {
        const choices: MemoryAction[] = [];
        const pendingGets = gets.filter((get) => !get.settled);
        const removable = server.filter((record) => record.id !== live?.id && record.id !== failureId);
        if (live) {
          choices.push({ kind: "settle_delete_ok", id: live.id, early: true });
          choices.push({ kind: "settle_delete_ok", id: live.id, early: false });
          choices.push({ kind: "settle_delete_fail", id: live.id });
          choices.push({ kind: "cancel_delete", id: live.id });
          choices.push({ kind: "emit_change" });
          choices.push({ kind: "external_add", id: `x-${nextNote++}` });
          for (const id of removable.map((record) => record.id)) {
            choices.push({ kind: "external_remove", id });
          }
          for (const get of pendingGets) {
            choices.push({ kind: "get_ok", seq: get.seq });
            choices.push({ kind: "get_fail", seq: get.seq });
          }
        } else if (failureId) {
          choices.push({ kind: "retry_delete", id: failureId });
          choices.push({ kind: "close_error_dialog" });
          choices.push({ kind: "emit_change" });
          choices.push({ kind: "external_add", id: `x-${nextNote++}` });
          for (const id of removable.map((record) => record.id)) {
            choices.push({ kind: "external_remove", id });
          }
          for (const get of pendingGets) {
            choices.push({ kind: "get_ok", seq: get.seq });
            choices.push({ kind: "get_fail", seq: get.seq });
          }
        } else {
          choices.push({ kind: "emit_change" });
          choices.push({ kind: "external_add", id: `x-${nextNote++}` });
          for (const id of removable.map((record) => record.id)) {
            choices.push({ kind: "external_remove", id });
          }
          // A user can only retire a row currently painted; when a catch-up GET is still in flight the UI may lag the
          // server truth, so choose from the observed list rather than the reference model.
          for (const id of uiIds()) choices.push({ kind: "start_retire", id });
          for (const get of pendingGets) {
            choices.push({ kind: "get_ok", seq: get.seq });
            choices.push({ kind: "get_fail", seq: get.seq });
          }
        }
        return choices;
      },
      async step(_stateBefore, action) {
        lastGetCheck = null;
        lastSettle = null;
        coverage.steps++;
        switch (action.kind) {
          case "emit_change":
            await act(async () => emit());
            await flush();
            break;
          case "external_add": {
            const record: ProjectMemoryRecord = {
              id: action.id,
              type: "outcome",
              text: `Seeded external note ${action.id}.`,
              recorded_at: WHEN,
            };
            server.push({ ...record });
            known.set(record.id, { ...record });
            await act(async () => emit());
            await flush();
            if (live) coverage.addDuringBusy++;
            break;
          }
          case "external_remove":
            server = server.filter((record) => record.id !== action.id);
            await act(async () => emit());
            await flush();
            if (live) coverage.removeDuringBusy++;
            break;
          case "get_ok":
            await settleGet(gets.find((get) => get.seq === action.seq)!, "ok");
            break;
          case "get_fail":
            await settleGet(gets.find((get) => get.seq === action.seq)!, "fail");
            break;
          case "start_retire":
            await startRetire(action.id);
            break;
          case "settle_delete_ok":
            await settleDeleteOk(action);
            break;
          case "settle_delete_fail":
            await settleDeleteFail(action);
            break;
          case "cancel_delete":
            await cancelDelete(action);
            break;
          case "retry_delete":
            await clickDialogConfirm();
            if (live) {
              failureId = null;
              statusById.set(live.id, "inflight");
              coverage.retry++;
            }
            break;
          case "close_error_dialog":
            await clickDialogCancel();
            failureId = null;
            coverage.closeError++;
            break;
        }
        return { state: snapshot(), observed: observed() };
      },
      invariants({ observed: current }) {
        const problems: string[] = [];
        for (const [id, status] of statusById) {
          const present = current.uiIds.includes(id);
          if ((status === "inflight" || status === "success") && present) {
            problems.push(`retired record ${id} visible after ${status}`);
          }
          // A failed/canceled retire rolls the row back while the hub still holds it. A later external delete can
          // remove that same row legitimately, after which a fresh read dropping it is the required convergence.
          const stillOnServer = server.some((record) => record.id === id);
          if ((status === "failure" || status === "canceled") && stillOnServer && !present) {
            problems.push(`rolled-back record ${id} missing despite still being on the server`);
          }
        }
        if (failureId) {
          if (!current.dialogOpen) problems.push(`failure dialog for ${failureId} disappeared`);
          if (!current.dialogError.includes(MODEL_FAIL_MESSAGE)) {
            problems.push(`failure error text for ${failureId} was swallowed by a refresh`);
          }
        } else if (live && !current.dialogOpen) {
          problems.push("busy retire dialog disappeared before settle");
        } else if (!live && !failureId && current.dialogOpen) {
          problems.push("dialog stayed open with no active or failed retirement");
        }
        if (lastGetCheck?.aborted && current.uiIds.join("|") !== lastGetCheck.before.join("|")) {
          problems.push("an aborted pre-DELETE GET repainted the list");
        }
        const settle = lastSettle;
        if (settle?.dirty) {
          const fresh = gets.filter((get) => get.seq > settle.getsBefore);
          if (fresh.length === 0) problems.push("fenced/suppressed settle did not queue a catch-up GET");
          else if (fresh.some((get) => get.signal.aborted)) problems.push("the catch-up GET was aborted");
        }
        return problems;
      },
    };

    async function drainAndConverge(seed: number) {
      if (live) await settleDeleteOk({ kind: "settle_delete_ok", id: live.id, early: false });
      for (const get of [...gets]) {
        if (!get.settled) await settleGet(get, "ok");
      }
      await flush();
      // One final idle frame forces a fresh read even when no write was queued; it must not dismiss an open error.
      await act(async () => emit());
      await flush();
      const finalGet = gets[gets.length - 1];
      if (finalGet && !finalGet.settled) {
        finalGet.settled = true;
        await act(async () => finalGet.resolve({ records: cloneRecords(server) }));
        await flush();
      }
      for (const get of gets) {
        if (!get.settled) await settleGet(get, "ok");
      }
      await flush();
      const uiIdsNow = uiIds();
      const truthIds = server.map((record) => record.id);
      if (uiIdsNow.join("|") !== truthIds.join("|")) {
        throw new Error(`seed ${seed}: UI ${JSON.stringify(uiIdsNow)} != server truth ${JSON.stringify(truthIds)}`);
      }
      if (failureId) {
        if (!dialog()) throw new Error(`seed ${seed}: failure dialog disappeared during final refresh`);
        if (!dialogError().includes(MODEL_FAIL_MESSAGE)) {
          throw new Error(`seed ${seed}: failure error swallowed during final refresh`);
        }
        coverage.failureDialogRefreshed++;
      }
    }

    function cleanup() {
      act(() => root.unmount());
      host.remove();
    }

    return { model, drainAndConverge, cleanup };
  }

  it("converges across bounded seeded interleavings of reads, writes and retirement", async () => {
    const SEED_COUNT = 40;
    const STEPS_PER_SEED = 24;
    const coverage: MemoryCoverage = {
      steps: 0,
      startRetire: 0,
      interruptedAtStart: 0,
      busyEvents: 0,
      deleteOk: 0,
      deleteFail: 0,
      deleteCancel: 0,
      retry: 0,
      closeError: 0,
      addDuringBusy: 0,
      removeDuringBusy: 0,
      abortedGetSettled: 0,
      outOfOrderGetSettled: 0,
      getFail: 0,
      earlyResponse: 0,
      dirtySettle: 0,
      failureDialogRefreshed: 0,
    };

    for (let seed = 1; seed <= SEED_COUNT; seed++) {
      const harness = createMemoryFenceHarness(coverage);
      try {
        const result = await runMbtAsync(harness.model, seed, { steps: STEPS_PER_SEED });
        if (!result.ok) {
          const violation = result.violation!;
          const trace = result.steps.map((step) => JSON.stringify(step.action)).join("\n");
          expect.fail(
            `seed ${seed} step ${violation.stepIndex} (${JSON.stringify(violation.action)}): `
            + `${violation.invariant}\nobserved=${JSON.stringify(violation.observed)}\nTRACE:\n${trace}`,
          );
        }
        await harness.drainAndConverge(seed);
      } finally {
        harness.cleanup();
      }
    }

    // Non-vacuity: every fence edge and settle order must have been exercised across the fixed seed set.
    expect(coverage.steps).toBeGreaterThanOrEqual(SEED_COUNT * STEPS_PER_SEED);
    expect(coverage.startRetire).toBeGreaterThan(SEED_COUNT);
    expect(coverage.interruptedAtStart).toBeGreaterThan(10);
    expect(coverage.busyEvents).toBeGreaterThan(10);
    expect(coverage.deleteOk).toBeGreaterThan(10);
    expect(coverage.deleteFail).toBeGreaterThan(5);
    expect(coverage.deleteCancel).toBeGreaterThan(5);
    expect(coverage.addDuringBusy).toBeGreaterThan(5);
    expect(coverage.removeDuringBusy).toBeGreaterThan(5);
    expect(coverage.abortedGetSettled).toBeGreaterThan(10);
    expect(coverage.outOfOrderGetSettled).toBeGreaterThan(5);
    expect(coverage.getFail).toBeGreaterThan(5);
    expect(coverage.earlyResponse).toBeGreaterThan(5);
    expect(coverage.dirtySettle).toBeGreaterThan(10);
    expect(coverage.failureDialogRefreshed).toBeGreaterThan(5);
  }, 300_000);
});
