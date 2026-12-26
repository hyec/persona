import assert from "node:assert/strict";
import { EventEmitter } from "node:events";
import { readFile } from "node:fs/promises";
import { registerHooks } from "node:module";
import { join } from "node:path";
import test from "node:test";
import type { BaseWindow } from "electron";
import { HubViewManager, SessionHandlerOwners, type HubSessionHandlers } from "../src/hub-views.js";

function lease(key: string) {
  return { key, visible: false, disposed: false, live: false, sandboxVisible: false,
    setForeground(active: boolean) { this.visible = active; this.sandboxVisible = active; },
    protected() { return this.live; },
    dispose() { this.disposed = true; },
  };
}
const add = async (manager: HubViewManager<ReturnType<typeof lease>>, key: string) => {
  const candidate = await manager.prepare(key, async () => lease(key));
  manager.commit(candidate.view);
  return candidate.view;
};

test("three retained Hub views, LRU uses foreground visits and never disposes the foreground", async () => {
  const manager = new HubViewManager<ReturnType<typeof lease>>();
  const a = await add(manager, "a"), b = await add(manager, "b"), c = await add(manager, "c");
  assert.equal(manager.views.length, 3);
  const cached = await manager.prepare("a", async () => { throw new Error("must not reload"); });
  assert.equal(cached.view, a);
  manager.commit(a);
  const d = await add(manager, "d");
  assert.equal(b.disposed, true);
  assert.equal(c.disposed, false);
  assert.equal(a.disposed, false);
  assert.equal(d.visible, true);
  assert.equal(manager.views.length, 3);
});

test("live background pages are protected; if no idle slot remains the candidate is refused", async () => {
  const manager = new HubViewManager<ReturnType<typeof lease>>();
  const a = await add(manager, "a"), b = await add(manager, "b");
  a.live = true;
  await add(manager, "c");
  await add(manager, "d");
  assert.equal(a.disposed, false);
  assert.equal(b.disposed, true);
  for (const view of manager.views) view.live = true;
  let created = false;
  await assert.rejects(manager.prepare("e", async () => { created = true; return lease("e"); }));
  assert.equal(created, false);
  assert.equal(manager.views.length, 3);
});

test("failed load and failed persistence leave the original page and sandbox untouched", async () => {
  const manager = new HubViewManager<ReturnType<typeof lease>>();
  const a = await add(manager, "a");
  await assert.rejects(manager.prepare("b", async () => { throw new Error("load failed"); }));
  assert.equal(manager.active, a);
  assert.equal(a.visible, true);
  assert.equal(a.sandboxVisible, true);
  const pending = await manager.prepare("b", async () => lease("b"));
  assert.equal(a.visible, true, "loading does not hide the foreground");
  manager.discard(pending);
  assert.equal(pending.view.disposed, true);
  assert.equal(manager.active, a);
  assert.equal(a.disposed, false);
});

test("background sandboxes hide and restore along with their retained Hub", async () => {
  const manager = new HubViewManager<ReturnType<typeof lease>>();
  const a = await add(manager, "a"), b = await add(manager, "b");
  assert.equal(a.sandboxVisible, false);
  assert.equal(b.sandboxVisible, true);
  manager.commit(a);
  assert.equal(a.sandboxVisible, true);
  assert.equal(b.sandboxVisible, false);
  manager.dispose();
  assert.equal(a.disposed && b.disposed, true);
  assert.equal(manager.views.length, 0);
});

test("committing a replacement view for an existing key disposes the replaced view", async () => {
  const manager = new HubViewManager<ReturnType<typeof lease>>();
  const first = await add(manager, "a");
  const replacement = lease("a");
  manager.commit(replacement);
  assert.equal(first.disposed, true);
  assert.equal(replacement.disposed, false);
  assert.equal(manager.active, replacement);
  assert.equal(manager.views.length, 1);
});

function fakeSession(): HubSessionHandlers & { cleared: string[] } {
  const cleared: string[] = [];
  return {
    cleared,
    webRequest: { onErrorOccurred(listener) { if (listener === null) cleared.push("onErrorOccurred"); } },
    setPermissionRequestHandler(handler) { if (handler === null) cleared.push("permissionRequest"); },
    setPermissionCheckHandler(handler) { if (handler === null) cleared.push("permissionCheck"); },
    setDisplayMediaRequestHandler(handler) { if (handler === null) cleared.push("displayMedia"); },
  };
}

