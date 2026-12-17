package node

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/agentexec/agy/filelinks"
	"github.com/nwverse/persona/server/internal/agentexec/agy/promptnotice"
	"github.com/nwverse/persona/server/internal/compat"
	"github.com/nwverse/persona/server/internal/node/agyfulltext"
	"github.com/nwverse/persona/server/internal/node/agyinput"
	"github.com/nwverse/persona/server/internal/node/agyplan"
	"github.com/nwverse/persona/server/internal/node/nodekit"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/transcript"
	usagemeterlocal "github.com/nwverse/persona/server/internal/usagemeter/local"
)

const agyTranscriptPath = usagemeterlocal.AgyTranscriptPath
const agyFullTranscriptPath = usagemeterlocal.AgyFullTranscriptPath
const agyWakeReceipts = ".persona-observed-wakes"

type agyStepUsage struct {
	InputTokens              int64 `json:"input_tokens"`
	OutputTokens             int64 `json:"output_tokens"`
	CacheReadTokens          int64 `json:"cache_read_tokens"`
	CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
	CacheWriteTokens         int64 `json:"cache_write_tokens"`
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
	CacheWrite1hTokens       int64 `json:"cache_write_1h_tokens"`
	ContextWindow            int   `json:"context_window"`
	ModelContextWindow       int   `json:"model_context_window"`
}

type agyToolCall struct {
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
}

type agyStepTurnError struct {
	TurnError          string `json:"turn_error"`
	TurnErrorKind      string `json:"turn_error_kind"`
	TurnErrorCode      string `json:"turn_error_code"`
	TurnErrorResetsAt  string `json:"turn_error_resets_at"`
	TurnErrorAfterWork bool   `json:"turn_error_after_work"`
	TurnErrorResumes   bool   `json:"turn_error_resumes"`
}

type agyStep struct {
	Index                    *int                 `json:"step_index"`
	Type                     string               `json:"type"`
	Source                   string               `json:"source"`
	Steered                  bool                 `json:"steered"`
	Status                   string               `json:"status"`
	CreatedAt                string               `json:"created_at"`
	UpdatedAt                string               `json:"updated_at"`
	Content                  string               `json:"content"`
	ClientMsgID              string               `json:"client_msg_id"`
	Thinking                 string               `json:"thinking"`
	Error                    string               `json:"error"`
	TurnError                *agyStepTurnError    `json:"turn_error,omitempty"`
	PromptNotice             *promptnotice.Notice `json:"prompt_notice,omitempty"`
	Model                    string               `json:"model"`
	InputTokens              int64                `json:"input_tokens"`
	OutputTokens             int64                `json:"output_tokens"`
	CacheReadTokens          int64                `json:"cache_read_tokens"`
	CacheReadInputTokens     int64                `json:"cache_read_input_tokens"`
	CacheWriteTokens         int64                `json:"cache_write_tokens"`
	CacheCreationInputTokens int64                `json:"cache_creation_input_tokens"`
	CacheWrite1hTokens       int64                `json:"cache_write_1h_tokens"`
	ContextWindow            int                  `json:"context_window"`
	ModelContextWindow       int                  `json:"model_context_window"`
	Usage                    *agyStepUsage        `json:"usage"`
	TruncatedFields          []string             `json:"truncated_fields"`
	Media                    json.RawMessage      `json:"media"`
	ToolCalls                []*agyToolCall       `json:"tool_calls"`
	seq                      int
	key                      string
	branch                   string
	rendered                 [32]byte
	backgroundStart          string
}

type agyStepMemo struct {
	seq      int
	key      string
	rendered [32]byte
	running  bool
}

type agyTranscriptUsage struct {
	model         string
	contextTokens int
	contextWindow int
	outputTokens  int
	compactions   int
	checkpoints   []agyCheckpoint // folded transcript identities, populated by extractAgyUsage
	lastInput     string          // last ordinary user input's step key, populated by extractAgyUsage
	turns         int
	compacted     bool
	hasUsage      bool
	contextStats  transcript.ContextStats
	first         string // the first message the user typed, as shown (agyUserText): an untitled pane's title (agytitle.go)
	cwd           string // workspace directory from leading persona-context:///workspace.txt (agydesktop.go)
	parentID      string // parent conversation UUID from a subagent's opening SYSTEM_MESSAGE envelope (agydesktop.go)
	systemPrompt  string // task prompt from a subagent's opening SYSTEM_MESSAGE envelope (agydesktop.go)
	turn          agyTurnEvidence
	modTime       time.Time       // transcript file mtime in UTC, used as fallback UpdatedAt for herdr agy panes
	size          int64           // transcript file size in bytes: a herdr agy pane row's Rev (proto.Session.Rev)
	plan          *proto.PlanInfo // latest confirmed update_steps checklist (agyplan)
}

