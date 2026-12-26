// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vitest";
import { getComposerImages, setComposerImages } from "./composer-images";
import {
  askOnTheSide,
  ASSISTANT_ASIDE_FEATURE,
  ASSISTANT_ASIDE_IMAGES_FEATURE,
  canAskOnTheSide,
  canAskOnTheSideWithImages,
  isAside,
  restoreSideDraft,
  SIDE_CHAT_FEATURE,
  SIDE_CHAT_IMAGES_FEATURE,
  sideChatPath,
  sideParentOf,
} from "./side-chat";
import type { Session } from "./types";

afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
});

const agent = { machine_id: "m", session_id: "s", status: "working", agent: "agy" } as Session;

describe("canAskOnTheSide", () => {
  it("offers it for an Agent session, running or not, on a hub that has the feature", () => {
    expect(canAskOnTheSide(agent, [SIDE_CHAT_FEATURE])).toBe(true);
    expect(canAskOnTheSide({ ...agent, agent: "codex", status: "idle" }, [SIDE_CHAT_FEATURE])).toBe(true);
  });
  it("never on a hub without it, or before the hub said what it has", () => {
    expect(canAskOnTheSide(agent, ["sessions_side_fold"])).toBe(false);
    expect(canAskOnTheSide(agent, [])).toBe(false);
    expect(canAskOnTheSide(undefined, [SIDE_CHAT_FEATURE])).toBe(false);
  });
  it("never for an Assistant chat without the aside feature, a subagent, an archived or starting session", () => {
    for (const s of [{ assistant: true }, { is_subagent: true }, { archived: true }, { starting: true }, { session_id: "s@sub" }]) {
      expect(canAskOnTheSide({ ...agent, ...s } as Session, [SIDE_CHAT_FEATURE])).toBe(false);
    }
  });
});

const conv = { machine_id: "m", session_id: "c", status: "idle", assistant: true } as Session;
const info = { main: "main", background_supervisor: "bg" };

describe("canAskOnTheSide for a Persona conversation", () => {
  it("offers it on a hub with assistant_aside, the main chat and any other of the user's", () => {
    expect(canAskOnTheSide(conv, [ASSISTANT_ASIDE_FEATURE], info)).toBe(true);
    expect(canAskOnTheSide({ ...conv, session_id: "main" }, [ASSISTANT_ASIDE_FEATURE], info)).toBe(true);
    expect(canAskOnTheSide({ ...conv, origin: "user" }, [ASSISTANT_ASIDE_FEATURE], info)).toBe(true);
  });
  it("never on a hub that has only the Agents' side sessions", () => {
    expect(canAskOnTheSide(conv, [SIDE_CHAT_FEATURE], info)).toBe(false);
  });
  it("never for a guest's, the Inbox's, the background supervisor, a space's or a side chat itself", () => {
    for (const s of [{ guest: true }, { origin: "inbox" }, { session_id: "bg" }, { space: "health" }, { origin: "aside", folded_as: "side" as const, folded_under: "main" }, { archived: true }, { starting: true }]) {
      expect(canAskOnTheSide({ ...conv, ...s } as Session, [ASSISTANT_ASIDE_FEATURE, SIDE_CHAT_FEATURE], info)).toBe(false);
    }
  });
});

describe("sideChatPath", () => {
  it("asks the manager for a Persona conversation's, the node through fork for an Agent's", () => {
    expect(sideChatPath({ ...conv, session_id: "c 1" })).toBe("/assistant/conversations/c%201/aside");
    expect(sideChatPath(agent)).toMatch(/\/fork$/);
  });
});

describe("isAside", () => {
  it("is a Persona conversation opened as a side chat", () => {
    expect(isAside({ ...conv, origin: "aside" })).toBe(true);
    expect(isAside({ origin: "aside" })).toBe(true);
    expect(isAside(conv)).toBe(false);
    expect(isAside({ ...agent, assistant: false, origin: "aside" })).toBe(false);
    expect(isAside(undefined)).toBe(false);
  });
});

describe("sideParentOf", () => {
  it("is the row the session folds under, else the session", () => {
    expect(sideParentOf(agent)).toBe("s");
    expect(sideParentOf({ ...agent, folded_under: "lead", folded_as: "side" })).toBe("lead");
    expect(sideParentOf({ ...conv, origin: "aside", folded_under: "main", folded_as: "side" })).toBe("main");
  });
});

describe("canAskOnTheSideWithImages", () => {
  it("checks session_side_images for Agent sessions and assistant_aside_images for Assistant conversations", () => {
    expect(canAskOnTheSideWithImages(agent, [SIDE_CHAT_FEATURE, SIDE_CHAT_IMAGES_FEATURE])).toBe(true);
    expect(canAskOnTheSideWithImages(agent, [SIDE_CHAT_FEATURE, ASSISTANT_ASIDE_IMAGES_FEATURE])).toBe(false);
    expect(canAskOnTheSideWithImages(conv, [ASSISTANT_ASIDE_FEATURE, ASSISTANT_ASIDE_IMAGES_FEATURE])).toBe(true);
    expect(canAskOnTheSideWithImages(conv, [ASSISTANT_ASIDE_FEATURE, SIDE_CHAT_IMAGES_FEATURE])).toBe(false);
    expect(canAskOnTheSideWithImages(undefined, [SIDE_CHAT_IMAGES_FEATURE, ASSISTANT_ASIDE_IMAGES_FEATURE])).toBe(false);
  });
});

describe("askOnTheSide with images", () => {
  it("serializes images for both text+image and image-only Agent and Assistant side chats", async () => {
    const calls: { url: string; body: Record<string, unknown> }[] = [];
    vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
      calls.push({ url, body: JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown> });
      return new Response(JSON.stringify({ session_id: "side-1" }), { headers: { "Content-Type": "application/json" } });
    }));
    const img = { mime: "image/png", data: "iVBORw0KGgo=" };

    await askOnTheSide(agent, "  Explain this ", "en", "req-1", [img]);
    await askOnTheSide(conv, "", "zh-Hans", "req-2", [img]);
    await askOnTheSide(agent, "text only", "en", "req-3", []);

    expect(calls[0]!.url).toContain("/sessions/m/s/fork");
    expect(calls[0]!.body).toEqual({ side: true, text: "Explain this", images: [img], lang: "en", client_msg_id: "req-1" });
    expect(calls[1]!.url).toContain("/assistant/conversations/c/aside");
    expect(calls[1]!.body).toEqual({ text: "", images: [img], lang: "zh-Hans", client_msg_id: "req-2" });
    expect(calls[2]!.body).toEqual({ side: true, text: "text only", lang: "en", client_msg_id: "req-3" });
    expect("images" in calls[2]!.body).toBe(false);
  });
});

describe("restoreSideDraft", () => {
  it("restores both text and images for an unmounted side session on send_error", () => {
    vi.stubGlobal("URL", { ...URL, createObjectURL: vi.fn(() => "blob:test-image"), revokeObjectURL: vi.fn() });
    const key = "mac/side-recover";
    const img = { mime: "image/jpeg", data: btoa("img-bytes") };
    restoreSideDraft(key, "retry question", [img]);
    expect(localStorage.getItem(`draft:${key}`)).toBe("retry question");
    const imgs = getComposerImages(key);
    expect(imgs).toHaveLength(1);
    expect(imgs[0]).toMatchObject({ name: "image-1.jpg", mime: "image/jpeg", data: img.data });
    setComposerImages(key, []);
  });
});
