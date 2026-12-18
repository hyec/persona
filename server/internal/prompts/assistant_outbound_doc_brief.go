package prompts

// OutboundComposeSnippet is one privacy-filtered decoding snippet rendered into an outbound
// prompt payload. It is shared by the Decision Brief payload; the legacy IM composer payload was
// removed with Tracking #34534 (the style extension owns IM rewriting now).
type OutboundComposeSnippet struct {
	Source string
	Text   string
}

// OutboundDocBriefSystem configures the pure-English system prompt for single-pass proposal
// Decision Brief generation (assistant/outbound_doc_brief).
type OutboundDocBriefSystem struct {
	Executive              bool // true for executive/management register; false for technical reviewer register
	HasPrecheckConstraints bool // true when deterministic local precheck constraints are attached to the user payload
}

// OutboundDocBriefInput holds the typed, privacy-filtered fields rendered into the Decision Brief
// user payload (assistant/outbound_doc_brief_input). All English constraint prose lives inside the
// embedded template rather than being concatenated in Go.
type OutboundDocBriefInput struct {
	AudienceRegister    string
	DocTitle            string
	Ask                 string
	Truncated           bool
	FlaggedBareIDs      []string
	UndefinedCodenames  []string
	HasMissingRationale bool
	StaleAgentDoc       bool
	Snippets            []OutboundComposeSnippet
	DocExcerpt          string
}

// RenderOutboundDocBriefSystem renders the pure-English system prompt for single-pass proposal
// Decision Brief generation.
func RenderOutboundDocBriefSystem(d OutboundDocBriefSystem) string {
	return render("assistant/outbound_doc_brief", d)
}

// RenderOutboundDocBriefInput renders the bounded user payload for single-pass proposal Decision
// Brief generation.
func RenderOutboundDocBriefInput(d OutboundDocBriefInput) string {
	return render("assistant/outbound_doc_brief_input", d)
}