type agyHistory struct {
	token                string
	observedWakeRevision string
	seq                  int
	items                []proto.Item
	usage                agyTranscriptUsage
	// A compact export can leave full tool output in its step directory.
	outputs             map[string]int
	media               map[string]agyMedia
	stepHashes          map[int][32]byte
	checkpointSummary   string
	checkpointSeq       int
	checkpointSeqLatest bool
}

type agyRevision struct {
	length                  int
	hash                    [32]byte
	branch, native, rewrite string
	steps                   []agyStepMemo
	full                    os.FileInfo // snapshot that supplied restored text
}

// renderedHash hashes only the fields projected into transcript items so
// status-only transitions (such as RUNNING -> DONE) or unrendered metadata
// changes do not masquerade as history rewrites.
func (s agyStep) renderedHash() [32]byte {
	h := sha256.New()
	var lenBuf [8]byte
	writeLen := func(n int) {
		binary.LittleEndian.PutUint64(lenBuf[:], uint64(n))
		_, _ = h.Write(lenBuf[:])
	}
	write := func(v string) {
		writeLen(len(v))
		_, _ = io.WriteString(h, v)
	}
	writeBytes := func(v []byte) {
		writeLen(len(v))
		_, _ = h.Write(v)
	}
	write(s.Type)
	write(s.Source)
	if s.Steered {
		write("1")
	} else {
		write("")
	}
	write(s.Content)
	write(s.ClientMsgID)
	write(s.Thinking)
	write(s.Error)
	write(promptnotice.RenderedStatus(s.Status))
	if len(s.TruncatedFields) == 0 {
		writeLen(0)
	} else {
		n := len(s.TruncatedFields) - 1
		for _, f := range s.TruncatedFields {
			n += len(f)
		}
		writeLen(n)
		for i, f := range s.TruncatedFields {
			if i > 0 {
				_, _ = h.Write([]byte{0})
			}
			_, _ = io.WriteString(h, f)
		}
	}
	writeBytes(bytes.TrimSpace(s.Media))
	for _, tc := range s.ToolCalls {
		if tc == nil {
			write("")
			continue
		}
		write(tc.Name)
		writeBytes(bytes.TrimSpace(tc.Args))
	}
	var sum [32]byte
	h.Sum(sum[:0])
	return sum
}

// agyStepsRewritten reports whether a prefix change or file truncation altered
// settled history, rather than normal RUNNING -> DONE progress or non-rendered
// metadata updates.
func agyStepsRewritten(oldSteps, newSteps []agyStepMemo) bool {
	if len(newSteps) < len(oldSteps) {
		return true
	}
	bySeq := make(map[int]agyStepMemo, len(newSteps))
	for _, s := range newSteps {
		bySeq[s.seq] = s
	}
	for _, prev := range oldSteps {
		cur, ok := bySeq[prev.seq]
		if !ok {
			return true
		}
		if cur.key != prev.key {
			return true
		}
		if cur.rendered != prev.rendered && !prev.running {
			return true
		}
	}
	return false
}

func agyDigest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return fmt.Sprintf("%x", sum[:10])
}

// agyBrain opens exactly the conversation directory. The directory entry must be
// a real directory, and subsequent reads stay inside it even through symlinks.
func agyBrain(dir, id string) (*os.Root, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	path := filepath.Join("brain", id)
	entry, err := root.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !entry.IsDir() {
		return nil, os.ErrNotExist
	}
	brain, err := root.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	info, err := brain.Stat(".")
	if err != nil || !os.SameFile(entry, info) {
		brain.Close()
		return nil, os.ErrNotExist
	}
	return brain, nil
}

func agyReadFile(brain *os.Root, path string) ([]byte, error) {
	info, err := brain.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, os.ErrNotExist
	}
	return brain.ReadFile(path)
}

