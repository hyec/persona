import { useEffect, type ReactElement } from "react";
export function DesktopMultiHubRuntime(): ReactElement | null {
  useEffect(() => {
    const bridge = window.personaDesktop;
    bridge?.setHubRoster?.({ phase: "offline", hasRoster: false, assistants: [], totalBadge: 0 });
    return () => bridge?.setHubRoster?.({ phase: "offline", hasRoster: false, assistants: [], totalBadge: 0 });
  }, []);
  return null;
}
