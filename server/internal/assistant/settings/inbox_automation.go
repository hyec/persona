package settings

import (
	"github.com/nwverse/persona/server/internal/assistantwire"
)

// InboxAutomationConfigKey is the owner registration for command sources and
// run-script rules (#32702). It lives in its own file so the setting catalog's
// shared map is not edited by this feature (avoiding concurrent-PR conflicts).
const InboxAutomationConfigKey = "assistant.inbox_automation"

// InboxAutomationAuditKey is the read-only run-audit ring.
const InboxAutomationAuditKey = "assistant.inbox_automation_audit"

// InboxAutomationEntry builds the catalog description for one key. The owner
// binds the supported actions at the call site.
func InboxAutomationEntry(key string, actions []string) assistantwire.Setting {
	switch key {
	case InboxAutomationAuditKey:
		return assistantwire.Setting{
			Key:     key,
			Actions: actions,
			Title:   "Inbox automation run audit",
			About:   "The newest command-source and script executions (bounded ring). Read-only.",
			Value:   `{"entries":[]}`,
		}
	default:
		return assistantwire.Setting{
			Key:     key,
			Actions: actions,
			Title:   "Inbox command sources and run-script rules",
			About: "Off by default. Registers scheduled read-only commands whose output records become Inbox items " +
				"without the triage model, and scripts that run when a rule matches an item. Only absolute paths the " +
				"owner registered are executed, with timeouts, output caps and an audit ring; every write requires phone confirmation.",
			Value: `{"enabled":false,"sources":[],"scripts":[],"rules":[]}`,
		}
	}
}
