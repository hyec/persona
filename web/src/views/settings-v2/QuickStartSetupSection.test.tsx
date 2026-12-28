// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { initI18n } from "../../i18n";
import enQuickStart from "../../i18n/locales/en/settings-quickstart.json";
import jaQuickStart from "../../i18n/locales/ja/settings-quickstart.json";
import zhQuickStart from "../../i18n/locales/zh-Hans/settings-quickstart.json";
import { setToken } from "../../lib/api";
import { chooseManager, MANAGER_HEADER, resetManagerChoice, setRosterDefault } from "../../lib/manager-choice";
import { QuickStartSetupSection } from "./QuickStartSetupSection";
import type { CapabilityMatrix, OnboardingReply, OnboardPresetCatalog, OnboardPresetDiff } from "./quick-start-api";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: Root;

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
const flush = async (n = 8) => {
  for (let i = 0; i < n; i++) await act(async () => { await Promise.resolve(); });
};
const headerOf = (init: RequestInit | undefined, name: string) => new Headers(init?.headers).get(name);

const CATALOG: OnboardPresetCatalog = {
  presets: [
    { id: "daily", settings: [{ key: "assistant.task_workspace_preference", value: { kind: "text", text: "prefer-existing" } }, { key: "assistant.auto_supervision_mode", value: { kind: "text", text: "outcomes" } }, { key: "assistant.autopull_idle_directions", value: { kind: "boolean" } }] },
    { id: "development", settings: [{ key: "assistant.task_workspace_preference", value: { kind: "text", text: "prefer-new" } }] },
    { id: "multi_machine", settings: [{ key: "assistant.auto_supervision_mode", value: { kind: "text", text: "all" } }] },
    { id: "read_only", settings: [{ key: "assistant.readonly_mode", value: { kind: "text", text: "sandbox" } }, { key: "assistant.auto_supervision_mode", value: { kind: "text", text: "off" } }, { key: "assistant.autopull_idle_directions", value: { kind: "boolean" } }] },
  ],
};

const MATRIX_MIXED: CapabilityMatrix = {
  version: 1, state: "blocked",
  capabilities: [
    { id: "model", state: "ok" },
    { id: "launcher", state: "blocked", code: "no_launcher", next: "install_launcher" },
    { id: "hub", state: "degraded", code: "hub_offline", next: "reconnect_hub", queued: true },
    { id: "push", state: "ok" },
    { id: "channel", state: "degraded", code: "no_channel", next: "connect_channel" },
  ],
};

const onboardingReply = (
  status: OnboardingReply["state"]["status"],
  nextStep?: OnboardingReply["state"]["next_step_id"],
  overrides: Partial<Record<"computer" | "claude" | "model" | "first_message", "pending" | "completed" | "skipped">> = {},
  enabled = true,
  ownerId = "assistant-a",
): OnboardingReply => ({
  duplicate: false,
  state: {
    version: 1, enabled, owner_id: ownerId, status, ...(nextStep ? { next_step_id: nextStep } : {}),
    steps: (["computer", "claude", "model", "first_message"] as const).map((id) => ({ id, status: overrides[id] ?? "pending" })),
    receipts: status === "not_started" ? [] : [{ id: "step-1", device_id: "user-a", action: "start", created_at: "2026-01-01T00:00:00Z" }],
  },
});

beforeEach(async () => {
  localStorage.clear(); resetManagerChoice(); setRosterDefault("assistant-a"); setToken("s1", "s1");
  await initI18n("en");
  host = document.createElement("div"); document.body.append(host); root = createRoot(host);
});

afterEach(async () => {
  act(() => root.unmount()); host.remove(); resetManagerChoice(); setToken(""); localStorage.clear();
  vi.restoreAllMocks(); vi.unstubAllGlobals(); await initI18n("zh-Hans");
});

