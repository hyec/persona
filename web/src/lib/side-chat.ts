// "Ask on the side…" (#19005; docs/web/web.md "Side sessions"): a side chat of an Agent session, the way the Claude app's
// side chat works. The hub's node forks the session (or starts one of the same agent in its folder with a record of its
// conversation), sends the question there and folds the new session under this one as a side; the chat shows it in its
// Side sessions panel (lib/side-panel.ts). The session itself is left alone, a turn it is running included.
//
// A Persona conversation's side chat (an "aside", docs/assistant/assistant.md): the manager opens a read-only assistant
// conversation that reads the parent's context, folds it under the parent the same way (`folded_as: "side"`) and marks
// it `origin: "aside"`; it is in no list of its own, only in the parent's Side sessions panel.
import { api, enc, sessionPath } from "./api";
import { isBackgroundSupervisor } from "./background-supervisor";
import { fromDraftImage, setComposerImages } from "./composer-images";
import { ASIDE_ORIGIN, isAside } from "./conversation-origin-reads";
import { sendDraft, type DraftQuote } from "./drafts";
import { onDemand } from "./on-demand";
import { hubHas } from "./store";
import type { AssistantInfo, Session } from "./types";

export const loadSideQuestionTabs = onDemand(() => import("./side-question-tabs")).load;

export async function openSideQuestion(session: Session, quote?: DraftQuote, question?: string) {
  return (await loadSideQuestionTabs()).openSideQuestion(session, quote, question);
}

export function btwQuestion(text: string): string | undefined {
  const match = /^\/btw(?:\s+([\s\S]*))?$/i.exec(text.trim());
  return match ? (match[1] ?? "").trim() : undefined;
}

/** The hub takes `side` on POST …/fork (server/internal/proto/features_session_side.go). */
export const SIDE_CHAT_FEATURE = "session_side";
/** The hub takes `images` (with or without `text`) on `side` requests to POST …/fork. */
export const SIDE_CHAT_IMAGES_FEATURE = "session_side_images";
/** The hub takes POST /assistant/conversations/{id}/aside. */
export const ASSISTANT_ASIDE_FEATURE = "assistant_aside";
/** The hub's connected managers take `images` (with or without `text`) on POST /assistant/conversations/{id}/aside. */
export const ASSISTANT_ASIDE_IMAGES_FEATURE = "assistant_aside_images";
export { ASIDE_ORIGIN, isAside };

export interface SideChatImage {
  mime: string;
  data: string;
}

/** Whether `s` can carry images on the first turn of a side chat on a hub with `features`. */
export function canAskOnTheSideWithImages(s: Session | undefined, features: string[]): boolean {
  if (!s) return false;
  return hubHas(features, s.assistant ? ASSISTANT_ASIDE_IMAGES_FEATURE : SIDE_CHAT_IMAGES_FEATURE);
}

/** Whether the chat of `s` offers "Ask on the side…": an Agent session (no subagent), listed and not archived or still
 *  starting, on a hub that has the feature. The node may still refuse (an older node: 409 side_unsupported), which the
 *  dialog says. A Persona conversation on a hub with `assistant_aside`: not a guest's, the Inbox's, the background
 *  supervisor (`assistant`, the hub's assistant info), a space's (health) or a side chat itself; the manager may still
 *  refuse (409 aside_unsupported). */
export function canAskOnTheSide(s: Session | undefined, features: string[], assistant?: Pick<AssistantInfo, "background_supervisor" | "main"> | null): boolean {
  if (!s || s.archived || s.starting || s.unlisted) return false;
  if (s.assistant) {
    return hubHas(features, ASSISTANT_ASIDE_FEATURE) && !s.guest && !s.space && s.origin !== "inbox" && !isAside(s)
      && !isBackgroundSupervisor(assistant, s.session_id);
  }
  if (!hubHas(features, SIDE_CHAT_FEATURE)) return false;
  return !s.is_subagent && !s.session_id.includes("@");
}

/** The longest question the node takes, in characters (node/fork_side.go sideTextCap). */
export const SIDE_TEXT_MAX = 32000;

export interface SideChatResult {
  session_id: string;
  /** The side was made but its question did not go in (node/fork_side.go sideResult). */
  send_error?: string;
}

/** Where a side chat of `s` is asked for: a Persona conversation's manager, else its node through the hub's fork. */
export function sideChatPath(s: Pick<Session, "machine_id" | "session_id" | "assistant">): string {
  return s.assistant ? `/assistant/conversations/${enc(s.session_id)}/aside` : `${sessionPath(s.machine_id, s.session_id)}/fork`;
}

/** Opens a side chat of `s` with `text` and optional `images` as its first turn; `lang` is the interface language the note's title is in. */
export function askOnTheSide(
  s: Session,
  text: string,
  lang: string,
  requestId?: string,
  images?: readonly SideChatImage[],
): Promise<SideChatResult> {
  const id = typeof crypto !== "undefined" && "randomUUID" in crypto ? crypto.randomUUID() : `side-${Date.now()}`;
  const body = {
    text: text.trim(),
    ...(images?.length ? { images } : {}),
    lang,
    client_msg_id: requestId ?? id,
  };
  return api<SideChatResult>(sideChatPath(s), { method: "POST", json: s.assistant ? body : { side: true, ...body } });
}

/** Restores an unsent first-turn side question (text and images) into the newly opened side session's draft. */
export function restoreSideDraft(targetKey: string, text: string, images?: readonly SideChatImage[]): void {
  if (text) sendDraft(targetKey, { type: "replace", text });
  if (images?.length) {
    setComposerImages(targetKey, images.map((img, index) => fromDraftImage({
      name: `image-${index + 1}.${img.mime.split("/")[1]?.replace("jpeg", "jpg") || "png"}`,
      mime: img.mime,
      data: img.data,
    })));
  }
}

/** The row whose Side sessions panel the new side shows in: the one this session folds under, else itself. */
export function sideParentOf(s: Session): string {
  return s.folded_under || s.session_id;
}