// parseAgySteps follows the native export rules in integrations/antigravity/lib/map.js.
// A same-step completion replaces its earlier record. A rewind invalidates the
// abandoned tail and gives replacement steps a new identity.
func parseAgySteps(raw []byte, conversation string) ([]agyStep, agyRevision) {
	f := agyFold{conversation: conversation}
	f.add(raw)
	return f.steps, f.revision(len(raw), sha256.Sum256(raw))
}

// parseAgyStepsMeta parses steps for metadata/usage/subagent inspection without full hashes or revision digests.
func parseAgyStepsMeta(raw []byte, conversation string) []agyStep {
	f := agyFold{conversation: conversation}
	f.addWithMode(raw, true)
	return f.steps
}

// agyFold is parseAgySteps' state after the complete lines it has read: the steps kept and the branch and native
// revisions so far. Each line folds in on its own, so lines appended later go on from it (agyParse, agypane.go).
type agyFold struct {
	conversation   string
	steps          []agyStep
	branch, native string
}

// add folds raw's lines in, raw starting at a line.
func (f *agyFold) add(raw []byte) {
	f.addWithMode(raw, false)
}

func (f *agyFold) addWithMode(raw []byte, metaOnly bool) {
	steps, rev := f.steps, agyRevision{branch: f.branch, native: f.native}
	conversation := f.conversation
	defer func() { f.steps, f.branch, f.native = steps, rev.branch, rev.native }()
	for line := range bytes.SplitSeq(raw, []byte{'\n'}) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		var step agyStep
		if json.Unmarshal(line, &step) != nil {
			continue
		}
		if !metaOnly {
			step.rendered = step.renderedHash()
		}
		if step.Index != nil && *step.Index >= 0 {
			step.seq = *step.Index + 1
		} else if len(steps) > 0 {
			step.seq = steps[len(steps)-1].seq + 1
		} else {
			step.seq = 1
		}
		at := len(steps)
		if len(steps) > 0 && step.seq <= steps[len(steps)-1].seq {
			last := steps[len(steps)-1]
			// A step whose sequence nothing retained has is a late arrival, not a rewind: parallel tool calls are
			// exported as they finish, so a call that fails at once lands before its sibling's result. It takes its
			// place in order, keeps the branch (every item ID) and marks the content as changed.
			floor := len(steps) - 1
			for floor >= 0 && steps[floor].seq > step.seq {
				floor--
			}
			updatesRunning := false
			if floor >= 0 {
				prev := steps[floor]
				if prev.seq == step.seq && step.Type == prev.Type && prev.CreatedAt == step.CreatedAt {
					updatesRunning = nodekit.AgyLiveStatus(prev.Status)
					if prev.Type == "GENERIC" {
						step.backgroundStart = prev.backgroundStart
						if step.backgroundStart == "" && updatesRunning && agyBackgroundNotice(prev.Content) != "" {
							step.backgroundStart = prev.Content
						}
					}
				}
			}
			if step.seq < last.seq && (floor < 0 || steps[floor].seq != step.seq) {
				at = floor + 1
				if !metaOnly {
					sum := sha256.Sum256(line)
					rev.native = fmt.Sprintf("%x", sum[:10])
				}
			} else if step.seq < last.seq && (updatesRunning || step.backgroundStart != "") {
				// An earlier RUNNING step (such as a background tool call) finished after later steps were logged.
				// Update it in place without treating it as a branch rewind or discarding later steps.
				step.branch = steps[floor].branch
				step.key = steps[floor].key
				steps[floor] = step
				continue
			} else {
				if step.seq < last.seq || step.Type != last.Type || step.CreatedAt != last.CreatedAt {
					rev.branch = agyDigest(rev.branch + "\n" + string(line))
					rev.native = ""
				} else if !metaOnly && !nodekit.AgyLiveStatus(last.Status) && step.rendered != last.rendered {
					sum := sha256.Sum256(line)
					rev.native = fmt.Sprintf("%x", sum[:10])
				}
				for len(steps) > 0 && steps[len(steps)-1].seq >= step.seq {
					steps = steps[:len(steps)-1]
				}
				at = len(steps)
			}
		}
		// Pane item IDs mix in the conversation to isolate pane switches; suffixes survive completions.
		step.branch = rev.branch
		if !metaOnly || step.Type == "USER_INPUT" || step.Type == "CHECKPOINT" || (step.Type == "PLANNER_RESPONSE" && slices.ContainsFunc(step.ToolCalls, func(tc *agyToolCall) bool {
			return tc != nil && strings.TrimPrefix(strings.TrimSpace(tc.Name), "default_api:") == "invoke_subagent"
		})) {
			step.key = strconv.Itoa(step.seq) + "@" + agyDigest(conversation+"\n"+step.CreatedAt+"\n"+rev.branch)
		}
		steps = slices.Insert(steps, at, step)
	}
}