describe("QuickStartSetupSection", () => {
  it("hides quietly on legacy 404 hubs and when all opt-in switches are off", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => json({ error: "not found" }, 404)));
    await act(async () => root.render(<QuickStartSetupSection manager="assistant-a" onIntegrations={() => {}} />));
    await flush();
    expect(host.innerHTML).toBe("");

    act(() => root.unmount());
    root = createRoot(host);
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const p = new URL(String(input), "http://localhost").pathname;
      if (p.endsWith("/onboard-presets")) return json({ error: "unavailable" }, 503);
      if (p.endsWith("/capability-matrix")) return json({ error: "not found" }, 404);
      return p.endsWith("/onboarding") ? json(onboardingReply("not_started", undefined, {}, false)) : json({}, 404);
    }));
    await act(async () => root.render(<QuickStartSetupSection manager="assistant-a" onIntegrations={() => {}} />));
    await flush();
    expect(host.innerHTML).toBe("");
  });

  it("shows a first-load preset error with retry when it is the only available slice", async () => {
    let failPresets = true;
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const p = new URL(String(input), "http://localhost").pathname;
      if (p.endsWith("/onboard-presets")) return failPresets ? json({ error: "s1" }, 500) : json(CATALOG);
      return json({ error: "s2" }, 404);
    }));

    await act(async () => root.render(<QuickStartSetupSection manager="assistant-a" onIntegrations={() => {}} />));
    await flush();
    expect(host.querySelector('[data-quickstart-section="active"]')).not.toBeNull();
    expect(host.querySelector("[data-presets-error]")).not.toBeNull();

    failPresets = false;
    await act(async () => host.querySelector<HTMLButtonElement>("[data-presets-error] button")!.click());
    await flush();
    expect(host.querySelector("[data-presets-error]")).toBeNull();
    expect(host.querySelectorAll("[data-preset-card]")).toHaveLength(4);
  });

  it("keeps the only ready matrix visible with retry after a refresh error", async () => {
    let failMatrix = false;
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const p = new URL(String(input), "http://localhost").pathname;
      if (p.endsWith("/capability-matrix")) return failMatrix ? json({ error: "s1" }, 500) : json(MATRIX_MIXED);
      return json({ error: "s2" }, 404);
    }));

    await act(async () => root.render(<QuickStartSetupSection manager="assistant-a" onIntegrations={() => {}} />));
    await flush();
    expect(host.querySelector('[data-matrix-overall="blocked"]')).not.toBeNull();

    failMatrix = true;
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="quickstart-refresh"]')!.click());
    await flush();
    expect(host.querySelector('[data-quickstart-section="active"]')).not.toBeNull();
    expect(host.querySelector("[data-matrix-error]")).not.toBeNull();

    failMatrix = false;
    await act(async () => host.querySelector<HTMLButtonElement>("[data-matrix-error] button")!.click());
    await flush();
    expect(host.querySelector("[data-matrix-error]")).toBeNull();
    expect(host.querySelector('[data-matrix-overall="blocked"]')).not.toBeNull();
  });

  it("renders honest read-only state on 403 answer-only access", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => json({ error: "answer only" }, 403)));
    await act(async () => root.render(<QuickStartSetupSection manager="assistant-a" onIntegrations={() => {}} />));
    await flush();
    expect(host.querySelector('[data-quickstart-readonly="true"]')?.textContent).toBe("Read-only");
    expect(host.querySelector("[data-preset-card]")).toBeNull();
    expect(host.querySelector('[data-testid="onboarding-start"]')).toBeNull();
  });

  it("previews diff, rolls back apply errors, confirms apply with reversible undo, and handles 403 apply", async () => {
    let failApply = true;
    let forbidApply = false;
    const calls: { path: string; body?: unknown }[] = [];
    const readOnlyChanges = [
      { key: "assistant.readonly_mode", before: { kind: "text", text: "prompt" }, after: { kind: "text", text: "sandbox" } },
      { key: "assistant.autopull_idle_directions", before: { kind: "boolean", boolean: true }, after: { kind: "boolean" } },
    ];
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const p = new URL(String(input), "http://localhost").pathname;
      const body = typeof init?.body === "string" ? JSON.parse(init.body) : undefined;
      calls.push({ path: p, body });
      if (p.endsWith("/assistant")) return json({ manager: "assistant-a" });
      if (p.endsWith("/onboard-presets")) return json(CATALOG);
      if (p.endsWith("/capability-matrix")) return json({}, 404);
      if (p.endsWith("/onboarding")) return json(onboardingReply("not_started", undefined, {}, false));
      if (p.endsWith("/onboard-presets/preview")) {
        return json(body?.preset === "daily" ? { preset: CATALOG.presets[0], changes: [] } : { preset: CATALOG.presets[3], changes: readOnlyChanges });
      }
      if (p.endsWith("/onboard-presets/apply")) {
        if (forbidApply) return json({ error: "paired device required" }, 403);
        if (failApply) return json({ error: "write failed" }, 500);
        return json({ applied: true, preview: { preset: CATALOG.presets[3], changes: readOnlyChanges } });
      }
      return json({}, 404);
    }));

    await act(async () => root.render(<QuickStartSetupSection manager="assistant-a" onIntegrations={() => {}} />));
    await flush();
    expect(host.querySelectorAll("[data-preset-card]")).toHaveLength(4);

    // Zero-diff preview shows already-matches state without apply button.
    await act(async () => host.querySelector<HTMLButtonElement>('[data-preset-card="daily"]')!.click());
    await flush();
    expect(host.querySelector('[data-preview-count="0"]')?.textContent).toBe("Already matches");
    expect(host.querySelector('[data-testid="preset-apply-confirm"]')).toBeNull();

    // Preview read_only decodes Go omitempty boolean false -> "Off".
    await act(async () => host.querySelector<HTMLButtonElement>('[data-preset-card="read_only"]')!.click());
    await flush();
    const boolRow = host.querySelector('[data-preview-diff="assistant.autopull_idle_directions"]');
    expect(boolRow?.textContent).toContain("On");
    expect(boolRow?.textContent).toContain("Off");

    // Failed apply rolls back cleanly: stays on preview, no applied banner, shows alert.
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="preset-apply-confirm"]')!.click());
    await flush();
    expect(host.querySelector("[data-preset-apply-error]")?.textContent).toContain("Could not apply preset");
    expect(host.querySelector("[data-preset-applied]")).toBeNull();

    // Successful apply closes preview, shows applied banner + reversible Undo.
    failApply = false;
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="preset-apply-confirm"]')!.click());
    await flush();
    expect(host.querySelector('[data-preset-applied="read_only"]')).not.toBeNull();
    expect(host.querySelector("[data-preset-preview]")).toBeNull();
    // A failed undo keeps the applied banner and exposes the error beside a working retry.
    failApply = true;
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="preset-undo"]')!.click());
    await flush();
    expect(host.querySelector("[data-preset-apply-error]")).not.toBeNull();
    expect(host.querySelector('[data-preset-applied="read_only"]')).not.toBeNull();

    // Retrying undo restores the previous settings.
    failApply = false;
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="preset-undo"]')!.click());
    await flush();
    expect(calls.filter((c) => c.path.endsWith("/onboard-presets/apply")).at(-1)?.body).toEqual({
      preset: "read_only",
      changes: [
        { key: "assistant.readonly_mode", value: { kind: "text", text: "prompt" } },
        { key: "assistant.autopull_idle_directions", value: { kind: "boolean", boolean: true } },
      ],
    });
    expect(host.querySelector("[data-preset-applied]")).toBeNull();

    // 403 on apply transitions cleanly to read-only notice.
    forbidApply = true;
    await act(async () => host.querySelector<HTMLButtonElement>('[data-preset-card="read_only"]')!.click());
    await flush();
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="preset-apply-confirm"]')!.click());
    await flush();
    expect(host.querySelector('[data-preset-apply-readonly="true"]')).not.toBeNull();
    expect(host.querySelector('[data-testid="preset-apply-confirm"]')).toBeNull();
  });

  it("renders capability matrix states and never displays 0% for unknown or error states", async () => {
    const onIntegrations = vi.fn();
    let matrixFails = false;
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const p = new URL(String(input), "http://localhost").pathname;
      if (p.endsWith("/onboard-presets")) return json(CATALOG);
      if (p.endsWith("/capability-matrix")) return matrixFails ? json({ error: "temporary" }, 500) : json(MATRIX_MIXED);
      return p.endsWith("/onboarding") ? json(onboardingReply("not_started", undefined, {}, false)) : json({}, 404);
    }));

    await act(async () => root.render(<QuickStartSetupSection manager="assistant-a" onIntegrations={onIntegrations} />));
    await flush();
    expect(host.querySelector('[data-matrix-overall="blocked"]')?.textContent).toBe("Setup needed");
    expect(host.querySelector('[data-capability-row="model"]')?.getAttribute("data-capability-state")).toBe("ok");
    expect(host.querySelector('[data-capability-row="hub"] [data-capability-queued="true"]')?.textContent).toBe("Work queued");
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="capability-action-channel"]')!.click());
    expect(onIntegrations).toHaveBeenCalledTimes(1);
    expect(host.textContent).not.toContain("0%");

    matrixFails = true;
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="quickstart-refresh"]')!.click());
    await flush();
    expect(host.querySelector('[data-matrix-overall="unknown"]')?.textContent).toBe("Not checked");
    expect(host.querySelector("[data-matrix-error]")).not.toBeNull();
    expect(host.textContent).not.toContain("0%");
  });

  it("runs onboarding start/complete/skip, resumes on remount, reconciles 409 conflicts, and retries with same receipt", async () => {
    let current = onboardingReply("not_started");
    let failCompleteOnce = true;
    let conflictOnSkip = false;
    let failOnboardingReadOnce = false;
    const receipts: string[] = [];
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const p = new URL(String(input), "http://localhost").pathname;
      const body = typeof init?.body === "string" ? JSON.parse(init.body) : undefined;
      if (p.endsWith("/onboard-presets")) return json({}, 503);
      if (p.endsWith("/capability-matrix")) return json({}, 404);
      if (p.endsWith("/onboarding")) {
        if (failOnboardingReadOnce) { failOnboardingReadOnce = false; return json({ error: "read failed" }, 500); }
        return json(current);
      }
      if (p.endsWith("/onboarding/start")) {
        expect(body.device_id && body.receipt_id).toBeTruthy();
        return json((current = onboardingReply("in_progress", "computer")));
      }
      if (p.endsWith("/onboarding/complete")) {
        receipts.push(body.receipt_id);
        if (failCompleteOnce) { failCompleteOnce = false; return json({ error: "transient" }, 500); }
        return json((current = onboardingReply("in_progress", "claude", { computer: "completed" })));
      }
      if (p.endsWith("/onboarding/skip")) {
        if (conflictOnSkip) {
          conflictOnSkip = false;
          current = current.state.next_step_id === "model"
            ? onboardingReply("in_progress", "first_message", { computer: "completed", claude: "completed", model: "completed" })
            : onboardingReply("in_progress", "model", { computer: "completed", claude: "completed" });
          return json({ error: "already settled" }, 409);
        }
        return json((current = onboardingReply("in_progress", "first_message", { computer: "completed", claude: "completed", model: "skipped" })));
      }
      return json({}, 404);
    }));

    await act(async () => root.render(<QuickStartSetupSection manager="assistant-a" onIntegrations={() => {}} />));
    await flush();
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="onboarding-start"]')!.click());
    await flush();
    expect(host.querySelector('[data-onboarding-step="computer"]')?.getAttribute("aria-current")).toBe("step");

    // Failed complete rolls back busy state and retries with the identical receipt_id.
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="onboarding-complete-computer"]')!.click());
    await flush();
    expect(host.querySelector("[data-onboarding-error]")).not.toBeNull();
    expect(host.querySelector('[data-onboarding-step="computer"]')?.getAttribute("data-step-status")).toBe("pending");
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="onboarding-complete-computer"]')!.click());
    await flush();
    expect(receipts).toHaveLength(2);
    expect(receipts[0]).toBe(receipts[1]);
    expect(host.querySelector('[data-onboarding-step="claude"]')?.getAttribute("aria-current")).toBe("step");

    // Cross-device remount automatically resumes at saved step with resumed copy.
    act(() => root.unmount());
    root = createRoot(host);
    await act(async () => root.render(<QuickStartSetupSection manager="assistant-a" onIntegrations={() => {}} />));
    await flush();
    expect(host.textContent).toContain("Resumed automatically");
    expect(host.querySelector('[data-onboarding-step="claude"]')?.getAttribute("aria-current")).toBe("step");

    // 409 conflict refreshes authoritative progress from another device.
    conflictOnSkip = true;
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="onboarding-skip-claude"]')!.click());
    await flush();
    expect(host.querySelector("[data-onboarding-notice]")?.textContent).toContain("another device");
    expect(host.querySelector('[data-onboarding-step="model"]')?.getAttribute("aria-current")).toBe("step");

    // A failed conflict refresh keeps the last confirmed step and never claims it refreshed.
    conflictOnSkip = true;
    failOnboardingReadOnce = true;
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="onboarding-skip-model"]')!.click());
    await flush();
    expect(host.querySelector("[data-onboarding-error]")).not.toBeNull();
    expect(host.querySelector("[data-onboarding-notice]")).toBeNull();
    expect(host.querySelector('[data-onboarding-step="model"]')?.getAttribute("aria-current")).toBe("step");
  });

  it("aborts in-flight requests, clears state on assistant switch, blocks ABA stale commits, and reloads on credential change", async () => {
    const signals: { manager: string; signal?: AbortSignal | null }[] = [];
    const resolvers: (() => void)[] = [];
    let aFetchCount = 0;

    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const p = new URL(String(input), "http://localhost").pathname;
      const mgr = headerOf(init, MANAGER_HEADER) ?? "assistant-a";
      signals.push({ manager: mgr, signal: init?.signal });
      if (p.endsWith("/onboard-presets")) return Promise.resolve(json(CATALOG));
      if (p.endsWith("/capability-matrix")) return Promise.resolve(json({}, 404));
      if (p.endsWith("/onboarding")) {
        if (mgr === "assistant-a") {
          if (++aFetchCount === 1) {
            return new Promise<Response>((resolve) => {
              resolvers.push(() => resolve(json(onboardingReply("in_progress", "computer", {}, true, "assistant-a"))));
            });
          }
          return Promise.resolve(json(onboardingReply("in_progress", "first_message", { computer: "completed", claude: "completed", model: "completed" }, true, "assistant-a")));
        }
        return Promise.resolve(json(onboardingReply("in_progress", "model", { computer: "completed", claude: "completed" }, true, "assistant-b")));
      }
      return Promise.resolve(json({}, 404));
    }));

    await act(async () => root.render(<QuickStartSetupSection onIntegrations={() => {}} />));
    await flush(3);
    await act(async () => { chooseManager("assistant-b"); });
    await flush();
    expect(signals.some((s) => s.manager === "assistant-a" && s.signal?.aborted)).toBe(true);
    expect(host.querySelector('[data-quickstart-manager="assistant-b"]')).not.toBeNull();
    expect(host.querySelector('[data-onboarding-step="model"]')?.getAttribute("aria-current")).toBe("step");

    // ABA: assistant-b -> assistant-a loads fresh gen-3 state; late gen-1 resolve is ignored.
    await act(async () => { chooseManager("assistant-a"); });
    await flush();
    expect(host.querySelector('[data-onboarding-step="first_message"]')?.getAttribute("aria-current")).toBe("step");
    await act(async () => { resolvers.forEach((fn) => fn()); });
    await flush();
    expect(host.querySelector('[data-onboarding-step="first_message"]')?.getAttribute("aria-current")).toBe("step");

    // Credential rotation triggers fresh reload under the new token.
    const beforeCount = signals.length;
    await act(async () => { setToken("s2", "s2"); });
    await flush();
    expect(signals.length).toBeGreaterThan(beforeCount);
  });

  it("keeps preset and onboarding writes independent while both are in flight", async () => {
    let finishApply: (() => void) | undefined;
    let finishStart: (() => void) | undefined;
    let applySignal: AbortSignal | null | undefined;
    const changes = [
      { key: "assistant.autopull_idle_directions", before: { kind: "boolean", boolean: true }, after: { kind: "boolean" } },
    ];
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const p = new URL(String(input), "http://localhost").pathname;
      if (p.endsWith("/assistant")) return Promise.resolve(json({ manager: "assistant-a" }));
      if (p.endsWith("/onboard-presets")) return Promise.resolve(json(CATALOG));
      if (p.endsWith("/capability-matrix")) return Promise.resolve(json({}, 404));
      if (p.endsWith("/onboarding")) return Promise.resolve(json(onboardingReply("not_started")));
      if (p.endsWith("/onboard-presets/preview")) {
        return Promise.resolve(json({ preset: CATALOG.presets[3], changes }));
      }
      if (p.endsWith("/onboard-presets/apply")) {
        applySignal = init?.signal;
        return new Promise<Response>((resolve) => {
          finishApply = () => resolve(json({ applied: true, preview: { preset: CATALOG.presets[3], changes } }));
        });
      }
      if (p.endsWith("/onboarding/start")) {
        return new Promise<Response>((resolve) => {
          finishStart = () => resolve(json(onboardingReply("in_progress", "computer")));
        });
      }
      return Promise.resolve(json({}, 404));
    }));

    await act(async () => root.render(<QuickStartSetupSection manager="assistant-a" onIntegrations={() => {}} />));
    await flush();
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="quickstart-advanced-toggle"]')!.click());
    await flush();
    await act(async () => host.querySelector<HTMLButtonElement>('[data-preset-card="read_only"]')!.click());
    await flush();
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="preset-apply-confirm"]')!.click());
    await flush(2);
    expect(host.querySelector('[data-testid="preset-apply-confirm"]')?.getAttribute("aria-busy")).toBe("true");

    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="onboarding-start"]')!.click());
    await flush(2);
    const applyWasAborted = applySignal?.aborted;
    await act(async () => { finishStart?.(); finishApply?.(); });
    await flush();

    expect(applyWasAborted).toBe(false);
    expect(host.querySelector('[data-preset-applied="read_only"]')).not.toBeNull();
    expect(host.querySelector('[data-onboarding-step="computer"]')?.getAttribute("aria-current")).toBe("step");
  });

  it("replaces malformed setup replies with plain-language errors, never internal validation strings", async () => {
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const p = new URL(String(input), "http://localhost").pathname;
      if (p.endsWith("/onboard-presets")) return json(CATALOG);
      if (p.endsWith("/capability-matrix")) return json({}, 404);
      if (p.endsWith("/onboarding")) return json(onboardingReply("not_started"));
      if (p.endsWith("/onboard-presets/preview")) return json({});
      if (p.endsWith("/onboarding/start")) return json({});
      return json({}, 404);
    }));

    await act(async () => root.render(<QuickStartSetupSection manager="assistant-a" onIntegrations={() => {}} />));
    await flush();
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="quickstart-advanced-toggle"]')!.click());
    await flush();

    await act(async () => host.querySelector<HTMLButtonElement>('[data-preset-card="read_only"]')!.click());
    await flush();
    const previewError = host.querySelector("[data-preview-error]");
    expect(previewError).not.toBeNull();
    expect(previewError!.textContent).toContain("unexpected response");
    expect(previewError!.textContent).not.toContain("invalid preset preview response");

    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="onboarding-start"]')!.click());
    await flush();
    const onboardingError = host.querySelector("[data-onboarding-error]");
    expect(onboardingError).not.toBeNull();
    expect(onboardingError!.textContent).toContain("unexpected response");
    expect(onboardingError!.textContent).not.toContain("invalid onboarding reply");
  });

  it("strips the trailing HTTP status tail from a failed preset preview", async () => {
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const p = new URL(String(input), "http://localhost").pathname;
      if (p.endsWith("/assistant")) return json({ manager: "assistant-a" });
      if (p.endsWith("/onboard-presets")) return json(CATALOG);
      if (p.endsWith("/capability-matrix")) return json({}, 404);
      if (p.endsWith("/onboarding")) return json(onboardingReply("not_started", undefined, {}, false));
      if (p.endsWith("/onboard-presets/preview")) return json({ user_message: "Preview could not be prepared." }, 500);
      return json({}, 404);
    }));
    await act(async () => root.render(<QuickStartSetupSection manager="assistant-a" onIntegrations={() => {}} />));
    await flush();
    await act(async () => host.querySelector<HTMLButtonElement>('[data-preset-card="daily"]')!.click());
    await flush();
    const previewError = host.querySelector("[data-preview-error]");
    expect(previewError).not.toBeNull();
    expect(previewError!.textContent).toContain("Preview could not be prepared.");
    expect(previewError!.textContent).not.toMatch(/HTTP\s*\d{3}/);
  });

  it("shows a failed preset apply error exactly once when another preset was applied before", async () => {
    let applyCalls = 0;
    const changes: OnboardPresetDiff[] = [
      { key: "assistant.readonly_mode", before: { kind: "text", text: "prompt" }, after: { kind: "text", text: "sandbox" } },
    ];
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const p = new URL(String(input), "http://localhost").pathname;
      if (p.endsWith("/onboard-presets")) return json(CATALOG);
      if (p.endsWith("/capability-matrix")) return json({}, 404);
      if (p.endsWith("/onboarding")) return json({}, 404);
      if (p.endsWith("/onboard-presets/preview")) {
        return json({ preset: CATALOG.presets[3], changes });
      }
      if (p.endsWith("/onboard-presets/apply")) {
        applyCalls += 1;
        if (applyCalls === 1) return json({ applied: true, preview: { preset: CATALOG.presets[3], changes } });
        return json({ error: "write failed" }, 500);
      }
      return json({}, 404);
    }));

    await act(async () => root.render(<QuickStartSetupSection manager="assistant-a" onIntegrations={() => {}} />));
    await flush();

    await act(async () => host.querySelector<HTMLButtonElement>('[data-preset-card="read_only"]')!.click());
    await flush();
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="preset-apply-confirm"]')!.click());
    await flush();
    expect(host.querySelector('[data-preset-applied="read_only"]')).not.toBeNull();

    await act(async () => host.querySelector<HTMLButtonElement>('[data-preset-card="daily"]')!.click());
    await flush();
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="preset-apply-confirm"]')!.click());
    await flush();

    expect(host.querySelectorAll("[data-preset-apply-error]")).toHaveLength(1);
  });

  it("clears a stale onboarding error after a successful manual refresh", async () => {
    let failCompleteOnce = true;
    const state = onboardingReply("in_progress", "computer");
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const p = new URL(String(input), "http://localhost").pathname;
      if (p.endsWith("/onboard-presets")) return json({}, 404);
      if (p.endsWith("/capability-matrix")) return json({}, 404);
      if (p.endsWith("/onboarding")) return json(state);
      if (p.endsWith("/onboarding/complete")) {
        if (failCompleteOnce) { failCompleteOnce = false; return json({ error: "transient" }, 500); }
        return json(state);
      }
      return json({}, 404);
    }));

    await act(async () => root.render(<QuickStartSetupSection manager="assistant-a" onIntegrations={() => {}} />));
    await flush();
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="onboarding-complete-computer"]')!.click());
    await flush();
    expect(host.querySelector("[data-onboarding-error]")).not.toBeNull();

    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="quickstart-refresh"]')!.click());
    await flush();
    expect(host.querySelector("[data-onboarding-error]")).toBeNull();
  });

  it("keeps a newer onboarding failure when an in-flight refresh resolves after the mutation fails", async () => {
    const onboardGets: { resolve: (response: Response) => void }[] = [];
    const initial = onboardingReply("in_progress", "claude", { computer: "completed" });
    const stale = onboardingReply("in_progress", "model", { computer: "completed", claude: "completed" });
    let failComplete = true;
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL) => {
      const p = new URL(String(input), "http://localhost").pathname;
      if (p.endsWith("/onboard-presets") || p.endsWith("/capability-matrix")) return Promise.resolve(json({}, 404));
      if (p.endsWith("/onboarding")) {
        return new Promise<Response>((resolve) => { onboardGets.push({ resolve }); });
      }
      if (p.endsWith("/onboarding/complete")) {
        return failComplete ? Promise.resolve(json({ error: "transient" }, 500)) : Promise.resolve(json(initial));
      }
      return Promise.resolve(json({}, 404));
    }));

    await act(async () => root.render(<QuickStartSetupSection manager="assistant-a" onIntegrations={() => {}} />));
    await flush(3);
    await act(async () => onboardGets.shift()!.resolve(json(initial)));
    await flush();

    const refresh = () => host.querySelector<HTMLButtonElement>('[data-testid="quickstart-refresh"]')!;
    const complete = () => host.querySelector<HTMLButtonElement>('[data-testid="onboarding-complete-claude"]')!;

    // Hold a manual refresh open, then let the complete mutation fail underneath it.
    await act(async () => refresh().click());
    await flush(2);
    const refreshRead = onboardGets.pop()!;
    await act(async () => complete().click());
    await flush();
    expect(host.querySelector("[data-onboarding-error]")).not.toBeNull();

    // The old read settles after the failure: it must not erase the alert or move the step.
    await act(async () => refreshRead.resolve(json(stale)));
    await flush();
    expect(host.querySelector("[data-onboarding-error]")).not.toBeNull();
    expect(host.querySelector('[data-onboarding-step="claude"]')?.getAttribute("aria-current")).toBe("step");

    // A fresh refresh started after the failure is authoritative and clears it.
    await act(async () => refresh().click());
    await flush(2);
    const recoveryRead = onboardGets.pop()!;
    await act(async () => recoveryRead.resolve(json(initial)));
    await flush();
    expect(host.querySelector("[data-onboarding-error]")).toBeNull();
    expect(host.querySelector('[data-onboarding-step="claude"]')?.getAttribute("aria-current")).toBe("step");
  });

  it("keeps a 409 onboarding notice and reconciled step when a stale refresh resolves afterwards", async () => {
    const onboardGets: { resolve: (response: Response) => void }[] = [];
    const initial = onboardingReply("in_progress", "claude", { computer: "completed" });
    const reconciled = onboardingReply("in_progress", "model", { computer: "completed", claude: "completed" });
    const stale = onboardingReply("in_progress", "first_message", {
      computer: "completed", claude: "completed", model: "completed",
    });
    let conflictOnce = true;
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL) => {
      const p = new URL(String(input), "http://localhost").pathname;
      if (p.endsWith("/onboard-presets") || p.endsWith("/capability-matrix")) return Promise.resolve(json({}, 404));
      if (p.endsWith("/onboarding")) {
        return new Promise<Response>((resolve) => { onboardGets.push({ resolve }); });
      }
      if (p.endsWith("/onboarding/skip")) {
        if (conflictOnce) {
          conflictOnce = false;
          return Promise.resolve(json({ error: "already settled" }, 409));
        }
        return Promise.resolve(json(reconciled));
      }
      return Promise.resolve(json({}, 404));
    }));

    await act(async () => root.render(<QuickStartSetupSection manager="assistant-a" onIntegrations={() => {}} />));
    await flush(3);
    await act(async () => onboardGets.shift()!.resolve(json(initial)));
    await flush();

    const refresh = () => host.querySelector<HTMLButtonElement>('[data-testid="quickstart-refresh"]')!;
    const skip = () => host.querySelector<HTMLButtonElement>('[data-testid="onboarding-skip-claude"]')!;

    await act(async () => refresh().click());
    await flush(2);
    const refreshRead = onboardGets.pop()!;

    // The skip races the open refresh and resolves with a 409; the conflict reconciliation read wins.
    await act(async () => skip().click());
    await flush(3);
    const reconcileRead = onboardGets.pop()!;
    await act(async () => reconcileRead.resolve(json(reconciled)));
    await flush();
    expect(host.querySelector("[data-onboarding-notice]")?.textContent).toContain("another device");
    expect(host.querySelector('[data-onboarding-step="model"]')?.getAttribute("aria-current")).toBe("step");

    // The superseded refresh lands last: it must not clear the conflict notice or roll back the reconciled step.
    await act(async () => refreshRead.resolve(json(stale)));
    await flush();
    expect(host.querySelector("[data-onboarding-notice]")).not.toBeNull();
    expect(host.querySelector('[data-onboarding-step="model"]')?.getAttribute("aria-current")).toBe("step");
  });

  // Bounded seeded interleaving of reads vs onboarding writes: across seeds the refresh starts either before or after
  // the mutation begins, and the mutation fails with a generic error or a 409. Whichever ordering, a read that began
  // before the mutation settled must never erase its error/conflict notice or overwrite the reconciled step.
  it("fences onboarding reads from mutation failures under bounded seeded interleavings", async () => {
    const STEP_IDS = ["computer", "claude", "model", "first_message"] as const;
    const mulberry32 = (seed: number) => () => {
      seed |= 0;
      seed = (seed + 0x6d2b79f5) | 0;
      let t = Math.imul(seed ^ (seed >>> 15), 1 | seed);
      t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
      return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
    };
    const SEEDS = 8;
    let refreshFirstSeen = 0;
    let mutationFirstSeen = 0;
    let completeSeen = 0;
    let conflictSeen = 0;
    let raced = 0;

    for (let seed = 1; seed <= SEEDS; seed += 1) {
      const rnd = mulberry32(seed * 104729 + 7);
      // Cover every combination of failure kind and refresh/mutation start order.
      const kind = seed % 2 === 0 ? "complete" : "skip";
      const refreshFirst = seed % 4 < 2;
      const currentStep = kind === "skip" ? "model" : "claude";
      const staleStep = STEP_IDS.filter((id) => id !== currentStep)[Math.floor(rnd() * 3)];
      type Pending = { resolve: (response: Response) => void };
      const onboardGets: Pending[] = [];
      let resolveMutation: ((response: Response) => void) | null = null;

      vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL) => {
        const p = new URL(String(input), "http://localhost").pathname;
        if (p.endsWith("/onboard-presets") || p.endsWith("/capability-matrix")) return Promise.resolve(json({}, 404));
        if (p.endsWith("/onboarding")) {
          return new Promise<Response>((resolve) => { onboardGets.push({ resolve }); });
        }
        if (p.endsWith("/onboarding/complete") || p.endsWith("/onboarding/skip")) {
          return new Promise<Response>((resolve) => { resolveMutation = resolve; });
        }
        return Promise.resolve(json({}, 404));
      }));

      await act(async () => root.render(<QuickStartSetupSection manager="assistant-a" onIntegrations={() => {}} />));
      await flush(3);
      await act(async () => onboardGets.shift()!.resolve(json(onboardingReply("in_progress", "claude", { computer: "completed" }))));
      await flush();

      const refresh = () => host.querySelector<HTMLButtonElement>('[data-testid="quickstart-refresh"]')!;
      const action = () => host.querySelector<HTMLButtonElement>(`[data-testid="onboarding-${kind}-claude"]`)!;
      let refreshRead: Pending;
      if (refreshFirst) {
        await act(async () => refresh().click());
        await flush(2);
        refreshRead = onboardGets.pop()!;
        await act(async () => action().click());
        await flush(1);
      } else {
        await act(async () => action().click());
        await flush(1);
        await act(async () => refresh().click());
        await flush(2);
        refreshRead = onboardGets.pop()!;
      }

      expect(resolveMutation).not.toBeNull();
      const failure = kind === "complete"
        ? json({ error: "transient" }, 500)
        : json({ error: "already settled" }, 409);
      await act(async () => resolveMutation!(failure));
      await flush(2);

      if (kind === "skip") {
        const reconcileRead = onboardGets.pop()!;
        await act(async () => reconcileRead.resolve(json(onboardingReply("in_progress", "model", { computer: "completed", claude: "completed" }))));
        await flush();
        conflictSeen += 1;
        expect(host.querySelector("[data-onboarding-notice]")).not.toBeNull();
      } else {
        completeSeen += 1;
        expect(host.querySelector("[data-onboarding-error]")).not.toBeNull();
      }

      // Settle the stale refresh last, after the mutation failure/conflict already rendered.
      await act(async () => refreshRead.resolve(json(onboardingReply("in_progress", staleStep, {
        computer: "completed", claude: "completed", model: "completed",
      }))));
      await flush();
      raced += 1;
      if (kind === "skip") {
        expect(host.querySelector("[data-onboarding-notice]")).not.toBeNull();
        expect(host.querySelector('[data-onboarding-step="model"]')?.getAttribute("aria-current")).toBe("step");
      } else {
        expect(host.querySelector("[data-onboarding-error]")).not.toBeNull();
        expect(host.querySelector('[data-onboarding-step="claude"]')?.getAttribute("aria-current")).toBe("step");
      }

      if (refreshFirst) refreshFirstSeen += 1; else mutationFirstSeen += 1;
      act(() => root.unmount());
      root = createRoot(host);
      resetManagerChoice();
      setRosterDefault("assistant-a");
    }

    // Anti-vacuity: every seed ran the stale-read-after-failure race, and both kinds/orders were exercised.
    expect(raced).toBe(SEEDS);
    expect(completeSeen).toBeGreaterThan(0);
    expect(conflictSeen).toBeGreaterThan(0);
    expect(refreshFirstSeen).toBeGreaterThan(0);
    expect(mutationFirstSeen).toBeGreaterThan(0);
  });

  it("aborts the 409 reconciliation read when the assistant switches before it settles", async () => {
    let reconcileSignal: AbortSignal | undefined;
    let onboardGets = 0;
    const stateA = onboardingReply("in_progress", "model", { computer: "completed", claude: "completed" });
    const stateB = onboardingReply("in_progress", "computer", {}, true, "assistant-b");
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const p = new URL(String(input), "http://localhost").pathname;
      const mgr = headerOf(init, MANAGER_HEADER) ?? "assistant-a";
      if (p.endsWith("/onboard-presets")) return Promise.resolve(json({}, 404));
      if (p.endsWith("/capability-matrix")) return Promise.resolve(json({}, 404));
      if (p.endsWith("/onboarding") && !p.endsWith("/start") && !p.endsWith("/complete") && !p.endsWith("/skip")) {
        onboardGets += 1;
        if (mgr === "assistant-b") return Promise.resolve(json(stateB));
        if (onboardGets === 1) return Promise.resolve(json(stateA));
        reconcileSignal = init?.signal ?? undefined;
        return new Promise<Response>(() => {}); // stays pending until aborted
      }
      if (p.endsWith("/onboarding/skip")) return Promise.resolve(json({ error: "already settled" }, 409));
      return Promise.resolve(json({}, 404));
    }));

    await act(async () => root.render(<QuickStartSetupSection onIntegrations={() => {}} />));
    await flush();
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="onboarding-skip-model"]')!.click());
    await flush();
    expect(reconcileSignal).toBeDefined();
    expect(reconcileSignal?.aborted).toBe(false);

    await act(async () => { chooseManager("assistant-b"); });
    await flush();
    expect(reconcileSignal?.aborted).toBe(true);
  });

  // Bounded seeded interleaving of the read state machine (REVIEW.md "New-FSM anti-rot"): manager switches and manual
  // refreshes abort the previous read; deferred replies resolve in random order across seeds. The newest accepted read
  // must always win, an aborted/stale reply must never overwrite it, and no error/alert may survive a healthy drain.
  it("keeps the onboarding read fenced under bounded seeded switch/refresh interleavings", async () => {
    const STEP_IDS = ["computer", "claude", "model", "first_message"] as const;
    const mulberry32 = (seed: number) => () => {
      seed |= 0;
      seed = (seed + 0x6d2b79f5) | 0;
      let t = Math.imul(seed ^ (seed >>> 15), 1 | seed);
      t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
      return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
    };
    const SEEDS = 12;
    let abortedReads = 0;
    let staleAfterLatest = 0;

    for (let seed = 1; seed <= SEEDS; seed += 1) {
      const rnd = mulberry32(seed * 7919 + 13);
      type PendingRead = { manager: string; resolve: (response: Response) => void; signal?: AbortSignal };
      const pending: PendingRead[] = [];
      let current = "assistant-a";
      const replyFor = (manager: string, step: (typeof STEP_IDS)[number]) =>
        onboardingReply("in_progress", step, {}, true, manager);

      vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
        const p = new URL(String(input), "http://localhost").pathname;
        const manager = headerOf(init, MANAGER_HEADER) ?? "assistant-a";
        if (p.endsWith("/onboard-presets") || p.endsWith("/capability-matrix")) return Promise.resolve(json({}, 404));
        if (p.endsWith("/onboarding")) {
          return new Promise<Response>((resolve) => {
            pending.push({ manager, resolve, signal: init?.signal ?? undefined });
          });
        }
        return Promise.resolve(json({}, 404));
      }));

      await act(async () => root.render(<QuickStartSetupSection onIntegrations={() => {}} />));
      await flush(3);
      // Settle the initial read so the section (and its refresh button) is mounted.
      const initial = pending.shift()!;
      await act(async () => initial.resolve(json(replyFor("assistant-a", "computer"))));
      await flush();

      let visible = true;
      const generations = 4 + Math.floor(rnd() * 4); // 4..7 bounded switches/refreshes
      for (let g = 0; g < generations; g += 1) {
        // A refresh is clickable only while the section is mounted; a switch always works and resets it to loading.
        if (visible && rnd() < 0.35) {
          await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="quickstart-refresh"]')!.click());
        } else {
          current = current === "assistant-a" ? "assistant-b" : "assistant-a";
          await act(async () => { chooseManager(current); });
        }
        visible = false;
        await flush(2);

        // With some probability settle the newest read now (remounts the section); otherwise leave it pending and
        // let the next switch/refresh abort it. Either way older reads stay queued as stale interleavings.
        if (rnd() < 0.65) {
          const newest = pending.pop()!;
          expect(newest.manager).toBe(current);
          await act(async () => newest.resolve(json(replyFor(current, STEP_IDS[g % STEP_IDS.length]))));
          await flush(2);
          visible = true;
          if (pending.length > 0 && rnd() < 0.5) {
            const old = pending.splice(Math.floor(rnd() * pending.length), 1)[0];
            await act(async () => old.resolve(json(replyFor(old.manager, "computer"))));
            await flush(1);
          }
        }
      }

      // Settle the current manager's newest read so the final refresh button is mounted; anything left is stale.
      if (!visible && pending.length > 0) {
        const currentRead = pending.pop()!;
        expect(currentRead.manager).toBe(current);
        await act(async () => currentRead.resolve(json(replyFor(current, "claude"))));
        await flush(2);
      }

      // Guarantee one superseded read per seed: switch away and straight back without settling the first read.
      const other = current === "assistant-a" ? "assistant-b" : "assistant-a";
      await act(async () => { chooseManager(other); });
      await flush(1);
      await act(async () => { chooseManager(current); });
      await flush(1);
      const guaranteedCurrent = pending.pop()!;
      expect(guaranteedCurrent.manager).toBe(current);
      await act(async () => guaranteedCurrent.resolve(json(replyFor(current, "model"))));
      await flush(2);

      // Drain stale reads in a seeded random order, reserving one to settle AFTER the final authoritative read.
      const stale = pending.splice(0, pending.length);
      const lateStale = stale.pop();
      for (let i = stale.length - 1; i > 0; i -= 1) {
        const j = Math.floor(rnd() * (i + 1));
        [stale[i], stale[j]] = [stale[j], stale[i]];
      }
      for (const old of stale) {
        if (old.signal?.aborted) abortedReads += 1;
        await act(async () => old.resolve(json(replyFor(old.manager, "computer"))));
        await flush(1);
      }

      // A final authoritative read wins and stays visible.
      await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="quickstart-refresh"]')!.click());
      await flush(1);
      const finalRead = pending.pop()!;
      expect(finalRead.manager).toBe(current);
      await act(async () => finalRead.resolve(json(replyFor(current, "first_message"))));
      await flush();
      expect(host.querySelector("[data-quickstart-manager]")?.getAttribute("data-quickstart-manager")).toBe(current);
      expect(host.querySelector('[data-onboarding-step="first_message"]')?.getAttribute("aria-current")).toBe("step");

      // Resolve the reserved older read AFTER the latest one: the stale reply must not move the current step.
      if (lateStale) {
        staleAfterLatest += 1;
        if (lateStale.signal?.aborted) abortedReads += 1;
        await act(async () => lateStale.resolve(json(replyFor(lateStale.manager, "computer"))));
        await flush();
        expect(host.querySelector('[data-onboarding-step="first_message"]')?.getAttribute("aria-current")).toBe("step");
      }
      expect(host.querySelector("[data-onboarding-error]")).toBeNull();
      expect(host.querySelector("[data-preview-error]")).toBeNull();

      act(() => root.unmount());
      root = createRoot(host);
      resetManagerChoice();
      setRosterDefault("assistant-a");
    }

    // Anti-vacuity: every seed produced an aborted read and a stale reply settled after the latest authoritative read.
    expect(staleAfterLatest).toBe(SEEDS);
    expect(abortedReads).toBeGreaterThanOrEqual(SEEDS);
  });

  it("folds matrix and presets into a single collapsed disclosure when onboarding is ready, with concise preset summary and zero nested disclosures", async () => {
    const readOnlyChanges = [
      { key: "assistant.readonly_mode", before: { kind: "text", text: "prompt" }, after: { kind: "text", text: "sandbox" } },
      { key: "assistant.autopull_idle_directions", before: { kind: "boolean", boolean: true }, after: { kind: "boolean" } },
    ];
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const p = new URL(String(input), "http://localhost").pathname;
      const body = typeof init?.body === "string" ? JSON.parse(init.body) : undefined;
      if (p.endsWith("/assistant")) return json({ manager: "assistant-a" });
      if (p.endsWith("/onboard-presets")) return json(CATALOG);
      if (p.endsWith("/capability-matrix")) return json(MATRIX_MIXED);
      if (p.endsWith("/onboarding")) return json(onboardingReply("in_progress", "computer"));
      if (p.endsWith("/onboard-presets/preview")) {
        return json(body?.preset === "daily" ? { preset: CATALOG.presets[0], changes: [] } : { preset: CATALOG.presets[3], changes: readOnlyChanges });
      }
      if (p.endsWith("/onboard-presets/apply")) {
        return json({ applied: true, preview: { preset: CATALOG.presets[3], changes: readOnlyChanges } });
      }
      return json({}, 404);
    }));

    await act(async () => root.render(<QuickStartSetupSection manager="assistant-a" onIntegrations={() => {}} />));
    await flush();

    // Primary surface shows onboarding with only the current step hint expanded; matrix & presets stay folded.
    expect(host.querySelector('[data-quickstart-onboarding="in_progress"]')).not.toBeNull();
    expect(host.querySelector('[data-onboarding-step="computer"]')?.getAttribute("aria-current")).toBe("step");
    expect(host.querySelector('[data-onboarding-step="computer"] [data-onboarding-step-hint]')).not.toBeNull();
    expect(host.querySelector('[data-onboarding-step="model"] [data-onboarding-step-hint]')).toBeNull();

    const toggle = host.querySelector<HTMLButtonElement>('[data-testid="quickstart-advanced-toggle"]')!;
    expect(toggle).not.toBeNull();
    expect(toggle?.getAttribute("aria-expanded")).toBe("false");
    expect(host.querySelector("[data-quickstart-matrix]")).toBeNull();
    expect(host.querySelector("[data-quickstart-presets]")).toBeNull();

    // Expanding reveals both matrix and presets in a single layer (no nested disclosures).
    await act(async () => toggle!.click());
    await flush();
    expect(toggle?.getAttribute("aria-expanded")).toBe("true");
    expect(host.querySelector('[data-matrix-overall="blocked"]')).not.toBeNull();
    expect(host.querySelectorAll("[data-preset-card]")).toHaveLength(4);

    // Selecting a preset shows a plain-language summary + compact diffs with zero nested aria-expanded toggles.
    await act(async () => host.querySelector<HTMLButtonElement>('[data-preset-card="read_only"]')!.click());
    await flush();
    const summary = host.querySelector("[data-preset-preview-summary]");
    expect(summary?.textContent).toContain("Safety boundary");
    expect(summary?.textContent).toContain("Auto-pick idle tasks");
    expect(summary?.textContent).not.toContain("readonly_mode");
    expect(host.querySelectorAll("[data-preview-diff]")).toHaveLength(2);
    const advancedRoot = host.querySelector('[data-quickstart-advanced]')!;
    expect(advancedRoot.querySelectorAll("[aria-expanded]")).toHaveLength(1);

    // Zero-change preset hides summary and confirm action cleanly.
    await act(async () => host.querySelector<HTMLButtonElement>('[data-preset-card="daily"]')!.click());
    await flush();
    expect(host.querySelector('[data-preview-count="0"]')?.textContent).toBe("Already matches");
    expect(host.querySelector("[data-preset-preview-summary]")).toBeNull();
    expect(host.querySelector('[data-testid="preset-apply-confirm"]')).toBeNull();

    // Applying and undoing remain reachable inside the single expanded advanced section.
    await act(async () => host.querySelector<HTMLButtonElement>('[data-preset-card="read_only"]')!.click());
    await flush();
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="preset-apply-confirm"]')!.click());
    await flush();
    expect(host.querySelector('[data-preset-applied="read_only"]')).not.toBeNull();
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="preset-undo"]')!.click());
    await flush();
    expect(host.querySelector("[data-preset-applied]")).toBeNull();

    // The same header folds both optional blocks away again without losing the guide.
    await act(async () => toggle.click());
    await flush();
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    // Lazy content stays mounted during the existing closing transition, then leaves the DOM.
    await act(async () => { await new Promise((resolve) => setTimeout(resolve, 500)); });
    await flush();
    expect(host.querySelector("[data-quickstart-matrix]")).toBeNull();
    expect(host.querySelector("[data-quickstart-presets]")).toBeNull();
    expect(host.querySelector('[data-onboarding-step="computer"]')?.getAttribute("aria-current")).toBe("step");
  });

  it("shows onboarding load errors with retry without rendering blank and keeps read-only hints outside the fold", async () => {
    let failOnboarding = true;
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const p = new URL(String(input), "http://localhost").pathname;
      if (p.endsWith("/onboard-presets")) return json(CATALOG);
      if (p.endsWith("/capability-matrix")) return json({ error: "forbidden" }, 403);
      if (p.endsWith("/onboarding")) return failOnboarding ? json({ error: "boom" }, 500) : json(onboardingReply("not_started"));
      return json({}, 404);
    }));

    await act(async () => root.render(<QuickStartSetupSection manager="assistant-a" onIntegrations={() => {}} />));
    await flush();
    expect(host.querySelector("[data-onboarding-load-error]")).not.toBeNull();
    expect(host.querySelector('[data-testid="quickstart-advanced-toggle"]')?.getAttribute("aria-expanded")).toBe("false");
    expect(host.textContent).toContain("Setup controls are read-only");

    failOnboarding = false;
    await act(async () => host.querySelector<HTMLButtonElement>("[data-onboarding-load-error] button")!.click());
    await flush();
    expect(host.querySelector("[data-onboarding-load-error]")).toBeNull();
    expect(host.querySelector('[data-quickstart-onboarding="not_started"]')).not.toBeNull();
  });

  it("resets the advanced disclosure to collapsed when switching assistants", async () => {
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const p = new URL(String(input), "http://localhost").pathname;
      const mgr = headerOf(init, MANAGER_HEADER) ?? "assistant-a";
      if (p.endsWith("/onboard-presets")) return json(CATALOG);
      if (p.endsWith("/capability-matrix")) return json(MATRIX_MIXED);
      if (p.endsWith("/onboarding")) return json(onboardingReply("in_progress", "computer", {}, true, mgr));
      return json({}, 404);
    }));

    await act(async () => root.render(<QuickStartSetupSection onIntegrations={() => {}} />));
    await flush();
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="quickstart-advanced-toggle"]')!.click());
    await flush();
    expect(host.querySelector('[data-testid="quickstart-advanced-toggle"]')?.getAttribute("aria-expanded")).toBe("true");

    await act(async () => { chooseManager("assistant-b"); });
    await flush();
    expect(host.querySelector('[data-testid="quickstart-advanced-toggle"]')?.getAttribute("aria-expanded")).toBe("false");
    expect(host.querySelector("[data-quickstart-presets]")).toBeNull();
  });

  it.each([
    { lang: "en", copy: enQuickStart, openWhenNeeded: /Open when needed/, jargon: /\bhub\b|coding tool|capability readiness/i },
    { lang: "zh-Hans", copy: zhQuickStart, openWhenNeeded: /需要时再展开/, jargon: /中枢|能力就绪/ },
    { lang: "ja", copy: jaQuickStart, openWhenNeeded: /必要な時に開きます/, jargon: /ハブ|機能の準備状況|\bPC\b/ },
  ])("uses plain guided steps and explains the advanced fold in $lang", async ({ lang, copy, openWhenNeeded, jargon }) => {
    await initI18n(lang);
    const changes = [
      { key: "assistant.readonly_mode", before: { kind: "text", text: "prompt" }, after: { kind: "text", text: "sandbox" } },
    ];
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const p = new URL(String(input), "http://localhost").pathname;
      if (p.endsWith("/onboard-presets")) return json(CATALOG);
      if (p.endsWith("/capability-matrix")) return json(MATRIX_MIXED);
      if (p.endsWith("/onboarding")) return json(onboardingReply("in_progress", "claude", { computer: "completed" }));
      if (p.endsWith("/onboard-presets/preview")) return json({ preset: CATALOG.presets[3], changes });
      return json({}, 404);
    }));

    await act(async () => root.render(<QuickStartSetupSection manager="assistant-a" onIntegrations={() => {}} />));
    await flush();
    expect(host.textContent).toContain(copy.title);
    const currentStep = host.querySelector('[data-onboarding-step="claude"]');
    expect(currentStep?.getAttribute("aria-current")).toBe("step");
    expect(currentStep?.textContent).toContain(copy.onboarding_step_claude_title);
    expect(currentStep?.querySelector("[data-onboarding-step-hint]")?.textContent).toBe(copy.onboarding_step_claude_hint);

    const toggle = host.querySelector<HTMLButtonElement>('[data-testid="quickstart-advanced-toggle"]')!;
    expect(copy.advanced_hint).toMatch(openWhenNeeded);
    expect(toggle.textContent).toContain(copy.advanced_hint);
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    await act(async () => toggle.click());
    await flush();

    const matrix = host.querySelector("[data-quickstart-matrix]");
    expect(matrix?.textContent).toContain(copy.matrix_title);
    expect(matrix?.textContent).toContain(copy.matrix_hint);
    const serverRow = host.querySelector('[data-capability-row="hub"]');
    expect(serverRow?.textContent).toContain(copy.cap_hub);
    expect(serverRow?.textContent).toContain(copy.reason_hub_offline);
    expect(serverRow?.textContent).toContain(copy.action_reconnect_hub);

    await act(async () => host.querySelector<HTMLButtonElement>('[data-preset-card="read_only"]')!.click());
    await flush();
    const summary = host.querySelector("[data-preset-preview-summary]")?.textContent ?? "";
    expect(summary.length).toBeGreaterThan(0);
    expect(summary).not.toContain("{");
    expect(host.textContent).not.toMatch(jargon);
  });

  // The preview promises undo only where the applied banner can carry one (docs/design/PRINCIPLES.md, "User control":
  // a reversible action offers Undo). Undo needs every changed setting to have had a value before; a preset that turns a
  // never-set setting on has nothing to restore, so its summary says what changes and promises nothing.
  it.each([
    ["en", "You can undo right after applying", "anytime"],
    ["zh-Hans", "应用后可立即撤销", "随时撤销"],
    ["ja", "適用直後なら元に戻せます", "いつでも元に戻せます"],
  ])("promises undo in %s only when the preview can be undone, never with an anytime wording", async (lang, honest, anytime) => {
    await initI18n(lang);
    const undoable: OnboardPresetDiff[] = [{ key: "assistant.readonly_mode", before: { kind: "text", text: "prompt" }, after: { kind: "text", text: "sandbox" } }];
    // The second setting was never set: its diff has no before, so buildUndoRequest has nothing to restore.
    const unsetBefore: OnboardPresetDiff[] = [
      { key: "assistant.readonly_mode", before: { kind: "text", text: "prompt" }, after: { kind: "text", text: "sandbox" } },
      { key: "assistant.autopull_idle_directions", after: { kind: "boolean" } },
    ];
    let changes: OnboardPresetDiff[] = undoable;
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const p = new URL(String(input), "http://localhost").pathname;
      if (p.endsWith("/onboard-presets")) return json(CATALOG);
      if (p.endsWith("/capability-matrix")) return json(MATRIX_MIXED);
      if (p.endsWith("/onboarding")) return json(onboardingReply("in_progress", "computer"));
      if (p.endsWith("/onboard-presets/preview")) return json({ preset: CATALOG.presets[3], changes });
      return json({}, 404);
    }));

    await act(async () => root.render(<QuickStartSetupSection manager="assistant-a" onIntegrations={() => {}} />));
    await flush();
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="quickstart-advanced-toggle"]')!.click());
    await flush();

    // Every changed setting had a value before: the summary may promise the banner's undo.
    await act(async () => host.querySelector<HTMLButtonElement>('[data-preset-card="read_only"]')!.click());
    await flush();
    const undoableSummary = host.querySelector("[data-preset-preview-summary]")!;
    expect(undoableSummary.getAttribute("data-preview-undoable")).toBe("true");
    expect(undoableSummary.textContent).toContain(honest);
    expect(undoableSummary.textContent).not.toContain(anytime);
    expect(host.querySelector('[data-preview-diff="assistant.readonly_mode"]')).not.toBeNull();

    // One changed setting was never set (before missing): buildUndoRequest returns nothing, so the summary must not
    // promise an undo the applied banner could not offer.
    changes = unsetBefore;
    await act(async () => host.querySelector<HTMLButtonElement>('[data-preset-card="daily"]')!.click());
    await flush();
    await act(async () => host.querySelector<HTMLButtonElement>('[data-preset-card="read_only"]')!.click());
    await flush();
    const plainSummary = host.querySelector("[data-preset-preview-summary]")!;
    expect(plainSummary.getAttribute("data-preview-undoable")).toBe("false");
    expect(plainSummary.textContent).not.toContain(honest);
    expect(plainSummary.textContent).not.toContain(anytime);
    expect(plainSummary.textContent).not.toContain("撤销");
    expect(plainSummary.textContent).not.toContain("元に戻");
    // The diff still says the second setting is not set, and applying still works.
    expect(host.querySelector('[data-preview-diff="assistant.autopull_idle_directions"]')).not.toBeNull();
    expect(host.querySelectorAll("[data-preview-diff]")).toHaveLength(2);
    expect(host.querySelector('[data-testid="preset-apply-confirm"]')).not.toBeNull();
  });

  // The honest summary and the plain one ship in all three languages, so no language can keep the old anytime promise,
  // and the plain summary never gains an undo promise. (The catalog test holds each language's keys and placeholders in
  // step; zh-Hans and ja word these keys with one _other form, as they do for the rest of the namespace.)
  it("keeps the preview summary honest in en, zh-Hans and ja", () => {
    const undoWords = /undo|撤销|元に戻/;
    const anytime = /anytime|随时撤销|いつでも元に戻せます/;
    const copies: [string, Record<string, string>][] = [
      ["en", enQuickStart], ["zh-Hans", zhQuickStart], ["ja", jaQuickStart],
    ];
    for (const [lang, copy] of copies) {
      const keys = ["preview_summary_one", "preview_summary_other", "preview_summary_undo_one", "preview_summary_undo_other"];
      for (const key of keys) {
        // A language words a key it needs and leaves the others out (the catalog test keeps the languages' shapes equal).
        if (copy[key] === undefined) continue;
        expect(copy[key], `${lang} ${key}`).toContain("{count}");
        expect(copy[key], `${lang} ${key}`).toContain("{items}");
        expect(copy[key], `${lang} ${key}`).not.toMatch(anytime);
      }
      expect(copy.preview_summary_other, lang).not.toMatch(undoWords);
      expect(copy.preview_summary_undo_other, lang).toMatch(undoWords);
    }
    expect(enQuickStart.preview_summary_undo_one).toContain("You can undo right after applying");
    expect(enQuickStart.preview_summary_undo_other).toContain("You can undo right after applying");
    expect(zhQuickStart.preview_summary_undo_other).toBe("将调整 {count} 项设置（{items}），应用后可立即撤销。");
    expect(jaQuickStart.preview_summary_undo_other).toBe("{count} 件の設定（{items}）を調整します。適用直後なら元に戻せます。");
  });
});
