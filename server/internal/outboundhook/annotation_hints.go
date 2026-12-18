// annotation_hints.go maps provider annotation codes onto Core's neutral card
// hint vocabulary. The mapping is provider-specific knowledge supplied by the
// composition root for the optional module that owns a code; Core's adapter
// only reads the neutral outboundhookwire.AnnotationHint categories. Keeping the
// registry here (rather than in the frozen assistant adapter) lets the mapping
// be registered per module and follow the runtime module switch via a seam.

package outboundhook

import (
	"strings"
	"sync"

	"github.com/nwverse/persona/server/internal/moduleswitch"
	"github.com/nwverse/persona/server/internal/outboundhookwire"
)

// annotationHintPort is the stable seam name the composition root fills. It is
// the call string the composition-root switch test matches.
const annotationHintPort = "outboundhook.RegisterAnnotationHints"

var (
	annotationHintMu sync.RWMutex
	annotationHints  = map[string]outboundhookwire.AnnotationHint{}
)

// RegisterAnnotationHints binds a module's provider annotation codes (in that
// provider's own wire namespace) to neutral Core card hints and records one
// moduleswitch seam owned by moduleID, so the composition-root switch gate sees
// the classification follow that module's runtime switch. It is intended for
// composition-root init functions and is safe for concurrent use. Binding the
// same code repeatedly is idempotent; an empty code or hint is ignored. A
// core-only or trimmed build that compiles the composition call out leaves the
// registry empty, so provider-specific codes are inert rather than hardcoded in
// Core.
func RegisterAnnotationHints(moduleID string, bindings map[string]outboundhookwire.AnnotationHint) {
	moduleID = strings.TrimSpace(moduleID)
	if moduleID == "" || len(bindings) == 0 {
		return
	}
	annotationHintMu.Lock()
	bound := false
	for code, hint := range bindings {
		code = strings.TrimSpace(code)
		if code == "" || hint == "" {
			continue
		}
		annotationHints[code] = hint
		bound = true
	}
	annotationHintMu.Unlock()
	if !bound {
		return
	}
	moduleswitch.Provided(annotationHintPort, moduleID, func(s moduleswitch.Set) bool {
		return s.On(moduleID)
	})
}

// ClassifyAnnotationCodes projects sanitized provider annotation codes onto the
// two card soft-hint booleans through the composition-registered neutral map.
// An unregistered code carries no card hint.
func ClassifyAnnotationCodes(codes []string) (missingDecisionAsk, dialectResidual bool) {
	annotationHintMu.RLock()
	defer annotationHintMu.RUnlock()
	for _, code := range codes {
		switch annotationHints[code] {
		case outboundhookwire.AnnotationHintMissingDecisionAsk:
			missingDecisionAsk = true
		case outboundhookwire.AnnotationHintDialectResidual:
			dialectResidual = true
		}
	}
	return missingDecisionAsk, dialectResidual
}
