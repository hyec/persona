package agyinput

import (
	"bytes"
	"encoding/json"
	"strings"

	agytext "github.com/nwverse/persona/server/internal/node/agyfulltext"
	"github.com/nwverse/persona/server/internal/node/agyplan"
	"github.com/nwverse/persona/server/internal/transcript"
)

// ToolInput normalizes an Antigravity tool call name and arguments the same way as the companion projection.
var toolNames = map[string]string{
	"exit_plan_mode": "ExitPlanMode",
	"run_command":    "Bash", "view_file": "Read", "read_file": "Read", "write_to_file": "Write", "write_file": "Write",
	"replace_file_content": "Edit", "multi_replace_file_content": "MultiEdit", "edit_file": "Edit", "notebook_edit": "NotebookEdit",
	"grep_search": "Grep", "find_by_name": "Glob",
	"search_web": "WebSearch", "read_url_content": "WebFetch", "ask_question": "AskUserQuestion", "invoke_subagent": "Agent",
	"bash": "Bash", "read": "Read", "write": "Write", "edit": "Edit", "multi_edit": "MultiEdit", "ls": "LS", "grep": "Grep", "glob": "Glob",
	"web_fetch": "WebFetch", "web_search": "WebSearch", "todo_write": "TodoWrite",
}

// agyDecodeArgString decodes one JSON string, closing a clipped prefix after
// dropping any escape the exporter cut in half.
func decodeArgString(value string, clipped bool) (string, bool) {
	if !strings.HasPrefix(value, `"`) {
		return "", false
	}
	if clipped {
		if slash := strings.LastIndexByte(value, '\\'); slash >= 0 {
			escape := value[slash+1:]
			if escape == "" || strings.HasPrefix(escape, "u") && len(escape) < 5 {
				start := slash
				for start > 0 && value[start-1] == '\\' {
					start--
				}
				if (slash-start)%2 == 0 {
					value = value[:slash]
				}
			}
		}
		value += `"`
	}
	var decoded string
	err := json.Unmarshal([]byte(value), &decoded)
	return decoded, err == nil
}

// agyNormalizeArgValue copies the arguments so a failed decode leaves the original
// call available. Older exports can contain literal quotes in plain arguments.
func normalizeArgValue(v any, truncated, encoded bool) (any, bool) {
	switch v := v.(type) {
	case string:
		head, tail, omitted := v, "", 0
		if truncated {
			head, tail, omitted = agytext.ArgPreview(v)
		}
		if encoded {
			if decoded, ok := decodeArgString(head, omitted > 0); ok {
				if omitted > 0 {
					// The missing text and any retained suffix are counted in encoded bytes.
					return decoded + transcript.ApproximateClipNote(len(decoded)+omitted+len(tail)), true
				}
				return decoded, true
			}
			// Compact exports also JSON-encode non-string values (e.g. "1", "true", "null", "[...]").
			if omitted == 0 {
				var value any
				if err := json.Unmarshal([]byte(head), &value); err == nil {
					return value, true
				}
			}
			return nil, false
		}
		if omitted > 0 {
			return head + transcript.ClipNote(len(head)+omitted+len(tail)), true
		}
	case []any:
		out := make([]any, len(v))
		for i, elem := range v {
			normalized, ok := normalizeArgValue(elem, truncated, encoded)
			if !ok {
				return nil, false
			}
			out[i] = normalized
		}
		return out, true
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, elem := range v {
			normalized, ok := normalizeArgValue(elem, truncated, encoded)
			if !ok {
				return nil, false
			}
			out[k] = normalized
		}
		return out, true
	}
	return v, true
}

func hasNonNilKey(m map[string]any, keys ...string) bool {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			return true
		}
	}
	return false
}

func firstStringField(m map[string]any, keys ...string) (string, bool) {
	for _, k := range keys {
		if s, ok := m[k].(string); ok {
			return s, true
		}
	}
	return "", false
}

func normalizeMultiEdits(raw any) ([]any, bool) {
	v := raw
	for i := 0; i < 3; i++ {
		s, ok := v.(string)
		if !ok {
			break
		}
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			return nil, false
		}
		var parsed any
		if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
			return nil, false
		}
		v = parsed
	}
	items, ok := v.([]any)
	if !ok {
		return nil, false
	}
	out := make([]any, 0, len(items))
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, false
		}
		oldStr, hasOld := firstStringField(m, "TargetContent", "Target", "old_string")
		newStr, hasNew := firstStringField(m, "ReplacementContent", "Replacement", "new_string")
		if !hasOld && !hasNew {
			return nil, false
		}
		out = append(out, map[string]any{
			"old_string": oldStr,
			"new_string": newStr,
		})
	}
	return out, true
}