// revision is the fold's agyRevision for the length bytes it read, whose SHA-256 is hash.
func (f *agyFold) revision(length int, hash [32]byte) agyRevision {
	rev := agyRevision{length: length, hash: hash, branch: f.branch, native: f.native, steps: make([]agyStepMemo, len(f.steps))}
	for i, s := range f.steps {
		rev.steps[i] = agyStepMemo{
			seq:      s.seq,
			key:      s.key,
			rendered: s.rendered,
			running:  nodekit.AgyLiveStatus(s.Status),
		}
	}
	return rev
}

func trimAgySpace(s string) string { return agytext.TrimJSSpace(s) }

func containsFileScheme(s string) bool         { return filelinks.ContainsFileScheme(s) }
func agyImagePath(ref string) string           { return agytext.ImagePath(ref) }
func agyLocalFileURLToPath(dest string) string { return filelinks.LocalFileURLToPath(dest) }

func isAgyInterruptedStep(step agyStep) bool {
	return promptnotice.InterruptedErrorStep(step.Type, step.Status, step.Error, step.Content)
}

func isAgyCancelledErrorStep(step agyStep) bool {
	return promptnotice.CancelledErrorStep(step.Type, step.Status)
}

func isAgyCompactCommand(text string) bool { return agytext.IsCompactCommand(text) }

func agyWorkspaceCwd(raw string) string { return agytext.WorkspaceCwd(raw) }

func agySystemMessageMeta(raw string) (parentID, prompt string) {
	return agytext.SystemMessageMeta(raw)
}

func agyUserText(text string) string {
	return compat.CleanAgyUserText(text)
}

func agyToolOutput(text string) string { return agytext.ToolOutput(text) }

func agyAssistantText(raw string) string { return agytext.AssistantText(raw) }

// Match the opaque, branch-specific native step identities written by the AGY companion.
func (s agyStep) wakeKey() string {
	index, identity, fallback := "", "", ""
	if s.Index != nil {
		index = strconv.Itoa(*s.Index)
	}
	if s.CreatedAt != "" || s.branch != "" {
		identity = agyDigest(s.CreatedAt + "\n" + s.branch)
	}
	if s.CreatedAt == "" {
		fallback = s.Content
	}
	return agyDigest(strings.Join([]string{index, s.Type, identity, fallback}, "\n"))
}

func agyExportedWork(step agyStep) bool {
	if step.Type == "GENERIC" || step.Type == "CHECKPOINT" || len(step.ToolCalls) > 0 {
		return true
	}
	return step.Type == "PLANNER_RESPONSE" && strings.TrimSpace(step.Content) != ""
}

func agyExplicitInput(step agyStep) bool {
	return step.Type == "USER_INPUT" && (step.Source == "" || step.Source == "USER_EXPLICIT")
}

func agyStepIndex(step agyStep) int {
	if step.Index != nil {
		return *step.Index
	}
	return step.seq - 1
}

