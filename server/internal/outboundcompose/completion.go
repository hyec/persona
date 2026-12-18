package outboundcompose

import (
	"context"
	"errors"
	"strings"
	"time"
)

// Async decoupled deadlines shared by the retained doc-brief path and the
// adapter's bound deadline helper (Invariant I5: 0 online retries, realistic
// IM/Inbox budgets).
const (
	DefaultIMDeadline    = 8 * time.Second
	MaxIMDeadline        = 10 * time.Second
	DefaultInboxDeadline = 30 * time.Second

	// DefaultTemperature is the sampling temperature the doc-brief generator
	// uses. The IM composer's dynamic token bounds moved with the engine.
	DefaultTemperature = 0.3
)

// ErrModelUnconfigured is returned by a Completer when no model is configured.
var ErrModelUnconfigured = errors.New("outboundcompose: compose model unconfigured")

// CompletionRequest is the immutable, tool-free LLM request built by the
// retained doc-brief generator.
type CompletionRequest struct {
	system          string
	user            string
	maxTokens       int
	temperature     float64
	disableThinking bool
}

func NewCompletionRequest(system, user string, maxTokens int, temperature float64, disableThinking bool) CompletionRequest {
	return CompletionRequest{
		system:          system,
		user:            user,
		maxTokens:       maxTokens,
		temperature:     temperature,
		disableThinking: disableThinking,
	}
}

func (r CompletionRequest) System() string        { return r.system }
func (r CompletionRequest) User() string          { return r.user }
func (r CompletionRequest) MaxTokens() int        { return r.maxTokens }
func (r CompletionRequest) Temperature() float64  { return r.temperature }
func (r CompletionRequest) DisableThinking() bool { return r.disableThinking }

// CompletionResponse is the immutable reply returned by a Completer.
type CompletionResponse struct {
	text         string
	modelID      string
	inputTokens  int
	outputTokens int
}

func NewCompletionResponse(text, modelID string, inputTokens, outputTokens int) CompletionResponse {
	return CompletionResponse{
		text:         text,
		modelID:      strings.TrimSpace(modelID),
		inputTokens:  inputTokens,
		outputTokens: outputTokens,
	}
}

func (r CompletionResponse) Text() string      { return r.text }
func (r CompletionResponse) ModelID() string   { return r.modelID }
func (r CompletionResponse) InputTokens() int  { return r.inputTokens }
func (r CompletionResponse) OutputTokens() int { return r.outputTokens }

// Completer executes a single stateless, tool-free model completion within
// ctx's deadline.
type Completer interface {
	Complete(ctx context.Context, req CompletionRequest) (CompletionResponse, error)
}