func normalizeMultiEditArgs(args map[string]any) {
	for _, key := range []string{"edits", "Edits", "ReplacementChunks"} {
		v, ok := args[key]
		if !ok || v == nil {
			continue
		}
		if edits, ok := normalizeMultiEdits(v); ok {
			delete(args, "ReplacementChunks")
			delete(args, "Edits")
			args["edits"] = edits
		}
		return
	}
}

func ToolInput(name string, raw json.RawMessage, truncated bool) (string, json.RawMessage) {
	if name == "" {
		name = "tool"
	}
	base := strings.TrimPrefix(strings.TrimSpace(name), "default_api:")
	appName := toolNames[base]
	if appName == "" {
		appName = name
	}
	if raw = bytes.TrimSpace(raw); len(raw) > 0 && raw[0] == '[' {
		// Kept as an array, as the companion does; one too long to send is bounded like any other input, under "args".
		wrapped := append(append([]byte(`{"args":`), raw...), '}')
		if clipped := transcript.ClipToolInput(wrapped); len(clipped) < len(wrapped) {
			return appName, clipped
		}
		return appName, raw
	}
	args, ok := agytext.DecodeToolArgs(raw)
	if !ok {
		return appName, json.RawMessage("{}")
	}
	// The compact export wraps every string argument in a JSON string literal.
	// Decode only when the whole call fits that format.
	if decoded, ok := normalizeArgValue(args, truncated, true); ok {
		args = decoded.(map[string]any)
	} else if truncated {
		preview, _ := normalizeArgValue(args, true, false)
		args = preview.(map[string]any)
	}
	if mappedName, mappedArgs, ok := agyplan.MapTool(name, args); ok {
		encoded, _ := json.Marshal(mappedArgs)
		return mappedName, transcript.ClipToolInput(encoded)
	}
	// Keep the arguments outside the alias mapping, including the model-authored toolSummary.
	// The canonical keys and legacy description keep their existing precedence for older clients.
	take := func(keys ...string) any {
		var value any
		for _, key := range keys {
			if value == nil {
				value = args[key]
			}
			delete(args, key)
		}
		if value == nil {
			return ""
		}
		return value
	}
	switch base {
	case "run_command":
		args["command"] = take("CommandLine", "command")
		legacyDescription := args["Cwd"]
		if args["Cwd"] != nil || args["cwd"] != nil {
			args["cwd"] = take("Cwd", "cwd")
		}
		if summary := args["toolSummary"]; summary != nil {
			args["description"] = summary
		} else if legacyDescription != nil {
			args["description"] = legacyDescription
		} else if args["description"] == nil {
			args["description"] = ""
		}
	case "view_file", "read_file":
		args["file_path"] = take("AbsolutePath", "Path", "file_path")
	case "write_to_file", "write_file":
		args["file_path"] = take("TargetFile", "Path", "file_path")
		args["content"] = take("CodeContent", "Content", "content")
	case "replace_file_content", "edit_file":
		args["file_path"] = take("TargetFile", "Path", "file_path")
		if base == "edit_file" &&
			!hasNonNilKey(args, "TargetContent", "Target", "old_string", "ReplacementContent", "Replacement", "new_string") &&
			hasNonNilKey(args, "Edits", "edits") {
			for _, k := range []string{"TargetContent", "Target", "old_string", "ReplacementContent", "Replacement", "new_string"} {
				delete(args, k)
			}
			appName = "MultiEdit"
			normalizeMultiEditArgs(args)
		} else {
			args["old_string"] = take("TargetContent", "Target", "old_string")
			args["new_string"] = take("ReplacementContent", "Replacement", "new_string")
		}
	case "multi_replace_file_content":
		args["file_path"] = take("TargetFile", "Path", "file_path")
		normalizeMultiEditArgs(args)
	case "notebook_edit":
		args["notebook_path"] = take("notebook_path", "NotebookPath", "TargetFile", "Path", "file_path")
	case "grep_search":
		args["pattern"] = take("Query", "Pattern", "pattern")
		args["path"] = take("SearchPath", "Path", "path")
	case "find_by_name":
		args["pattern"] = take("Pattern", "pattern")
		args["path"] = take("SearchDirectory", "Path", "path")
	case "search_web":
		args["query"] = take("query", "Query")
	case "read_url_content":
		args["url"] = take("Url", "url")
	case "invoke_subagent":
		description := args["toolSummary"]
		for _, key := range []string{"description", "Role", "TypeName"} {
			if description == nil || description == "" {
				description = args[key]
			}
		}
		if description == nil || description == "" {
			description = "subagent"
		}
		// An absent Subagents field renders as an empty prompt. The companion JSON-encodes its empty fallback.
		prompt := take("Subagents", "Prompt", "prompt")
		if _, ok := prompt.(string); !ok {
			encoded, _ := json.Marshal(prompt)
			prompt = string(encoded)
		}
		args["description"], args["prompt"] = description, prompt
	}
	encoded, _ := json.Marshal(args)
	return appName, transcript.ClipToolInput(encoded)
}
