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
  clean?: (value: T) => T,
): T {
  const store = useMemo(() => {
    const normalize = (value: T) => (clean ? clean(value) : value);
    let snapshot = typeof read === "function" && typeof listen === "function" ? normalize(read()) : empty;
    return {
      get: () => snapshot,
      subscribe: (notify: () => void) => {
        if (typeof read !== "function" || typeof listen !== "function") return () => {};
        const update = (value: T) => {
          const next = normalize(value);
          if (sameValue(snapshot, next)) return;
          snapshot = next;
          notify();
        };
        const off = listen(update);
        update(read());
        return off;
      },
    };
  }, [read, listen, empty, clean]);
  return useSyncExternalStore(store.subscribe, store.get, () => empty);
}

export function useHubRosters(deps?: { readonly bridge?: Pick<DesktopBridge, "hubRosters" | "onHubRostersChange">; readonly enabled?: boolean }): readonly DesktopHubRosterEntry[] {
  const bridge = deps?.enabled === false ? undefined : deps?.bridge ?? (typeof window === "undefined" ? undefined : window.personaDesktop);
  return useDesktopSnapshot(bridge?.hubRosters, bridge?.onHubRostersChange, EMPTY);
}
