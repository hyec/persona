import { useCallback, useRef, useSyncExternalStore } from "react";
import type { DesktopBridge, DesktopHubRosterEntry } from "../../../spec/desktop-bridge";
import { sameValue } from "./stable-lines";

const EMPTY: readonly DesktopHubRosterEntry[] = Object.freeze([]);
const noop = () => () => {};
export function normalizedHubURL(value: string): string { return value.replace(/\/+$/, ""); }
export function rosterForHub(url: string, rosters: readonly DesktopHubRosterEntry[]): DesktopHubRosterEntry | undefined {
  const key = normalizedHubURL(url);
  return rosters.find((entry) => normalizedHubURL(entry.url) === key || entry.aliases.some((alias) => normalizedHubURL(alias) === key));
}
export function useHubRosters(deps?: { readonly bridge?: Pick<DesktopBridge, "hubRosters" | "onHubRostersChange">; readonly enabled?: boolean }): readonly DesktopHubRosterEntry[] {
  const bridge = deps?.enabled === false ? undefined : deps?.bridge ?? (typeof window === "undefined" ? undefined : window.personaDesktop);
  const snapshot = useRef<readonly DesktopHubRosterEntry[]>(EMPTY);
  const read = useCallback(() => {
    const next = bridge?.hubRosters?.() ?? EMPTY;
    if (!sameValue(snapshot.current, next)) snapshot.current = next;
    return snapshot.current;
  }, [bridge]);
  const subscribe = useCallback((listener: () => void) => bridge?.onHubRostersChange?.(() => listener()) ?? noop(), [bridge]);
  return useSyncExternalStore(subscribe, read, () => EMPTY);
}
