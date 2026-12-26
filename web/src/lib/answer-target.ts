// Whether a card can be answered from this page, and why not. Read by the cards and by what answers them, which load
// after the first screen; lib/format.ts is on it.
import { lookupActiveDescriptor } from "./driver-store";
import { sessionCan } from "./format";
import type { Interaction, Session } from "./types";

type AnswerTarget = Pick<Interaction, "session_id"> & Partial<Pick<Interaction,
  "machine_id" | "kind" | "agent" | "tool_name" | "questions" | "terminal_only" | "answer_in" | "question_source_unavailable">>;

/** The app that alone takes a card's answer, where this page knows it and draws the card to read (Interactions.tsx);
 *  undefined for every other card, one of an app a later hub names among them (locked, "answer it on the computer"). */
export function cardToRead(ix: Pick<Interaction, "terminal_only" | "answer_in">): "orca" | undefined {
  return ix.terminal_only && ix.answer_in === "orca" ? "orca" : undefined;
}

/** Whether an interaction is a driver's native async question (`request_user_input_async`), resolved via capability ->
 *  driver descriptor -> legacy Codex predicate. */
export function isNativeAsyncQuestion(
  ix: Partial<Pick<Interaction, "kind" | "agent" | "tool_name">>,
  session?: Pick<Session, "machine_id" | "agent" | "launcher" | "source_kind" | "driver" | "capabilities">,
): boolean {
  if (ix.kind !== "question" || ix.tool_name !== "request_user_input_async") return false;
  if (typeof session?.capabilities?.native_async_question === "boolean") return session.capabilities.native_async_question;
  const live = lookupActiveDescriptor(session ? { ...session, agent: ix.agent || session.agent } : ix.agent);
  if (live) {
    const kinds = live.behaviors?.transcript_kinds;
    return live.protocol === "app-server" || Boolean(kinds?.includes("codex-rollout") || kinds?.includes("codex-sqlite"));
  }
  return ix.agent === "codex";
}

/** Desktop Codex (and compatible drivers advertising native async questions) can receive an async answer through its
 *  message route even when it has no approval channel. */
export function interactionCanAnswer(ix: AnswerTarget, session: Session | undefined): boolean {
  if (ix.terminal_only || ix.question_source_unavailable) return false;
  const native = isNativeAsyncQuestion(ix, session);
  if (native && (session?.is_subagent || session?.parent_thread_id || session?.source_kind === "identity_conflict")) return false;
  if (ix.session_id === "" || sessionCan(session, "approve")) return true;
  return Boolean(session?.capabilities?.answer_questions && sessionCan(session, "send")
    && ix.machine_id === session.machine_id && ix.session_id === session.session_id
    && native && ix.questions?.length);
}

/** A dialog only its terminal answers (Codex's hook review): this page can still leave it to the computer, which takes
 *  the card away and presses no key. Not a card another app answers (`answer_in`): that app ends it. */
export function handsBackOnly(ix: Partial<Pick<Interaction, "kind" | "terminal_only" | "answer_in">>): boolean {
  return ix.kind === "screen" && Boolean(ix.terminal_only) && !ix.answer_in;
}

/** Why this page can't answer a card (#7497), as iOS (#6868) and Android (`approvalBlockedReason`) say it: null when it
 *  can; "attach" when linking the session live would let it (a Codex thread Persona hasn't joined yet); else "computer",
 *  an unknown session included. */
export function answerBlock(ix: AnswerTarget, session: Session | undefined): "attach" | "computer" | null {
  if (interactionCanAnswer(ix, session)) return null;
  if (ix.terminal_only || ix.question_source_unavailable) return "computer";
  return sessionCan(session, "attach") ? "attach" : "computer";
}
