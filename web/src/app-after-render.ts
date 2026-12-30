import { t } from "./i18n";
import { whenFirstMessages, whenStartupSidebar } from "./lib/first-screen-gate";
import { dataSaverEnabled } from "./lib/lazy-page";
import { startLanguageSync } from "./lib/language-sync";
import { startCompatGuard, startNewVersion } from "./lib/new-version";
import { startBrowserTimezoneSync } from "./lib/user-timezone";
import type { DevicePrefReady } from "./lib/settings/device-prefs-wire";
import { appSocketReady, getState, onAppSocket, onHubEvent, send } from "./lib/store";
import { toast } from "./ui/atoms";
import { preloadAfterPaint } from "./views/after-paint";
import { preloadConnectionDetails } from "./views/ConnectionPill";
import { startWhatsNew } from "./views/settings/open-whats-new";

const DEVICE_PREFS_FEATURE = "device_prefs_v1";

// An open page switches to a new build or another tab's language when idle, or offers to reload.
startNewVersion((reloadNow, held) => toast(held ?? t("app.new_version"), "info", { label: t("app.new_version_reload"), run: reloadNow, sticky: true }));
startCompatGuard({
  onAppTooOld: (reloadNow, { draftSaved, held }) => {
    const text = draftSaved
      ? t("app.hub_updated_refresh_draft_saved")
      : held
        ? `${t("app.hub_updated_refresh")} (${held})`
        : t("app.hub_updated_refresh");
    toast(text, "info", { label: t("app.new_version_reload"), run: reloadNow, sticky: true });
  },
  onHubTooOld: (reloadNow, refusal) => {
    toast(refusal.message || t("app.hub_too_old"), "error", { label: t("app.new_version_reload"), run: reloadNow, sticky: true });
  },
});
startLanguageSync();
// Report the browser zone to the assistant profile so usage history and title dates use the user's zone (G16/G22).
whenStartupSidebar(startBrowserTimezoneSync);
// Show the what's-new card after a Hub/frontend upgrade (#26677).
startWhatsNew();
// The rare parts the page draws (views/after-paint.tsx), so they draw at once when their moment comes. With Data Saver
// on, as for every other prefetch (lib/lazy-page.ts preloadPages), they load when drawn, but for the load-error notice,
// which is drawn when a fetch of its own would likely fail too.
void preloadAfterPaint(dataSaverEnabled() ? "notice" : undefined).catch(() => {});
void preloadConnectionDetails().catch(() => {});
// Start owner-scoped UI placement usage counting off the first screen (#40301).
whenFirstMessages(() => {
  void import("./lib/ui-placement-usage").then((m) => m.startPlacementUsage()).catch(() => {});
  // Persona Annual Review idle probe: off-window days (~341/yr) load zero chunks and send zero requests.
  const now = new Date();
  const month = now.getMonth();
  const day = now.getDate();
  if ((month === 11 && day >= 19) || (month === 0 && day <= 11)) {
    void import("./lib/annual-review-probe").then((m) => m.startAnnualReviewProbe()).catch(() => {});
  }
});

// Load the device-prefs catalog and setters only when a live request arrives, keeping them off the first screen.
let receiverPromise: Promise<(msg: unknown) => void> | null = null;
let requestChain: Promise<void> = Promise.resolve();
function loadDevicePrefReceiver(): Promise<(msg: unknown) => void> {
  if (!receiverPromise) {
    receiverPromise = import("./lib/settings/device-prefs-runtime")
      .then((mod) => mod.receiveDevicePref)
      .catch((err) => {
        receiverPromise = null;
        throw err;
      });
  }
  return receiverPromise;
}

const supportsDevicePrefs = () => appSocketReady() && getState().features.includes(DEVICE_PREFS_FEATURE);
onHubEvent("device_pref_request", (msg) => {
  if (!supportsDevicePrefs()) return;
  requestChain = requestChain
    .then(() => loadDevicePrefReceiver())
    .then((receive) => {
      if (supportsDevicePrefs()) receive(msg);
    })
    .catch(() => {
      // If loading the lazy receiver chunk fails (e.g. stale asset), leave the hub to report unconfirmed.
    });
});
function offerDevicePrefs() {
  if (!supportsDevicePrefs()) return;
  const ready: DevicePrefReady = { type: "device_pref_ready", kind: window.personaDesktop ? "desktop" : "browser" };
  send({ ...ready });
}
onAppSocket(offerDevicePrefs);
offerDevicePrefs();
