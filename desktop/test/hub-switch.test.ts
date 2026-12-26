import assert from "node:assert/strict";
import { mkdtemp, readFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { HubSwitcher, parseHubSwitch, savedHubRoutes, type HubConnection } from "../src/hub-switch.js";
import { buildSavedHubRoute } from "../src/hub-route.js";
import { JSONStore } from "../src/store.js";
import { parseHubAddress } from "../src/urls.js";
import { loadStrings } from "../src/strings.js";

const first = parseHubAddress("https://first.example/persona/");
const second = parseHubAddress("https://second.example/");
const route = buildSavedHubRoute({ primary: first, alt: [parseHubAddress("https://alternate.example/")] })!;

function harness() {
  let current: HubConnection = { hub: first, route };
  let confirmed = true;
  let available = true;
  let failSave = false;
  let failResolve = false;
  let resolveTarget = second;
  const failures = new Set<string>();
  const events: string[] = [];
  const opens: Array<{ connection: HubConnection; initialURL: string | undefined }> = [];
  const saved: HubConnection[] = [];
  let routes = savedHubRoutes(undefined, route);
  let confirmCount = 0;
  const switcher = new HubSwitcher({
    current: () => current,
    available: () => available,
    confirm: () => { confirmCount++; return confirmed; },
    resolve: async target => {
      events.push("resolve");
      if (failResolve) throw new Error("probe failed");
      return { hub: target.url.href === second.url.href ? resolveTarget : target, route: routes[target.url.href] };
    },
    open: async (connection, initialURL) => {
      current = connection;
      events.push(connection.hub.url.href);
      opens.push({ connection, initialURL });
      if (failures.has(connection.hub.url.href)) throw new Error("load failed");
    },
    persist: async (connection, previous) => {
      events.push("persist");
      if (failSave) throw new Error("disk full");
      saved.push(connection);
      routes = savedHubRoutes(routes, previous.route);
      if (connection.route) routes[connection.route.primary] = connection.route;
    },
    recovery: async () => { events.push("recovery"); },
    active: active => { events.push(active ? "start" : "end"); },
    error: kind => kind,
    report: error => { events.push(`report:${error}`); },
  });
  return {
    switcher, events, opens, saved, failures,
    current: () => current, routes: () => routes, confirms: () => confirmCount,
    cancel: () => { confirmed = false; }, unavailable: () => { available = false; },
    failSave: () => { failSave = true; }, failResolve: () => { failResolve = true; },
    member: () => { resolveTarget = parseHubAddress("https://member.example/"); },
  };
}

test("switch targets reject unsafe schemes, credentials, whitespace and oversized input", () => {
  for (const raw of ["", "hub.example", "file:///tmp/page", "javascript:alert(1)", "data:text/html,test", "ftp://hub.example", "https://user:pass@hub.example/", "https://user@hub.example/", "https://hub.example/\n", `https://hub.example/#${"x".repeat(65_536)}`]) {
    assert.throws(() => parseHubSwitch(raw), raw.slice(0, 60));
  }
  assert.equal(parseHubSwitch("http://hub.example/persona").hub.url.href, "http://hub.example/persona/");
});

test("only an unambiguous nonempty JSON hubs list survives query and fragment sanitization", () => {
  const list = JSON.stringify([{ url: "https://first.example/persona", label: "First" }]);
  const raw = `https://second.example/path?token=private&other=value#token=private&hubs=${encodeURIComponent(list)}&other=discard`;
  const parsed = parseHubSwitch(raw);
  assert.equal(parsed.hub.url.href, "https://second.example/path/");
  const initial = new URL(parsed.initialURL!);
  assert.equal(initial.search, "");
  assert.deepEqual([...new URLSearchParams(initial.hash.slice(1))], [["hubs", list]]);
  assert.ok(!parsed.initialURL!.includes("token"));
  for (const hash of ["", "#token=private", "#hubs=", "#hubs=+", "#hubs=not-json", "#hubs=%7B%7D", "#hubs=[]&hubs=[]"]) {
    assert.equal(parseHubSwitch(`https://second.example/?secret=value${hash}`).initialURL, undefined);
  }
});

test("carried hub lists keep names and removal markers but strip nested tokens and unknown fields", () => {
  const list = [
    { url: "https://first.example/persona/?token=private#token=private", name: "First", label: "Home", added: 10, token: "private" },
    { removed: "https://removed.example/?token=private", at: 20, other: "discard" },
    { url: "https://user:pass@bad.example/" }, { url: "file:///tmp/page" }, null,
  ];
  const result = parseHubSwitch(`${second.url.href}#${new URLSearchParams({ hubs: JSON.stringify(list) })}`);
  const carried = new URLSearchParams(new URL(result.initialURL!).hash.slice(1)).get("hubs")!;
  assert.deepEqual(JSON.parse(carried), [
    { url: "https://first.example/persona", name: "First", label: "Home", added: 10 },
    { removed: "https://removed.example", at: 20 },
  ]);
  assert.ok(!carried.includes("private"));
});

test("no-op equality includes the complete canonical base path and bypasses confirmation", async () => {
  const h = harness();
  h.cancel();
  assert.deepEqual(await h.switcher.switchHub(`${first.url.href}?token=discard#hubs=[]`), { ok: true });
  assert.equal(h.confirms(), 0);
  assert.deepEqual(h.events, []);
  assert.equal(parseHubSwitch("https://first.example/", first).same, false);
  assert.equal(parseHubSwitch("https://first.example/persona", first).same, true);
});

test("cancellation, invalid input and unavailable connections never replace or save a window", async () => {
  const h = harness();
  h.cancel();
  assert.deepEqual(await h.switcher.switchHub(second.url.href), { ok: false, cancelled: true });
  assert.deepEqual(await h.switcher.switchHub("file:///page"), { ok: false, error: "invalid" });
  h.unavailable();
  assert.deepEqual(await h.switcher.switchHub(second.url.href), { ok: false, error: "unavailable" });
  assert.deepEqual(h.events, []);
  assert.equal(h.current().hub, first);
});

test("success commits after loading and rebases only the list onto a saved member route", async () => {
  const h = harness();
  h.member();
  assert.deepEqual(await h.switcher.switchHub(`${second.url.href}?token=discard#hubs=[]&token=discard`), { ok: true });
  assert.equal(h.opens[0]!.initialURL, "https://member.example/#hubs=%5B%5D");
  assert.deepEqual(h.events, ["start", "resolve", "https://member.example/", "persist", "end"]);
  assert.equal(h.saved.length, 1);
});

test("load and save failures restore the prior hub and route without persisting the failed target", async () => {
  for (const failure of ["load", "save"]) {
    const h = harness();
    if (failure === "load") h.failures.add(second.url.href);
    else h.failSave();
    assert.deepEqual(await h.switcher.switchHub(second.url.href), { ok: false, error: "restored" });
    assert.equal(h.current().hub, first);
    assert.equal(h.current().route, route);
    assert.equal(h.opens[1]!.initialURL, undefined);
    assert.equal(h.saved.length, 0);
    assert.deepEqual(h.routes(), { [route.primary]: route });
    assert.ok(!h.events.includes("recovery"));
  }
});

test("failure of both hubs opens recovery with the previous owner and never overwrites saved routes", async () => {
  const h = harness();
  h.failures.add(second.url.href);
  h.failures.add(first.url.href);
  assert.deepEqual(await h.switcher.switchHub(second.url.href), { ok: false, error: "recovery" });
  assert.equal(h.current().hub, first);
  assert.equal(h.current().route, route);
  assert.deepEqual(h.events.slice(-3), ["recovery", "report:recovery", "end"]);
  assert.equal(h.saved.length, 0);
});

test("a probe failure leaves the existing window alone", async () => {
  const h = harness();
  h.failResolve();
  assert.deepEqual(await h.switcher.switchHub(second.url.href), { ok: false, error: "restored" });
  assert.equal(h.opens.length, 0);
  assert.equal(h.current().hub, first);
});

test("queued switches wait for rollback and preserve route candidates on the round trip", async () => {
  const h = harness();
  h.failures.add(second.url.href);
  const failed = h.switcher.switchHub(second.url.href);
  const same = h.switcher.switchHub(first.url.href);
  assert.deepEqual(await failed, { ok: false, error: "restored" });
  assert.deepEqual(await same, { ok: true });
  assert.equal(h.opens.length, 2);
  h.failures.clear();
  const away = h.switcher.switchHub(second.url.href);
  const back = h.switcher.switchHub(first.url.href);
  assert.deepEqual(await away, { ok: true });
  assert.deepEqual(await back, { ok: true });
  assert.equal(h.current().route, route);
  assert.equal(h.routes()[first.url.href], route);
  assert.deepEqual(h.events.slice(-10), ["start", "resolve", second.url.href, "persist", "end", "start", "resolve", first.url.href, "persist", "end"]);
});

test("per-hub routes round-trip through JSONStore with the legacy active route and reject mismatched entries", async t => {
  const dir = await mkdtemp(join(tmpdir(), "persona-hub-switch-"));
  t.after(() => rm(dir, { recursive: true, force: true }));
  const store = new JSONStore(join(dir, "desktop-state.json"));
  const otherRoute = buildSavedHubRoute({ primary: second, alt: [parseHubAddress("https://other-alternate.example/")] })!;
  await store.update({ hub: first.url.href, hubRoute: route });
  const legacy = await store.read<{ hubRoute: typeof route }>();
  let routes = savedHubRoutes({ broken: {}, [second.url.href]: route }, legacy!.hubRoute);
  assert.deepEqual(routes, { [first.url.href]: route });
  routes = savedHubRoutes(routes, otherRoute);
  await store.update({ hub: second.url.href, hubRoute: otherRoute, hubRoutes: routes });
  await store.update({ hub: first.url.href, hubRoute: route, hubRoutes: routes });
  const restored = await store.read<{ hub: string; hubRoute: typeof route; hubRoutes: typeof routes }>();
  assert.equal(restored!.hub, first.url.href);
  assert.deepEqual(restored!.hubRoute, route);
  assert.deepEqual(savedHubRoutes(restored!.hubRoutes), { [first.url.href]: route, [second.url.href]: otherRoute });
});

test("switch confirmation and recovery strings ship in all three desktop locales", async () => {
  const locales = join(import.meta.dirname, "..", "..", "src", "locales");
  for (const locale of ["en", "zh-Hans", "ja"] as const) {
    const raw = JSON.parse(await readFile(join(locales, `${locale}.json`), "utf8"));
    const strings = await loadStrings(locales, locale);
    for (const suffix of ["live_call", "live_recording", "live_detail", "live_switch", "invalid", "unavailable", "restored", "recovery", "failed"]) {
      assert.ok(raw[`switch_hub_${suffix}`]?.trim(), `${locale}: ${suffix}`);
      assert.equal(strings[`switch_hub_${suffix}`], raw[`switch_hub_${suffix}`]);
    }
  }
});