// agyFilterRetriedInputs mirrors the companion's withoutRetriedInputs using persisted automatic-retry markers.
// Without a marker, a repeated prompt is never hidden: deliberate user resends stay visible.
func agyFilterRetriedInputs(steps []agyStep, retries *agyinput.Retries) []agyStep {
	if retries == nil || len(retries.Markers()) == 0 {
		return steps
	}
	hidden := map[int]bool{}
	for _, marker := range retries.Markers() {
		inputs, first := 0, false
		for i, step := range steps {
			if hidden[i] {
				continue
			}
			input := agyExplicitInput(step)
			if input {
				inputs++
			}
			if agyStepIndex(step) <= marker.Base() || inputs < marker.InputCount() {
				continue
			}
			at, err := time.Parse(time.RFC3339Nano, step.CreatedAt)
			hasAt := err == nil && !at.IsZero()
			atMs := 0.0
			if hasAt {
				atMs = float64(at.UnixMilli())
				if !agyinput.AtOrAfter(atMs, marker.StartedAt()) || atMs > marker.EndedAt() {
					break
				}
			}
			if input {
				if step.Steered || promptnotice.ComparableText(agyUserText(step.Content)) != marker.Text() {
					break
				}
				if first {
					if hasAt && agyinput.AtOrAfter(atMs, marker.RetriedAt()) {
						hidden[i] = true
					}
					break
				}
				first = true
				continue
			}
			if agyExportedWork(step) {
				break
			}
			// As in the companion's withoutRetriedInputs: a non-401 error between the owner and the retried
			// input stays visible; only exported work, an out-of-window step or another explicit input stops the scan.
			if step.Type == "ERROR_MESSAGE" && hasAt && atMs <= marker.RetriedAt() && agyinput.Transient401(step.Error, step.Content) {
				hidden[i] = true
			}
		}
	}
	if len(hidden) == 0 {
		return steps
	}
	out := make([]agyStep, 0, len(steps)-len(hidden))
	for i, step := range steps {
		if !hidden[i] {
			out = append(out, step)
		}
	}
	return out
}

// agyPrepareInputs applies persisted automatic-retry filtering, then marks steered explicit inputs from the
// companion's .persona-steered-inputs markers, keeping notice ordinals and turn boundaries aligned.
func agyPrepareInputs(steps []agyStep, steered *agyinput.Steered, retrySets ...*agyinput.Retries) []agyStep {
	var retries *agyinput.Retries
	if len(retrySets) > 0 {
		retries = retrySets[0]
	}
	steps = agyFilterRetriedInputs(steps, retries)
	out := make([]agyStep, 0, len(steps))
	ordinal, changed := 0, false
	for _, step := range steps {
		if agyExplicitInput(step) {
			raw := agyUserText(step.Content)
			ordinal++
			if step.Steered || !isAgyCompactCommand(raw) && steered.Matches(ordinal, promptnotice.ComparableText(raw), step.ClientMsgID) {
				if !step.Steered {
					step.Steered = true
					step.rendered = step.renderedHash()
					changed = true
				}
			}
		}
		out = append(out, step)
	}
	if !changed && len(out) == len(steps) {
		return steps
	}
	return out
}

