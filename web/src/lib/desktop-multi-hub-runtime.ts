// Loaded only in the desktop shell. This projection keeps the browser implementation out of the first screen bundle.
import { useEffect, useMemo, useRef } from "react";
import type { DesktopHubRosterReport, DesktopKnownHubEntry } from "../../../spec/desktop-bridge";
import { connPhase } from "./connection";
import { chooseManager, shownManager } from "./manager-choice";
import { managerHostName, switcherLine, switcherManagers, switcherShowsSeveral, statusLine, useRoster } from "./managers";
import { personaConversationCards, useManagerBadges } from "./manager-attention";
import { refreshReadiness } from "./readiness";
import { navigate, useRoute, type Route } from "./router";
import { routeAfterSwitch } from "./persona-nav";
import { useAgentSessions, useCounts } from "./sessions";
import { useStore } from "./store";
import type { AgentMutes } from "./agent-groups";

function cleanHubEntries(): DesktopKnownHubEntry[] {
  const result: DesktopKnownHubEntry[] = [];
  try {
    const saved = JSON.parse(localStorage.getItem("persona.hubs") ?? "[]");
    if (Array.isArray(saved)) for (const item of saved) {
      if (!item || typeof item !== "object" || typeof item.url !== "string") continue;
      result.push({ url: item.url, ...(typeof item.name === "string" ? { name: item.name } : {}), ...(typeof item.label === "string" ? { label: item.label } : {}), ...(typeof item.added === "number" ? { added: item.added } : {}) });
    }
    const removed = JSON.parse(localStorage.getItem("persona.hubs.removed") ?? "[]");
    if (Array.isArray(removed)) for (const item of removed) {
      if (typeof item === "string") result.push({ removed: item, at: Date.now() });
      else if (item && typeof item.url === "string") result.push({ removed: item.url, at: typeof item.at === "number" ? item.at : Date.now() });
    }
  } catch { /* Browser storage can be unavailable in private mode. */ }
  return result;
}

function phaseOf(value: ReturnType<typeof connPhase>): "online" | "connecting" | "offline" {
  return value === "online" ? "online" : value === "connecting" || value === "restarting" ? "connecting" : "offline";
}

export function DesktopMultiHubRuntime({ route }: { route?: Route }): null {
  const bridge = window.personaDesktop;
  const roster = useRoster();
  const several = switcherShowsSeveral(roster);
  const multiBadges = useManagerBadges();
  const counts = useCounts();
  const sessions = useAgentSessions();
  const interactions = useStore((s) => s.interactions);
  const mutes = useStore((s) => s.mutes) as AgentMutes;
  const machines = useStore((s) => s.machines);
  const conn = useStore((s) => s.conn);
  const link = useStore((s) => s.link);
  const currentRoute = useRoute();
  const routeRef = useRef(route ?? currentRoute);
  routeRef.current = route ?? currentRoute;

  const report = useMemo<DesktopHubRosterReport>(() => {
    const managerCounts = roster
      ? (several ? multiBadges : (() => {
          const persona = personaConversationCards(roster, sessions, interactions, mutes);
          return Object.fromEntries(switcherManagers(roster).map((m) => [m.id, Math.max(0, counts.badge) + (persona[m.id] ?? 0) + Math.max(0, m.inbox_needs_you ?? 0)]));
        })())
      : {};
    const assistants = roster ? [...switcherManagers(roster), ...roster.managers.filter((m) => m.installing)] : [];
    return {
      hubName: window.location.host,
      phase: phaseOf(connPhase(conn, link)),
      hasRoster: Boolean(roster),
      ...(roster?.default ? { defaultId: roster.default } : {}),
      assistants: assistants.map((m) => ({
        id: m.id,
        name: m.name,
        isDefault: m.id === roster?.default,
        online: m.online,
        ...(m.installing ? { installing: m.installing } : {}),
        statusLine: switcherLine(m, Date.now(), managerHostName(m, machines)),
        ...(m.host ? { host: m.host } : {}),
        tone: statusLine(m).tone,
        badge: Math.max(0, managerCounts[m.id] ?? 0),
        ...(m.id === shownManager() ? { current: true } : {}),
      })),
      totalBadge: roster ? Object.values(managerCounts).reduce((sum, value) => sum + Math.max(0, value), 0) : Math.max(0, counts.badge),
    };
  }, [roster, several, multiBadges, counts, sessions, interactions, mutes, machines, conn, link]);
  const reportJSON = JSON.stringify(report);
  const sent = useRef("");
  useEffect(() => {
    if (!bridge?.setHubRoster || sent.current === reportJSON) return;
    sent.current = reportJSON;
    bridge.setHubRoster(report);
  }, [bridge, report, reportJSON]);

  useEffect(() => {
    if (!bridge?.syncKnownHubs) return;
    const sync = () => bridge.syncKnownHubs?.(cleanHubEntries());
    sync();
    window.addEventListener("storage", sync);
    return () => window.removeEventListener("storage", sync);
  }, [bridge]);

  useEffect(() => {
    if (!bridge?.onSelectManager) return;
    return bridge.onSelectManager((managerId: string) => {
      const manager = roster && switcherManagers(roster).find((m) => m.id === managerId);
      chooseManager(manager?.id ?? managerId);
      const target = routeRef.current ? routeAfterSwitch(routeRef.current) : null;
      if (target) navigate(target);
      void refreshReadiness({ force: true });
    });
  }, [bridge, roster]);

  useEffect(() => () => {
    bridge?.setHubRoster?.({ phase: "offline", hasRoster: false, assistants: [], totalBadge: 0 });
  }, [bridge]);
  return null;
}
