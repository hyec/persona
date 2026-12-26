package nodekit

import (
	"os"
	"path/filepath"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/prompts"
)

// PromptProfileDirect is assistant.prepare's prompt_profile for the direct profile.
const PromptProfileDirect = "direct"

// PromptProfileStandard is assistant.prepare's prompt_profile when keeping .persona-supervision.md
// readable for already-frozen conversations without enabling the direct profile or guided slim pointer.
const PromptProfileStandard = "standard"

// GuidedReferenceFor splits assistant.prepare's supervision_reference into the guided-slim pointer
// baseline (non-empty only when profile is "" for slim guided mode) and the general supervision
// reference kept for runtimes that inline pointer policies (such as Antigravity).
func GuidedReferenceFor(space bool, profile, reference string) (guided, supervision string) {
	if space {
		return "", ""
	}
	if profile == "" {
		return reference, reference
	}
	return "", reference
}

// WriteSupervisionReference keeps the full main policy on disk whenever a non-empty reference is given.
// It never removes an existing file when the profile changes or reference is omitted, so already-frozen
// conversations whose opening points to .persona-supervision.md stay readable across setting toggles and restarts.
func WriteSupervisionReference(dir, _ string, reference string, writeIfChanged func(string, []byte) error) error {
	if reference == "" {
		return nil
	}
	return writeIfChanged(filepath.Join(dir, prompts.SupervisionReferenceFile), []byte(reference))
}

// DirectRole reports whether a conversation with these marks takes the direct launch in a direct directory: the main
// conversation, or a direction leader the manager names for it (directLeader: its leaderDirectOn, which leaves out a
// scheduled task's own conversation and an Inbox conversation). An Inbox-origin leader keeps the standard launch here
// too, whatever the manager sent. Side chats, the background supervisor and task Agents keep the standard launch.
func DirectRole(isMain bool, role assistantwire.SupervisionRole, directLeader, inbox bool) bool {
	return isMain || (role == assistantwire.SupervisionRoleLeader && directLeader && !inbox)
}

// GuidedMainPolicy shortens the launch text only when the manager, directory and file agree.
// Callers keep the full policy in session state and process fingerprints.
func GuidedMainPolicy(cwd, prepared string, role assistantwire.SupervisionRole, policy string) string {
	base, codeMode := prompts.SplitCodeModeGuidance(policy)
	if role != assistantwire.SupervisionRoleMain || base == "" || cwd == "" || prepared != base {
		return policy
	}
	data, err := os.ReadFile(filepath.Join(cwd, prompts.SupervisionReferenceFile))
	if err != nil || string(data) != base {
		return policy
	}
	if codeMode {
		return prompts.WithCodeModeGuidance(prompts.RenderGuidedSupervisionPointer())
	}
	return prompts.RenderGuidedSupervisionPointer()
}
