Ranked by importance, relevance, recency. Retention recording_text_days/minutes_days (forever by default).{{template "shared/mcp_language" .}}

```json
{
  "type": "object",
  "required": ["kind"],
  "properties": {
    "kind": {
      "type": "string",
      "enum": ["projects", "chats", "people", "docs", "meetings", "events", "recordings", "topics"]
    },
    "tag": {
      "type": "string"
    },
    "include_provenance": {
      "type": "boolean",
      "default": false
    },
    "include_untitled": {
      "type": "boolean"
    },
    "group": {
      "type": "string",
      "enum": ["domain"],
      "description": "Topics only: group by domain, else top-level ancestor; headers show name and count."
    },
    "body_state": {
      "type": "array",
      "items": {
        "type": "string",
        "pattern": "^(complete|pending_sync|truncated|denied_permission|restricted_l4|unsupported_type|no_minutes|not_found|too_large)?$"
      },
      "description": "Docs/meetings/events."
    },
    "limit": {
      "type": "integer",
      "description": "Default 30."
    }
  }
}
```
