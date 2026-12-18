package views

import (
	"context"
	"slices"

	"github.com/nwverse/persona/server/internal/assistant/sessionauth"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
)

// pageRoutineRefusedTool names the tools a page-bound routine run is never listed (PageToolListedChecked).
func pageRoutineRefusedTool(name string) bool {
	switch name {
	case "notify_user", "inbox_post", "phone_notify", assistantwire.ArtifactToolName:
		return true
	}
	return false
}

// withoutPageRoutineTools returns a non-nil tool list without the tools whose listing depends on whether the caller is
// a page-bound routine run: page, and the tools such a run is never listed. What is left is in both the routine's and
// the ordinary conversation's list, so it grants nothing either answer would refuse while the caller's identity is
// unavailable; every other tool stays.
func withoutPageRoutineTools(tools []proto.Tool) []proto.Tool {
	out := slices.DeleteFunc(slices.Clone(tools), func(tool proto.Tool) bool {
		return tool.Name == PageToolName || pageRoutineRefusedTool(tool.Name)
	})
	if out == nil {
		return []proto.Tool{}
	}
	return out
}

// pageRoutineAttested reports whether the node attested that the caller is a routine's run.
func pageRoutineAttested(ctx context.Context) bool {
	attested := sessionauth.PageRoutineAttestationOf(ctx)
	return attested.Known() && attested.Routine() != ""
}

// PageRoutineIdentityFailure fails an attested routine explicitly. Other sessions receive a non-cacheable ordinary-agent
// tool list without the page-routine-dependent tools: no page access and no revision while their identity is unavailable.
func PageRoutineIdentityFailure(ctx context.Context, err error, tools []proto.Tool, language string) map[string]any {
	if pageRoutineAttested(ctx) {
		return map[string]any{"error": err.Error()}
	}
	return map[string]any{"tools": withoutPageRoutineTools(tools), "tool_language": language}
}
