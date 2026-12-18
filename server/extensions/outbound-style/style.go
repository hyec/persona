// Package outboundstyle implements outbound-style, the message-surface
// reference consumer of the domain-neutral outbound contract.
//
// It is a deliberately small, real loop rather than a forwarding stub:
//   - Prepare validates and normalizes conversational text and returns a
//     candidate only when something actually changed;
//   - Observe keeps a bounded, in-memory count of delivered messages.
//
// The extension depends only on the public SDK and the standard library. It
// never sends, writes or mutates anything: candidates are suggestions the
// hub validates and adopts through its own write airlock.
package outboundstyle

import (
	"context"
	"strings"
	"sync"
	"unicode"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

const (
	extensionID      = "outbound-style"
	extensionVersion = "0.1.0"

	surfaceMessage = "message"
	kindSent       = "sent"

	// maxCountedChannels bounds the Observe ledger. Channel values come from
	// the closed neutral vocabulary, but a noisy or future value must not be
	// able to grow the map without limit.
	maxCountedChannels = 64
)

// knownPurposes is the small intent set this skeleton styles. The wire
// vocabulary is open, so an unknown purpose is a validation failure here:
// the hub fails open and keeps the original text. A full style extension
// would treat unknown intents as informational instead.
var knownPurposes = map[string]bool{
	"inform":  true,
	"ask":     true,
	"review":  true,
	"signoff": true,
}

// stats is the extension's bounded, process-local telemetry. It is safe for
// concurrent RPC workers.
type stats struct {
	mu sync.Mutex

	prepareCalls int64
	rewrites     int64
	invalid      int64
	sentTotal    int64
	// sentByChannel counts observed sends per neutral channel.
	sentByChannel map[string]int64
}

func newStats() *stats {
	return &stats{sentByChannel: make(map[string]int64)}
}

// snapshot is a point-in-time copy for tests and future diagnostics.
type snapshot struct {
	PrepareCalls  int64
	Rewrites      int64
	Invalid       int64
	SentTotal     int64
	SentByChannel map[string]int64
}

func (s *stats) snapshot() snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	byChannel := make(map[string]int64, len(s.sentByChannel))
	for channel, count := range s.sentByChannel {
		byChannel[channel] = count
	}
	return snapshot{
		PrepareCalls:  s.prepareCalls,
		Rewrites:      s.rewrites,
		Invalid:       s.invalid,
		SentTotal:     s.sentTotal,
		SentByChannel: byChannel,
	}
}

func (s *stats) recordPrepare() {
	s.mu.Lock()
	s.prepareCalls++
	s.mu.Unlock()
}

func (s *stats) recordRewrite() {
	s.mu.Lock()
	s.rewrites++
	s.mu.Unlock()
}

func (s *stats) recordInvalid() {
	s.mu.Lock()
	s.invalid++
	s.mu.Unlock()
}

// recordSent adds one observed send. Unknown channel keys are admitted only
// while the ledger has room; the total always advances so the bound never
// hides delivery volume.
func (s *stats) recordSent(channel string) {
	if channel == "" {
		channel = "generic"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sentTotal++
	if _, ok := s.sentByChannel[channel]; !ok && len(s.sentByChannel) >= maxCountedChannels {
		return
	}
	s.sentByChannel[channel]++
}

// styleHandler answers outbound.prepare and outbound.observe.
type styleHandler struct {
	stats *stats
}

// Prepare is the message-surface style step.
func (h *styleHandler) Prepare(_ context.Context, p wire.OutboundPrepareParams) (wire.OutboundPrepareResult, error) {
	h.stats.recordPrepare()

	// This extension declares only the message surface. Calls for another
	// surface are routed here only by mistake; answer no candidate rather
	// than rejecting the whole fan-out.
	if p.Surface != surfaceMessage {
		return wire.OutboundPrepareResult{}, nil
	}

	if strings.TrimSpace(p.Text) == "" {
		h.stats.recordInvalid()
		return wire.OutboundPrepareResult{}, &ext.Error{
			Code:    "invalid_params",
			Message: "outbound-style: message text must not be empty",
		}
	}
	if !knownPurposes[p.Purpose] {
		h.stats.recordInvalid()
		return wire.OutboundPrepareResult{}, &ext.Error{
			Code:    "invalid_params",
			Message: "outbound-style: unknown purpose " + p.Purpose,
		}
	}

	normalized := normalizeMessage(p.Text)
	// An empty normalization, or text already canonical, means no candidate:
	// the hub passes the original through unchanged.
	if normalized == "" || normalized == p.Text {
		return wire.OutboundPrepareResult{}, nil
	}

	h.stats.recordRewrite()
	return wire.OutboundPrepareResult{
		Text: normalized,
		Annotations: []wire.OutboundAnnotation{{
			Code:     "style.spacing",
			Severity: "soft",
			Message:  "Normalized surrounding whitespace and repeated spaces.",
		}},
		GuardCodes: []string{"style.whitespace"},
	}, nil
}

// Observe records delivered message events.
func (h *styleHandler) Observe(_ context.Context, ev wire.OutboundObserveParams) error {
	if ev.Surface != surfaceMessage || ev.Kind != kindSent {
		return nil
	}
	h.stats.recordSent(ev.Channel)
	return nil
}

// normalizeMessage applies the skeleton's deterministic style rule: trim
// surrounding whitespace and collapse runs of spaces and tabs into one
// space. Newlines are preserved because they carry paragraph structure.
func normalizeMessage(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	prevSpace := false
	for _, r := range text {
		if r == ' ' || r == '\t' {
			if !prevSpace {
				b.WriteRune(' ')
			}
			prevSpace = true
			continue
		}
		if unicode.IsSpace(r) {
			// Keep line breaks and other layout whitespace as-is, and reset
			// the horizontal collapse state around them.
			b.WriteRune(r)
			prevSpace = false
			continue
		}
		b.WriteRune(r)
		prevSpace = false
	}
	return strings.TrimSpace(b.String())
}