func mapAgySteps(steps []agyStep, fallback time.Time, receipts map[string]bool) agyHistory {
	var history agyHistory
	if len(steps) > 0 {
		history.stepHashes = make(map[int][32]byte, len(steps))
	}
	var pairing agyplan.StepPairing
	if fallback.IsZero() {
		fallback = time.Now()
	}
	fallback = fallback.UTC()
	var delivered, priorWakeKey string
	var matchedWakes []string
	var notified bool
	var pendingNoticeKey string
	var pendingNotice *promptnotice.Notice
	var lastSeq int
	flushPendingNotice := func(seq int) {
		if pendingNotice == nil {
			return
		}
		if base, ok := history.stepHashes[seq]; ok {
			history.stepHashes[seq] = pendingNotice.MixStepHash(base)
		}
		ts := fallback
		if parsed, err := time.Parse(time.RFC3339Nano, pendingNotice.TS()); err == nil && !parsed.IsZero() {
			ts = parsed
		}
		history.items = append(history.items, proto.Item{ID: pendingNoticeKey + "#1", Seq: seq, TS: ts,
			Role: "system", Kind: proto.KindNotice, Text: pendingNotice.Text()})
		pendingNotice = nil
	}
	for _, step := range steps {
		history.seq = step.seq
		history.stepHashes[step.seq] = step.rendered
		at, err := time.Parse(time.RFC3339Nano, step.CreatedAt)
		if err != nil || at.IsZero() {
			at = fallback
		}
		add := func(suffix, role, kind, text string) *proto.Item {
			history.items = append(history.items, proto.Item{ID: step.key + "#" + suffix, Seq: step.seq,
				Role: role, Kind: kind, TS: at, Text: text})
			return &history.items[len(history.items)-1]
		}
		addMedia := func(role, toolUseID, clientMsgID string, attached map[string]bool) {
			var entries []json.RawMessage
			if len(step.Media) == 0 || json.Unmarshal(step.Media, &entries) != nil {
				return
			}
			for index, entry := range entries {
				var media agyMedia
				if json.Unmarshal(entry, &media) != nil || !media.isImage() || attached[agyImagePath(media.URI)] {
					continue
				}
				image := add("media"+strconv.Itoa(index), role, proto.KindImage, "")
				image.ToolUseID, image.ClientMsgID = toolUseID, clientMsgID
				image.Image = &proto.Image{Mime: media.Mime, Lazy: true}
				if history.media == nil {
					history.media = make(map[string]agyMedia)
				}
				history.media[image.ID] = media
			}
		}
		// Per the companion projection, a system message starts a new exchange only once work resumes.
		// Block -1 precedes that work at its sequence, even if a watch already passed the notification.
		plannerWork := step.Type == "PLANNER_RESPONSE" && (strings.TrimSpace(step.Content) != "" ||
			strings.TrimSpace(step.Thinking) != "" || len(step.ToolCalls) != 0)
		if plannerWork || step.Type == "GENERIC" || (step.Type == "ERROR_MESSAGE" && !isAgyInterruptedStep(step)) {
			observed := false
			if delivered != "" && len(receipts) > 0 {
				link := priorWakeKey + " " + step.wakeKey()
				if receipts[link] {
					observed = true
					matchedWakes = append(matchedWakes, link)
				}
			}
			if delivered != "" && (notified || observed) {
				history.items = append(history.items, proto.Item{ID: delivered + "#-1", Seq: step.seq, TS: at,
					Role: "system", Kind: proto.KindNotice, Wake: true, Text: transcript.BackgroundTaskUpdate})
			}
			delivered, notified = "", false
			if step.Type == "PLANNER_RESPONSE" && nodekit.AgyStepIsDone(step.Status) && step.Error == "" && strings.TrimSpace(step.Content) != "" && len(step.ToolCalls) == 0 {
				delivered = step.key
				if len(receipts) > 0 {
					priorWakeKey = step.wakeKey()
				}
			}
		}
		// A call's result follows its planner step. One that never came (interrupted, dropped) must not stay queued
		// to take the next result, which would shift every later result onto the wrong call.
		pairing.ObserveType(step.Type)
		switch step.Type {
		case "SYSTEM_MESSAGE", "CORTEX_STEP_TYPE_SYSTEM_MESSAGE":
			notified = delivered != ""
		case "USER_INPUT":
			if step.Source == "" || step.Source == "USER_EXPLICIT" {
				rawText := agyUserText(step.Content)
				compact := isAgyCompactCommand(rawText)
				steered := step.Steered && !compact
				if !steered {
					flushPendingNotice(lastSeq)
				}
				delivered, notified = "", false
				if compact {
					add("0", "system", proto.KindNotice, transcript.CompactNotice).ClientMsgID = step.ClientMsgID
					break
				}
				if !steered {
					history.usage.turns++
				}
				text := rawText
				if visible := transcript.StripAutomaticPromptContext(text); visible != text {
					text = trimAgySpace(visible)
				}
				if text != "" {
					it := add("0", "user", proto.KindText, text)
					it.ClientMsgID, it.Queued = step.ClientMsgID, steered
				}
				beforeMedia := len(history.items)
				addMedia("user", "", step.ClientMsgID, agyAttachedImagePaths(text))
				if steered {
					for i := beforeMedia; i < len(history.items); i++ {
						history.items[i].Queued = true
					}
				}
				if step.PromptNotice != nil {
					pendingNoticeKey, pendingNotice = step.key, step.PromptNotice
				}
			}
		case "CHECKPOINT":
			pre := history.usage.contextTokens
			if _, stepCtx, _, ok := step.tokenUsage(); ok && stepCtx > 0 {
				pre = stepCtx
			}
			history.usage.observeCheckpoint()
			if summary := strings.TrimSpace(step.Content); summary != "" {
				history.checkpointSummary = summary
				history.checkpointSeq = step.seq
				history.checkpointSeqLatest = true
			} else {
				history.checkpointSeqLatest = false
			}
			it := add("0", "system", proto.KindNotice, transcript.CompactedNotice)
			if pre > 0 {
				it.Compact = &proto.Compact{PreTokens: pre}
			}
		case "PLANNER_RESPONSE":
			if failure := promptnotice.PlannerFailure(step.Status, step.Error, step.Content); failure.Kind() != "" {
				if failure.Kind() == promptnotice.FailureError {
					text := failure.Text()
					if !strings.HasPrefix(text, "API Error:") {
						text = "API Error: " + text
					}
					add("0", "assistant", proto.KindText, text)
				}
				break
			}
			stepModel := step.normalizedModel()
			stepUsage, hasUsage := history.usage.observePlanner(step)
			firstIdx := len(history.items)
			for _, part := range []struct{ kind, text string }{{proto.KindThinking, step.Thinking}, {proto.KindText, step.Content}} {
				if text := strings.TrimSpace(part.text); text != "" {
					if part.kind == proto.KindText {
						clean, vizRefs := transcript.SplitVisualizations(agyAssistantText(text))
						if clean != "" || len(vizRefs) == 0 {
							it := add(part.kind, "assistant", part.kind, clean)
							it.Model = stepModel
						}
						for k, ref := range vizRefs {
							v := add("viz"+strconv.Itoa(k), "assistant", proto.KindVisualization, "")
							v.Model = stepModel
							v.Visualization = &proto.Visualization{Path: ref.Path, Mode: ref.Mode, Title: ref.Title}
						}
						continue
					}
					it := add(part.kind, "assistant", part.kind, text)
					it.Model = stepModel
				}
			}
			truncatedCalls := slices.Contains(step.TruncatedFields, "tool_calls")
			pairing.StartPlanner(step.seq, step.Index, len(step.ToolCalls))
			for k, call := range step.ToolCalls {
				if call == nil {
					continue
				}
				name, input := agyToolInput(call.Name, call.Args, truncatedCalls)
				callID := fmt.Sprintf("call_%s_%d", step.key, k)
				it := add("tool"+strconv.Itoa(k), "assistant", proto.KindToolUse, "")
				it.Model = stepModel
				it.ToolName, it.ToolInput, it.ToolUseID = name, input, callID
				pairing.Record(k, callID, call.Name, call.Args, at)
			}
			if hasUsage && len(history.items) > firstIdx {
				history.items[firstIdx].Usage = []proto.TokenUsage{stepUsage}
			}
		case "GENERIC":
			text := agyToolOutput(step.Content)
			if step.Error != "" {
				text = step.Error
			}
			callID, planSnap := pairing.Resolve(step.seq, step.Index, "call_"+step.key+"_0", step.Error, step.Status, text, at)
			it := add("0", "user", proto.KindToolResult, text)
			it.ToolUseID, it.IsError, it.PlanSnapshot = callID, step.Error != "" || nodekit.AgyStepStatus(step.Status) == "ERROR", planSnap
			if step.Error == "" && (slices.Contains(step.TruncatedFields, "content") || transcript.IsAntigravityExternalOutputNotice(text)) {
				if history.outputs == nil {
					history.outputs = make(map[string]int)
				}
				history.outputs[it.ID] = step.seq - 1
			}
			addMedia("assistant", callID, "", nil)
		case "ERROR_MESSAGE":
			if isAgyInterruptedStep(step) {
				break
			}
			text := step.Error
			if text == "" {
				text = step.Content
			}
			if text == "" {
				text = "Error"
			}
			if !strings.HasPrefix(text, "API Error:") {
				text = "API Error: " + text
			}
			add("0", "assistant", proto.KindText, text)
		}
		lastSeq = step.seq
	}
	flushPendingNotice(lastSeq)
	history.usage.plan = pairing.Plan()
	if len(matchedWakes) > 0 {
		history.observedWakeRevision = agyDigest(strings.Join(matchedWakes, "\n"))
	}
	return history
}

func agyAttachedImagePaths(text string) map[string]bool { return agytext.AttachedImagePaths(text) }

func agyTool(name string, raw json.RawMessage) (string, json.RawMessage) {
	return agyinput.ToolInput(name, raw, false)
}

func agyToolInput(name string, raw json.RawMessage, truncated bool) (string, json.RawMessage) {
	return agyinput.ToolInput(name, raw, truncated)
}
