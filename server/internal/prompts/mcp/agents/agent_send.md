{{if .Sota}}Send a message/user attachment to an existing Agent. Resume with `resume`+`resume_why`; discover `agent_send_advanced` for new work, handoffs, approvals, waits.

```json
{
  "type": "object",
  "required": ["machine", "session_id", "text"],
  "properties": {
    "machine": {"type": "string"},
    "session_id": {"type": "string"},
    "text": {"type": "string"},
    "resume": {"type": "boolean"},
    "resume_why": {"type": "string", "description": "Reason shown to the user."},
    "attachments": {"type": "array", "maxItems": 8, "items": {"type": "string"}, "description": "Absolute paths of attachments from this conversation."}
  },
  "additionalProperties": false
}
```{{else}}Send the request; busy Agents may queue it. Give task with done_when for new work, or again to an Agent already on your open task. Your task keeps its title and updates criteria. For part_of or after use task_plan. Omit task for replies; same-feature follow-ups use this Agent. Failed sends create no task. /exit or /quit stops and keeps the tab.

dialog_open: retry with dismiss_notice only when Enter alone closes it; permissions/pickers: tell the user or use interaction_answer.

Resume stopped Agents with resume and resume_why (owner/exit stops need the owner). For `handoff`, give a commit `head` or, for a non-code stage, an `artifact_ref`; one is required and the receiver confirms it. A node ack starts the result wait. Give `todo_id` with resume to return a stopped Agent to its own to-do.

`wait_seconds` observes ≤50s after dispatch, inline: completed(this input's reply), question(pending interaction_id), timeout/cancelled/unavailable/interrupted/failed, known input/session ids. Never answers questions, accepts tasks, resends, cancels. task_review supervision applies. Older nodes time out (no wrong reply).{{template "shared/mcp_language" .}}

```json
{
  "type": "object",
  "required": ["machine", "session_id", "text"],
  "properties": {
    "communication_scope": {"type":"object","description":"Main-only approval request; no dispatch"},
    "communication_authorization_id": {"type":"string"},
    "wait_seconds": {
      "type": "integer",
      "minimum": 0,
      "description": "0/omitted: normal receipt"
    },
    "machine": {
      "type": "string"
    },
    "session_id": {
      "type": "string"
    },
    "text": {
      "type": "string"
    },
    "inbox_item": {
      "type": "string",
      "description": "Inbox ID to link to the task"
    },
    "resume": {
      "type": "boolean",
      "description": "resume with its context; text is its first message"
    },
    "resume_why": {
      "type": "string",
      "description": "shown to the user"
    },
    "todo_id": {
      "type": "string",
      "description": "with resume: the stopped Agent's open unassigned or done to-do to re-link (done reopens after owner confirmation); omit for task adoption"
    },
    "dismiss_notice": {
      "type": "boolean",
      "description": "Press Enter first to close an \"Enter to continue\" notice; other dialogs still refuse the send"
    },
    "attachments": {
      "type": "array",
      "maxItems": 8,
      "items": { "type": "string" },
      "description": "absolute paths of the user's pictures/files from this conversation; copied to the agent and appended to its message; others refused"
    },
    "handoff": {
      "type": "object",
      "required": ["todo_id", "receiving_todo_id", "check", "until"],
      "additionalProperties": false,
      "properties": {
        "todo_id": { "type": "string" },
        "receiving_todo_id": { "type": "string" },
        "head": { "type": "string", "description": "Full candidate commit ID" },
        "artifact_ref": { "type": "string", "description": "URL or path of the verified artifact; non-code stages, instead of head" },
        "stage": { "type": "string", "description": "research, proposal, docs, review, configuration, ..." },
        "summary": { "type": "string", "description": "what the gate covers, briefly" },
        "deliverables": { "type": "array", "maxItems": 8, "items": { "type": "string" } },
        "open_risks": { "type": "array", "maxItems": 8, "items": { "type": "string" } },
        "check": { "type": "string" },
        "until": { "type": "string", "description": "Duration or RFC 3339 deadline" }
      }
    },
    "task": {
      "type": ["object", "null"],
      "description": "new work: make it your supervised task first (main or a lead); null for a reply",
      "additionalProperties": false,
      "properties": {
        "title": {
          "type": "string",
          "description": "{{if eq .Lang "en"}}the task in a short line (English, under 20 characters){{else if eq .Lang "ja"}}短いタスク名（日本語、20文字未満）{{else}}the task in a short line (Chinese, under 20 characters){{end}}"
        },
        "done_when": {
          "type": "array",
          "maxItems": 6,
          "items": { "type": "string" },
          "description": "checkable results (a merged PR, a sheet's link, the live system's answer)"
        },
        "expect_minutes": {
          "type": "integer",
          "description": "minutes from now; longer without progress counts as stuck"
        }
      }
    }
  }
}
```{{end}}
