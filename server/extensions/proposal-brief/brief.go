// Package main implements proposal-brief, the document-surface reference
// consumer of the domain-neutral outbound contract.
//
// It is a small, real loop:
//   - Prepare runs deterministic structural prechecks over a document body and
//     returns advisory annotations plus a lightly normalized candidate;
//   - Observe validates document-write events and keeps a bounded ledger of
//     writes per opaque document reference.
//
// Like outbound-style, it depends only on the public SDK and the standard
// library and never writes or sends anything itself.
package main

import (
	"context"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

const (
	extensionID      = "proposal-brief"
	extensionVersion = "0.1.0"

	surfaceDocument = "document"
	kindDocWrite    = "doc_write"

	// minBodyRunes is the skeleton's minimum useful brief length.
	minBodyRunes = 40
	// maxLedgerDocs bounds distinct document references in the write ledger.
	maxLedgerDocs = 256
)

// knownPurposes are the document intents this skeleton prechecks. The wire
// vocabulary is open; an unknown intent is rejected as invalid context here so
// the hub fails open rather than applying document rules to an unknown form.
var knownPurposes = map[string]bool{
	"inform":  true,
	"ask":     true,
	"review":  true,
	"signoff": true,
}

// ledger is the bounded, process-local document-write ledger.
type ledger struct {
	mu sync.Mutex

	prepareCalls int64
	prechecks    int64
	docWrites    int64
	// writesByDoc counts observed doc_write events per opaque doc reference.
	writesByDoc map[string]int64
}

func newLedger() *ledger {
	return &ledger{writesByDoc: make(map[string]int64)}
}

type ledgerSnapshot struct {
	PrepareCalls int64
	Prechecks    int64
	DocWrites    int64
	WritesByDoc  map[string]int64
}

func (l *ledger) snapshot() ledgerSnapshot {
	l.mu.Lock()
	defer l.mu.Unlock()
	byDoc := make(map[string]int64, len(l.writesByDoc))
	for ref, count := range l.writesByDoc {
		byDoc[ref] = count
	}
	return ledgerSnapshot{
		PrepareCalls: l.prepareCalls,
		Prechecks:    l.prechecks,
		DocWrites:    l.docWrites,
		WritesByDoc:  byDoc,
	}
}

func (l *ledger) recordPrepare() {
	l.mu.Lock()
	l.prepareCalls++
	l.mu.Unlock()
}

func (l *ledger) recordPrechecks(n int) {
	l.mu.Lock()
	l.prechecks += int64(n)
	l.mu.Unlock()
}

// recordDocWrite adds one write for a document reference. The total always
// advances; distinct references are capped so a stream of unique refs cannot
// grow memory without bound.
func (l *ledger) recordDocWrite(docRef string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.docWrites++
	if _, ok := l.writesByDoc[docRef]; !ok && len(l.writesByDoc) >= maxLedgerDocs {
		return
	}
	l.writesByDoc[docRef]++
}

// briefHandler answers outbound.prepare and outbound.observe for documents.
type briefHandler struct {
	ledger *ledger
}

// Prepare runs the document prechecks and returns a normalized candidate.
func (h *briefHandler) Prepare(_ context.Context, p wire.OutboundPrepareParams) (wire.OutboundPrepareResult, error) {
	h.ledger.recordPrepare()

	if p.Surface != surfaceDocument {
		return wire.OutboundPrepareResult{}, nil
	}

	body := strings.TrimSpace(p.Text)
	if body == "" {
		return wire.OutboundPrepareResult{}, &ext.Error{
			Code:    "invalid_params",
			Message: "proposal-brief: document text must not be empty",
		}
	}
	if !knownPurposes[p.Purpose] {
		return wire.OutboundPrepareResult{}, &ext.Error{
			Code:    "invalid_params",
			Message: "proposal-brief: unknown purpose " + p.Purpose,
		}
	}

	annotations := precheck(p, body)
	h.ledger.recordPrechecks(len(annotations))

	out := wire.OutboundPrepareResult{Annotations: annotations}
	normalized := normalizeDocument(p.Text)
	if normalized != "" && normalized != p.Text {
		out.Text = normalized
	}
	return out, nil
}

// Observe records document-write events. A doc_write must carry an opaque
// document reference; an event without one is malformed context.
func (h *briefHandler) Observe(_ context.Context, ev wire.OutboundObserveParams) error {
	if ev.Surface != surfaceDocument || ev.Kind != kindDocWrite {
		return nil
	}
	if strings.TrimSpace(ev.DocRef) == "" {
		return &ext.Error{Code: "invalid_params", Message: "proposal-brief: doc_write requires doc_ref"}
	}
	h.ledger.recordDocWrite(ev.DocRef)
	return nil
}

// precheck is the skeleton's deterministic document checklist. Each finding
// is advisory: severity soft/info and a stable code the hub can display or
// aggregate.
func precheck(p wire.OutboundPrepareParams, body string) []wire.OutboundAnnotation {
	var out []wire.OutboundAnnotation
	if strings.TrimSpace(p.Ask) == "" {
		out = append(out, wire.OutboundAnnotation{
			Code: "brief.objective_missing", Severity: "soft",
			Message: "No objective or ask was provided for this brief.",
		})
	}
	if utf8.RuneCountInString(body) < minBodyRunes {
		out = append(out, wire.OutboundAnnotation{
			Code: "brief.body_too_short", Severity: "info",
			Message: "The document body is too short to summarize a decision.",
		})
	}
	if p.Purpose == "signoff" && !strings.Contains(strings.ToLower(body), "decision") {
		out = append(out, wire.OutboundAnnotation{
			Code: "brief.decision_unstated", Severity: "soft",
			Message: "A sign-off brief should state the decision being approved.",
		})
	}
	return out
}

// normalizeDocument applies conservative structural normalization: trim
// trailing whitespace on each line and collapse runs of three or more blank
// lines to a single blank line.
func normalizeDocument(text string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " \t\r")
	}
	joined := strings.Join(lines, "\n")
	for strings.Contains(joined, "\n\n\n") {
		joined = strings.ReplaceAll(joined, "\n\n\n", "\n\n")
	}
	return strings.TrimSpace(joined)
}
