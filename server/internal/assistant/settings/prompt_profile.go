package settings

// The direct prompt profile (docs/assistant/assistant.md "Prompt profiles") is bound to the autonomous orchestration
// tier: under autonomous the main conversation is direct unless the owner stored assistant.prompt_direct = false
// (autonomy.PromptDirectSetting); under guided every conversation is standard whatever is stored, byte for byte as
// before. Only the manager decides it, from the tier, and tells the node on assistant.prepare.
const (
	// PromptDirectKey turns the direct profile off on its own under autonomous; it has no effect under guided.
	PromptDirectKey = "assistant.prompt_direct"
	// PromptProfileDirect is what assistant.prepare's prompt_profile carries to the node for the direct profile.
	PromptProfileDirect = "direct"
	// PromptProfileStandard is what assistant.prepare's prompt_profile carries when keeping .persona-supervision.md
	// readable for already-frozen conversations without enabling the direct profile or guided slim pointer for new ones.
	PromptProfileStandard = "standard"
)

// PromptProfileFor returns the assistant.prepare prompt_profile value for the current settings:
// "direct" for the direct profile, "" for slim guided instructions (enabling the guided main pointer),
// and "standard" when neither is active so the node still updates .persona-supervision.md without shortening new chats.
func PromptProfileFor(direct, guidedSlim bool) string {
	switch {
	case direct:
		return PromptProfileDirect
	case guidedSlim:
		return ""
	default:
		return PromptProfileStandard
	}
}
