# Choose a message format and trigger

## Markdown rich text sending

Use Markdown for lists, code blocks or labeled links. A bare URL or a name with
underscores can stay plain text. See [how formatting falls back](../../extensions/larkx/README.md#send-markdown-rich-text)
if the recipient sees an unformatted message.

## Pictures and files

A picture or file must be available on the computer running the hub. Text, a picture and
a file arrive as separate messages in that order. Check [attachment requirements](../../extensions/larkx/README.md#send-pictures-and-files)
before retrying a partial send.

In an `/agent` turn whose final answer is auto-posted back to the source chat, send a
picture or file with `larkx_send`/`larkx_send_dm` using only `image` or `file` and an empty
`text`; the written answer belongs in the final reply. The hub lets that textless media
call through its same-source duplicate guard and backfills the source message as `reply_to`
so the media lands in the same topic. A call that also carries text is refused with the
correct instruction. Guest/visitor turns (non-owner triggers) stay refused even for media;
the assistant-layer guest allowlist is the primary boundary and the guard is defense in
depth. This does not cover images embedded in the final answer itself: the larkx channel does
not declare `images_out`, and the local-image answer path is private-chat only.

## Reaction triggers

A reaction you choose can hand a message to the assistant using the same `larkx` channel routing, chat filters, and reply pipeline as `/agent` once its rule sets `reply_target` to `source_chat` (replacing the command prefix with your reaction, using the rule's `prompt` or the default context-based instruction when blank). Answers return to the original chat or topic with progress reactions and the AI disclosure suffix (subject to `agent_defaults.suffix` and registered `outbound_sender` overrides; top-level group reply overrides do not apply). Legacy `0.28.0–0.30.0` rules without `source_chat` stay schema-valid on upgrade and are paused until explicitly switched.
This is off until you [add a rule](../../extensions/larkx/README.md#hand-a-message-over-with-a-reaction-0280).

## Mentioning a paired Feishu bot

**Bot mention wake** (`bot_mention_wake`) defaults to `false`. To use it, turn it on in the extension’s channel settings, mention the paired Persona bot with Feishu’s mention picker, and include a question. The connector follows the group's invitation rules. If approval is needed, it sends a private status message and waits for a later mention after approval. Existing topic groups and native bot commands keep their normal handling.

Feishu may omit the open chat ID until the bot joins. The connector can invite it using the group's existing numeric ID. The hub uses the official mention event or an exact match in the owner's authorized group history to reply to the original message. Without that history grant, the hub can send one group reply if the group name unambiguously identifies an eligible chat.

For external integrations, set `mention_hook_targets` to one JSON object per line, for example `{"app_id":"cli_example","url":"https://example.com/hook"}`. A numeric `chatter_id` can also identify a verified bot. Configure the command-hook signing secret. Remote targets must share the origin of `command_hook_url`; local HTTP targets are accepted. The signed payload uses `trigger: "mention"` and includes the original message and group identifiers, sender, bot identity and extracted question.

## Command hooks

A configured command in your own new message can send the command to an external service
instead of the assistant. Review the destination before including private information.
[Trusted senders](../../extensions/larkx/README.md#trusted-sender-rules-080) cannot trigger your own command hooks.

For receivers, the [JSON payload](../../extensions/larkx/src/larkx_persona/connector.py) includes the
command, text and message details. It can include a quoted message and recent context.
Verify `X-Larkx-Signature` when a shared secret is configured and deduplicate by `delivery_id`.
Ordinary delivery can retry up to three times after a connection failure, timeout, HTTP 429 or 5xx.
A target configured to [reply to the command](../../extensions/larkx/src/larkx_persona/hooks.py) gets one attempt.