test("same-partition replacement does not clear session security handlers owned by the surviving view", () => {
  const owners = new SessionHandlerOwners();
  const session = fakeSession();
  const first = owners.claim(session);
  const replacement = owners.claim(session);

  // Old view closes after replacement installed handlers on the shared partition.
  assert.equal(owners.release(session, first), false);
  assert.deepEqual(session.cleared, [], "retiring an old view must not null the replacement's session handlers");

  // Releasing a failed replacement while a surviving view still holds a lease must not clear handlers either.
  const failed = owners.claim(session);
  assert.equal(owners.release(session, failed), false);
  assert.deepEqual(session.cleared, []);

  // Only once the final view on the session closes are the four handlers cleared.
  assert.equal(owners.release(session, replacement), true);
  assert.deepEqual(session.cleared, ["onErrorOccurred", "permissionRequest", "permissionCheck", "displayMedia"]);
  // Repeated release is a no-op.
  assert.equal(owners.release(session, replacement), false);
  assert.equal(session.cleared.length, 4);
});

test("closeToTray registers once on the host and suppresses macOS activate when no foreground Hub view is active", async t => {
  const stubKey = "__personaCloseToTrayStub";
  const fakeApp = new EventEmitter();
  (globalThis as Record<string, unknown>)[stubKey] = { app: fakeApp };
  const electronUrl = "virtual:electron-close-to-tray";
  const hooks = registerHooks({
    resolve(specifier, context, nextResolve) {
      if (specifier === "electron") return { url: electronUrl, shortCircuit: true };
      return nextResolve(specifier, context);
    },
    load(url, context, nextLoad) {
      if (url === electronUrl) {
        return {
          format: "module",
          shortCircuit: true,
          source: `const s = globalThis[${JSON.stringify(stubKey)}];
export const app = s.app;
export const Menu = {};
export const Tray = class {};
export const nativeImage = { createFromPath: () => ({}) };`,
        };
      }
      return nextLoad(url, context);
    },
  });
  const originalPlatform = Object.getOwnPropertyDescriptor(process, "platform")!;
  Object.defineProperty(process, "platform", { value: "darwin", configurable: true });
  t.after(() => {
    Object.defineProperty(process, "platform", originalPlatform);
    hooks.deregister();
    delete (globalThis as Record<string, unknown>)[stubKey];
  });

  const trayUrl = `../src/tray.js?case=${"close-to-tray"}`;
  const { closeToTray } = await import(trayUrl) as typeof import("../src/tray.js");
  let visible = false;
  let minimized = false;
  let destroyed = false;
  let shownCount = 0;
  let hiddenCount = 0;
  const host = Object.assign(new EventEmitter(), {
    isDestroyed: () => destroyed,
    isVisible: () => visible,
    isMinimized: () => minimized,
    show: () => { visible = true; minimized = false; shownCount++; },
    hide: () => { visible = false; hiddenCount++; },
  });

  let quitting = false;
  let hasActiveView = false;
  closeToTray(host as unknown as BaseWindow, () => quitting, () => hasActiveView);
  assert.equal(fakeApp.listenerCount("activate"), 1);

  // With no active foreground view (e.g., hidden host during recovery), Dock activate must not show a blank window.
  fakeApp.emit("activate");
  assert.equal(shownCount, 0);
  assert.equal(visible, false);

  // Once a foreground Hub view is active, Dock activate restores the hidden host window.
  hasActiveView = true;
  fakeApp.emit("activate");
  assert.equal(shownCount, 1);
  assert.equal(visible, true);

  // Closing while not quitting hides to tray instead of destroying.
  let prevented = false;
  host.emit("close", { preventDefault: () => { prevented = true; } });
  assert.equal(prevented, true);
  assert.equal(hiddenCount, 1);
  assert.equal(visible, false);

  // Closing while quitting lets the host close and detaches the activate listener.
  quitting = true;
  prevented = false;
  host.emit("close", { preventDefault: () => { prevented = true; } });
  assert.equal(prevented, false);
  destroyed = true;
  host.emit("closed");
  assert.equal(fakeApp.listenerCount("activate"), 0);
});

test("main.ts guards shared session teardown, route controller swaps, live switch cleanup, and host-scoped closeToTray", async () => {
  const main = await readFile(join(import.meta.dirname, "..", "..", "src", "main.ts"), "utf8");
  assert.ok(main.includes("const sessionOwner = sessionOwners.claim(hubSession);"));
  assert.ok(main.includes("sessionOwners.release(hubSession, sessionOwner);"));
  assert.ok(!main.includes("session.setPermissionRequestHandler(null)"), "must never clear shared session handlers unconditionally");

  const sync = main.slice(main.indexOf("function syncRouteController"), main.indexOf("function attachFailoverWatch"));
  assert.ok(sync.indexOf("stopRouteController();", sync.indexOf("controllerRoute === hubRoute")) < sync.indexOf("if (kept?.controller)"),
    "syncRouteController must stop the previous controller before starting a retained controller");

  assert.ok(main.includes("if (value?.call || value?.recording) previous.liveValue = undefined;"),
    "hubSwitcher.commit must clear previous.liveValue after ending an active call or recording");

  assert.equal(main.match(/closeToTray\(/g)?.length, 1, "closeToTray must be registered once on the host window");
  assert.ok(main.includes("closeToTray(host, () => quitting, () => Boolean(hubViews.active));"));
});
