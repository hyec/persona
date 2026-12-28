import { useMemo, useSyncExternalStore } from "react";
import type { DesktopBridge, DesktopHubRosterEntry } from "../../../spec/desktop-bridge";
import { sameValue } from "./stable-lines";

const EMPTY: readonly DesktopHubRosterEntry[] = Object.freeze([]);
export function normalizedHubURL(value: string): string { return value.replace(/\/+$/, ""); }
export function rosterForHub(url: string, rosters: readonly DesktopHubRosterEntry[]): DesktopHubRosterEntry | undefined {
  const key = normalizedHubURL(url);
  return rosters.find((entry) => [entry.url, ...entry.aliases].some((alias) => normalizedHubURL(alias) === key));
}
/** Snapshot reads are synchronous IPC. Cache them until the shell publishes a change. */
export function useDesktopSnapshot<T>(
  read: (() => T) | undefined,
  listen: ((update: (value: T) => void) => () => void) | undefined,
  empty: T,
): T {
  const store = useMemo(() => {
    let snapshot = read && listen ? read() : empty;
    return {
      get: () => snapshot,
      subscribe: (notify: () => void) => {
        if (!read || !listen) return () => {};
        const update = (value: T) => {
          if (sameValue(snapshot, value)) return;
          snapshot = value;
          notify();
        };
        const off = listen(update);
        update(read());
        return off;
      },
    };
  }, [read, listen, empty]);
  return useSyncExternalStore(store.subscribe, store.get, () => empty);
}

export function useHubRosters(deps?: { readonly bridge?: Pick<DesktopBridge, "hubRosters" | "onHubRostersChange">; readonly enabled?: boolean }): readonly DesktopHubRosterEntry[] {
  const bridge = deps?.enabled === false ? undefined : deps?.bridge ?? (typeof window === "undefined" ? undefined : window.personaDesktop);
  return useDesktopSnapshot(bridge?.hubRosters, bridge?.onHubRostersChange, EMPTY);
}
