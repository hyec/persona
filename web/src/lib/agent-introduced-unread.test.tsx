// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, describe, expect, it } from "vitest";
import { agentIntroducedUnreadCount, applyFilter, filterCounts, isAgentIntroduced, isAgentOrigin, matchesFilter } from "./agent-filter";
import { resetAgentsDisplay, seedAgentsDisplay } from "./agents-display";
import { runtimeIdentity } from "./runtime-list";
import { heldCounts } from "./seen-outbox";
import { boundedCounts } from "./sessions";
import type { Session } from "./types";
import { AgentIntroducedUnreadControl, resetAgentIntroducedUnreadHintDismissed } from "../views/agents/AgentIntroducedUnreadControl";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
const NO_MUTES = { spaces: [], sessions: [], allowed: [] };
const mk = (id: string, state: Session["state"], extra: Partial<Session> = {}): Session => ({ machine_id: "m1", session_id: id, title: id, cwd: "/repo", status: state === "unread" ? "done" : state, state, updated_at: "2026-12-01T10:00:00Z", ...extra } as Session);

describe("quiet agent-introduced Unread (#19545)", () => {
  let host: HTMLDivElement | null = null;
  afterEach(() => { host?.remove(); host = null; resetAgentsDisplay(); resetAgentIntroducedUnreadHintDismissed(); });

  it("uses the selective projection for the hidden count without rewriting origin", () => {
    const run = mk("r", "unread", { background_unread: true });
    const handoff = mk("h", "unread", { agent_introduced: true, background_unread: false });
    const rows = [run, handoff];
    expect([isAgentOrigin(run), isAgentOrigin(handoff)]).toEqual([false, true]);
    expect(filterCounts(rows, NO_MUTES, true)).toMatchObject({ unread: 1, agent_introduced_unread: 1 });
    expect(applyFilter(rows, "unread", NO_MUTES, new Set(), true)).toEqual([handoff]);
    expect(applyFilter(rows, "unread", NO_MUTES, new Set(), false)).toEqual(rows);
    expect(applyFilter(rows, "all", NO_MUTES, new Set(), true)).toEqual(rows);
  });

  it("keeps paged held and locate decisions in sync with Unread on canonical rows", () => {
    const kept = mk("held", "unread", { agent_introduced: true, background_unread: false });
    const run = mk("run", "unread", { background_unread: true });
    const legacy = mk("child", "unread", { is_subagent: true });
    for (const row of [kept, run, legacy]) {
      expect(isAgentIntroduced(row)).toBe(!matchesFilter(row, "unread", NO_MUTES, true));
    }
  });

  it("filters, counts, and renders tip/toggle for agent-introduced Unread", () => {
    const u = mk("u1", "unread"), a = mk("a1", "unread", { agent_introduced: true }), n = mk("n1", "needs_you", { agent_introduced: true });
    expect([isAgentIntroduced(u), isAgentIntroduced(a), matchesFilter(a, "unread", NO_MUTES, false), matchesFilter(a, "unread", NO_MUTES, true), matchesFilter(n, "needs", NO_MUTES, true)]).toEqual([false, true, true, false, true]);
    expect(filterCounts([u, a, n], NO_MUTES, false)).toMatchObject({ unread: 2, needs: 1, agent_introduced_unread: 1 });
    expect(filterCounts([u, a, n], NO_MUTES, true)).toMatchObject({ unread: 1, needs: 1, agent_introduced_unread: 1 });
    expect([agentIntroducedUnreadCount([u, a, n], NO_MUTES), applyFilter([u, a, n], "unread", NO_MUTES, new Set(), true).map((s) => s.session_id)]).toEqual([1, ["u1"]]);
    const counts = { total: 3, revision: "1", state: { unread: 2, needs_you: 1 }, machine: {}, project: {}, group: {}, agent_introduced_unread: 1 };
    const now = Date.parse("2026-12-01T10:05:00Z");
    const held = heldCounts(counts, [a], { [runtimeIdentity(a)]: { seenBefore: 0, updatedBefore: Date.parse(a.updated_at!), markedAt: now, sentAt: now, route: "http", answered: false } }, now);
    expect([boundedCounts(counts, false, false).unread, boundedCounts(counts, false, true).unread, held.state.unread, held.agent_introduced_unread]).toEqual([2, 1, 1, 0]);
    host = document.createElement("div"); document.body.appendChild(host);
    const root = createRoot(host); let showing = false;
    const render = () => act(() => { root.render(<AgentIntroducedUnreadControl count={2} showing={showing} onToggleShowing={() => { showing = !showing; }} />); });
    seedAgentsDisplay({ show_botmux: false, configured: true, hide_agent_introduced_unread: false }); render();
    expect(host.querySelector('[data-testid="unread-agent-introduced-hint"]')).not.toBeNull();
    act(() => { host!.querySelector<HTMLButtonElement>('[data-testid="unread-agent-introduced-dismiss"]')?.click(); }); render();
    expect(host.querySelector('[data-testid="unread-agent-introduced-hint"]')).toBeNull();
    act(() => { seedAgentsDisplay({ show_botmux: false, configured: true, hide_agent_introduced_unread: true }); }); render();
    act(() => { host!.querySelector<HTMLButtonElement>('[data-testid="unread-agent-introduced-filter"] button')?.click(); });
    expect(showing).toBe(true); act(() => { root.unmount(); });
  });
});
