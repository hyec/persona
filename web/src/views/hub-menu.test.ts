// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../i18n";
import { switchURL, type SavedHub } from "../lib/hubs";
import { goToHub, hubMenuItems } from "./hub-menu";

const mocks = vi.hoisted(() => ({ toast: vi.fn() }));
vi.mock("../ui/atoms", () => ({ toast: mocks.toast }));

const hub: SavedHub = { url: "https://hub.example.com/team", label: "Other server" };
const current: SavedHub = { url: "https://current.example.com" };
const hubs = [current, hub];
const targetUrl = "https://hub.example.com/team/#hubs=saved";
const fallback = () => t("lib-api.hub_unavailable", { detail: t("hubs.switch") });

function desktop(switchHub: ReturnType<typeof vi.fn>) {
  vi.stubGlobal("personaDesktop", { switchHub });
}

beforeEach(() => {
  mocks.toast.mockReset();
  vi.stubGlobal("personaDesktop", undefined);
  vi.stubGlobal("location", { href: current.url });
  localStorage.clear();
});
afterEach(() => vi.unstubAllGlobals());

describe("goToHub", () => {
  it("prefers custom navigation to the desktop bridge and preserves its promise", async () => {
    const switchHub = vi.fn();
    desktop(switchHub);
    const result = Promise.resolve("custom navigation");
    const navigateTo = vi.fn(() => result);
    const buildSwitchURL = vi.fn(() => targetUrl);
    expect(goToHub(hub, { hubs: () => hubs, buildSwitchURL, navigateTo })).toBe(result);
    await result;
    expect(buildSwitchURL).toHaveBeenCalledWith(hub.url, hubs);
    expect(navigateTo).toHaveBeenCalledWith(targetUrl, hub);
    expect(switchHub).not.toHaveBeenCalled();
    expect(location.href).toBe(current.url);
  });

  it.each([{ ok: true }, { ok: false, cancelled: true }])("resolves desktop success or cancellation: %j", async (result) => {
    const switchHub = vi.fn().mockResolvedValue(result);
    desktop(switchHub);
    await expect(goToHub(hub, { hubs })).resolves.toBeUndefined();
    expect(switchHub).toHaveBeenCalledWith(switchURL(hub.url, hubs));
    expect(location.href).toBe(current.url);
    expect(mocks.toast).not.toHaveBeenCalled();
  });

  it.each([undefined, "", "   ", "Could not open the server"])("rejects desktop failure with an explanation: %j", async (error) => {
    desktop(vi.fn().mockResolvedValue({ ok: false, error }));
    await expect(goToHub(hub, { hubs })).rejects.toThrow(error?.trim() || fallback());
    expect(location.href).toBe(current.url);
  });

  it("propagates bridge rejection", async () => {
    const error = new Error("Bridge disconnected");
    desktop(vi.fn().mockRejectedValue(error));
    await expect(goToHub(hub, { hubs })).rejects.toBe(error);
    expect(location.href).toBe(current.url);
  });

  it.each([undefined, {}])("keeps browser and older desktop navigation: %j", (bridge) => {
    vi.stubGlobal("personaDesktop", bridge);
    localStorage.setItem("persona.hubs", JSON.stringify(hubs));
    const expected = switchURL(hub.url, hubs);
    expect(goToHub(hub)).toBeUndefined();
    expect(location.href).toBe(expected);
  });
});


describe("hubMenuItems", () => {
  it("preserves menu rows and handles a synchronous custom switch", async () => {
    const onSwitch = vi.fn();
    const items = hubMenuItems(hubs, { current: () => current.url, onSwitch });
    expect(items).toHaveLength(1);
    expect(items[0]).toMatchObject({ key: `hub:${hub.url}`, label: hub.label, hint: t("hubs.switch"), divider: true });
    await items[0].onSelect?.();
    expect(onSwitch).toHaveBeenCalledWith(hub);
    expect(mocks.toast).not.toHaveBeenCalled();
  });

  it.each([false, true])("consumes custom switch failures, synchronous: %j", async (sync) => {
    const error = new Error("Could not switch servers");
    const onSwitch = () => { if (sync) throw error; return Promise.reject(error); };
    await expect(hubMenuItems(hubs, { current: current.url, onSwitch })[0].onSelect?.()).resolves.toBeUndefined();
    expect(mocks.toast).toHaveBeenCalledWith(error.message, "error");
  });

  it("consumes default desktop failure and shows a localized fallback", async () => {
    desktop(vi.fn().mockResolvedValue({ ok: false }));
    await expect(hubMenuItems(hubs, { current: current.url, hubs })[0].onSelect?.()).resolves.toBeUndefined();
    expect(mocks.toast).toHaveBeenCalledWith(fallback(), "error");
  });

  it.each([{ ok: true }, { ok: false, cancelled: true }])("keeps desktop success and cancellation silent: %j", async (result) => {
    desktop(vi.fn().mockResolvedValue(result));
    await hubMenuItems(hubs, { current: current.url, hubs })[0].onSelect?.();
    expect(mocks.toast).not.toHaveBeenCalled();
  });

  it("consumes custom navigation rejection", async () => {
    const navigateTo = vi.fn().mockRejectedValue(new Error("Navigation failed"));
    await hubMenuItems(hubs, { current: current.url, hubs, navigateTo })[0].onSelect?.();
    expect(mocks.toast).toHaveBeenCalledWith("Navigation failed", "error");
  });
});
