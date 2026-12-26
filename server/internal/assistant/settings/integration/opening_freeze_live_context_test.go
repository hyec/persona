package integration_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/knowledge"
	"github.com/nwverse/persona/server/internal/assistant/settings"
	"github.com/nwverse/persona/server/internal/assistant/tonecards"
	"github.com/nwverse/persona/server/internal/assistantwire"
	sessionexec "github.com/nwverse/persona/server/internal/node/sessionexec/assistant"
	"github.com/nwverse/persona/server/internal/proto"
)

type openingFreezeToneStore struct {
	*fleetTestStore
	toneMu     sync.Mutex
	toneSet    assistantwire.ToneSet
	toneSets   map[assistantwire.ToneRevision]assistantwire.ToneSet
	failKey    string
	failKeyErr error
}

func (s *openingFreezeToneStore) Setting(ctx context.Context, key string, dst any) (bool, error) {
	s.toneMu.Lock()
	failKey, failErr := s.failKey, s.failKeyErr
	s.toneMu.Unlock()
	if failErr != nil && key == failKey {
		return false, failErr
	}
	return s.fleetTestStore.Setting(ctx, key, dst)
}

func (s *openingFreezeToneStore) setSettingError(key string, err error) {
	s.toneMu.Lock()
	defer s.toneMu.Unlock()
	s.failKey, s.failKeyErr = key, err
}

func newOpeningFreezeToneStore() *openingFreezeToneStore {
	return &openingFreezeToneStore{
		fleetTestStore: newFleetTestStore(),
		toneSets:       map[assistantwire.ToneRevision]assistantwire.ToneSet{},
	}
}

func (s *openingFreezeToneStore) Current(context.Context) (assistantwire.ToneSet, error) {
	s.toneMu.Lock()
	defer s.toneMu.Unlock()
	return s.toneSet, nil
}

func (s *openingFreezeToneStore) At(_ context.Context, rev assistantwire.ToneRevision) (assistantwire.ToneSet, error) {
	s.toneMu.Lock()
	defer s.toneMu.Unlock()
	return s.toneSets[rev], nil
}

func (s *openingFreezeToneStore) Save(_ context.Context, _ assistantwire.ToneRevision, next assistantwire.ToneSet, _, _ string, _ assistantwire.ToneApprovalID) (assistantwire.ToneSet, error) {
	s.toneMu.Lock()
	defer s.toneMu.Unlock()
	next.Revision = s.toneSet.Revision + 1
	s.toneSet = next
	s.toneSets[next.Revision] = next
	return next, nil
}

func (s *openingFreezeToneStore) SavedBy(context.Context, assistantwire.ToneApprovalID) (assistantwire.ToneRevision, error) {
	return 0, nil
}

func (s *openingFreezeToneStore) CardVersion(context.Context, assistantwire.ToneCardID) (assistantwire.ToneCardVersion, error) {
	return 0, nil
}

func (s *openingFreezeToneStore) setTone(set assistantwire.ToneSet) {
	s.toneMu.Lock()
	defer s.toneMu.Unlock()
	s.toneSet = set
	s.toneSets[set.Revision] = set
}

var _ tonecards.Sets = (*openingFreezeToneStore)(nil)

// TestDirectionNotesClearedRetractedAfterNodeRestart verifies P1 (#42159 follow-up):
// through the real assistant.Service.Context + node DeliveryBlock pipeline, direction notes
// live in a single deduplicated snapshot section for leaders (both standard and direct profiles).
// When cleared, the section stays present with a fixed retraction notice so frozen opening notes
// are explicitly superseded both before and after a node restart.
func TestDirectionNotesClearedRetractedAfterNodeRestart(t *testing.T) {
	for _, direct := range []bool{false, true} {
		name := "standard"
		if direct {
			name = "direct"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			hub := &viaTestHub{fleetTestHub: newFleetTestHub(false, assistant.Device{ID: "server", Name: "Server", Online: true})}
			store := newOpeningFreezeToneStore()
			off := false
			profile := assistant.Settings{
				MachineID:           "server",
				Main:                "main-1",
				Leaders:             []string{"lead-1"},
				OrchestrationPolicy: settings.OrchestrationAutonomous,
			}
			if !direct {
				profile.PromptDirect = &off
			}
			if err := store.PutSetting(ctx, settings.ProfileKey, profile); err != nil {
				t.Fatal(err)
			}
			setNotes := func(notes string) {
				t.Helper()
				if err := store.PutSetting(ctx, settings.DirectionsKey, map[string]any{
					"lead-1": map[string]any{"machine_id": "server", "name": "Weather", "notes": notes},
				}); err != nil {
					t.Fatal(err)
				}
			}
			setNotes("Always run full CI before merge.")

			newService := func() *assistant.Service {
				return assistant.New(assistant.Options{
					Hub:   hub,
					Store: func() assistant.Store { return store },
					KB:    &knowledge.Options{Dir: t.TempDir()},
					Logf:  t.Logf,
				})
			}

			// 1. Active notes delivered on turn 1.
			svc := newService()
			snap1 := svc.Context(ctx, assistant.ContextParams{MachineID: "server", SessionID: "lead-1"}).Text
			block1, seen, _ := sessionexec.DeliveryBlock(nil, "", snap1)
			if !strings.Contains(block1, "Always run full CI before merge.") {
				t.Fatalf("turn 1 missing active direction notes:\n%s", block1)
			}

			// 2. Unchanged turn deduplicates the direction-notes section.
			block2, seen, _ := sessionexec.DeliveryBlock(seen, "", snap1)
			if strings.Contains(block2, "Always run full CI before merge.") {
				t.Fatalf("unchanged turn repeated direction notes:\n%s", block2)
			}

			// 3. Edit notes -> next turn delivers the updated notes.
			setNotes("Only ship after smoke test.")
			svc = newService()
			snapEdited := svc.Context(ctx, assistant.ContextParams{MachineID: "server", SessionID: "lead-1"}).Text
			blockEdit, seen, _ := sessionexec.DeliveryBlock(seen, "", snapEdited)
			if !strings.Contains(blockEdit, "Only ship after smoke test.") {
				t.Fatalf("edited direction notes not delivered:\n%s", blockEdit)
			}

			// 4. Clear notes -> next turn delivers explicit retraction notice.
			setNotes("")
			svc = newService()
			snapCleared := svc.Context(ctx, assistant.ContextParams{MachineID: "server", SessionID: "lead-1"}).Text
			blockCleared, seen, _ := sessionexec.DeliveryBlock(seen, "", snapCleared)
			if strings.Contains(blockCleared, "Only ship after smoke test.") {
				t.Fatalf("cleared snapshot still carried old direction notes:\n%s", blockCleared)
			}
			if !strings.Contains(blockCleared, "当前没有方向说明") && !strings.Contains(blockCleared, "No direction notes are currently active") {
				t.Fatalf("cleared direction notes missing retraction notice:\n%s", blockCleared)
			}

			// 5. Unchanged cleared turn deduplicates the retraction notice.
			blockClearedAgain, _, _ := sessionexec.DeliveryBlock(seen, "", snapCleared)
			if strings.Contains(blockClearedAgain, "当前没有方向说明") || strings.Contains(blockClearedAgain, "No direction notes are currently active") {
				t.Fatalf("unchanged cleared direction notes repeated retraction:\n%s", blockClearedAgain)
			}

			// 6. Node restart resets seen baseline (seen == nil): next turn still carries retraction notice.
			blockRestart, _, _ := sessionexec.DeliveryBlock(nil, "", snapCleared)
			if !strings.Contains(blockRestart, "当前没有方向说明") && !strings.Contains(blockRestart, "No direction notes are currently active") {
				t.Fatalf("post-restart turn missing direction-notes retraction notice:\n%s", blockRestart)
			}
		})
	}
}

// TestDirectProfileToneCardUpdatesAndClearsAfterNodeRestart verifies P2 (#42159 follow-up):
// direct-profile main and leader conversations receive live tone card updates and removals via
// context_direct.md, deduplicated across unchanged turns and retracted again after a node restart.
func TestDirectProfileToneCardUpdatesAndClearsAfterNodeRestart(t *testing.T) {
	for _, tc := range []struct {
		name      string
		sessionID string
	}{
		{"direct_main", "main-1"},
		{"direct_leader", "lead-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			hub := &viaTestHub{fleetTestHub: newFleetTestHub(false, assistant.Device{ID: "server", Name: "Server", Online: true})}
			hub.fleetTestHub.mu.Lock()
			hub.fleetTestHub.sessions["server"] = []proto.Session{
				{SessionID: "main-1", MachineID: "server", Assistant: true, Status: proto.StatusIdle},
				{SessionID: "lead-1", MachineID: "server", Assistant: true, Status: proto.StatusIdle},
			}
			hub.fleetTestHub.mu.Unlock()
			store := newOpeningFreezeToneStore()
			if err := store.PutSetting(ctx, settings.ProfileKey, assistant.Settings{
				MachineID:           "server",
				Main:                "main-1",
				Leaders:             []string{"lead-1"},
				OrchestrationPolicy: settings.OrchestrationAutonomous,
			}); err != nil {
				t.Fatal(err)
			}
			if err := store.PutSetting(ctx, settings.DirectionsKey, map[string]any{
				"lead-1": map[string]any{"machine_id": "server", "name": "Weather"},
			}); err != nil {
				t.Fatal(err)
			}

			newService := func() *assistant.Service {
				return assistant.New(assistant.Options{
					Hub:   hub,
					Store: func() assistant.Store { return store },
					KB:    &knowledge.Options{Dir: t.TempDir()},
					Logf:  t.Logf,
				})
			}

			// 1. Direct context carries ToneCard v1.
			store.setTone(assistantwire.ToneSet{
				Revision: 1,
				Cards: []assistantwire.ToneCard{
					{ID: "tc_00000000000000a1", Version: 1, Name: "concise", Rules: "TONE-DIRECT-V1", Source: assistantwire.ToneCardSourceHandWritten},
				},
				Bindings: []assistantwire.ToneBinding{
					{Audience: assistantwire.ToneAudienceOwner, Card: "tc_00000000000000a1"},
				},
			})
			svc := newService()
			snap1 := svc.Context(ctx, assistant.ContextParams{MachineID: "server", SessionID: tc.sessionID}).Text
			if !strings.Contains(snap1, "query the tools when you need it") && !strings.Contains(snap1, "需要时用工具查") {
				t.Fatalf("expected direct context for %s:\n%s", tc.sessionID, snap1)
			}
			block1, seen, _ := sessionexec.DeliveryBlock(nil, "", snap1)
			if !strings.Contains(block1, "TONE-DIRECT-V1") {
				t.Fatalf("direct %s turn 1 missing ToneCard v1:\n%s", tc.sessionID, block1)
			}

			// 2. Unchanged turn deduplicates the tone card.
			block2, seen, _ := sessionexec.DeliveryBlock(seen, "", snap1)
			if strings.Contains(block2, "TONE-DIRECT-V1") {
				t.Fatalf("direct %s unchanged turn repeated ToneCard v1:\n%s", tc.sessionID, block2)
			}

			// 3. Edit tone card to v2 (fresh service reads updated store revision) -> next turn delivers v2.
			store.setTone(assistantwire.ToneSet{
				Revision: 2,
				Cards: []assistantwire.ToneCard{
					{ID: "tc_00000000000000a1", Version: 2, Name: "concise", Rules: "TONE-DIRECT-V2", Source: assistantwire.ToneCardSourceHandWritten},
				},
				Bindings: []assistantwire.ToneBinding{
					{Audience: assistantwire.ToneAudienceOwner, Card: "tc_00000000000000a1"},
				},
			})
			svc = newService()
			snap2 := svc.Context(ctx, assistant.ContextParams{MachineID: "server", SessionID: tc.sessionID}).Text
			blockEdit, seen, _ := sessionexec.DeliveryBlock(seen, "", snap2)
			if !strings.Contains(blockEdit, "TONE-DIRECT-V2") {
				t.Fatalf("direct %s missing edited ToneCard v2:\n%s", tc.sessionID, blockEdit)
			}

			// 4. Remove tone card (revision advances, no bindings) -> next turn delivers retraction notice.
			store.setTone(assistantwire.ToneSet{Revision: 3})
			svc = newService()
			snapCleared := svc.Context(ctx, assistant.ContextParams{MachineID: "server", SessionID: tc.sessionID}).Text
			blockCleared, seen, _ := sessionexec.DeliveryBlock(seen, "", snapCleared)
			if strings.Contains(blockCleared, "TONE-DIRECT-V2") {
				t.Fatalf("cleared direct %s still carried old ToneCard v2:\n%s", tc.sessionID, blockCleared)
			}
			if !strings.Contains(blockCleared, "当前没有生效的语气卡") && !strings.Contains(blockCleared, "No tone card is currently active") {
				t.Fatalf("cleared direct %s missing tone-card retraction notice:\n%s", tc.sessionID, blockCleared)
			}

			// 5. Unchanged turn after clear deduplicates retraction.
			blockClearedAgain, _, _ := sessionexec.DeliveryBlock(seen, "", snapCleared)
			if strings.Contains(blockClearedAgain, "当前没有生效的语气卡") || strings.Contains(blockClearedAgain, "No tone card is currently active") {
				t.Fatalf("direct %s unchanged cleared turn repeated tone-card retraction:\n%s", tc.sessionID, blockClearedAgain)
			}

			// 6. Node restart resets seen baseline (seen == nil): first turn after restart MUST retract frozen tone card.
			blockRestart, _, _ := sessionexec.DeliveryBlock(nil, "", snapCleared)
			if !strings.Contains(blockRestart, "当前没有生效的语气卡") && !strings.Contains(blockRestart, "No tone card is currently active") {
				t.Fatalf("direct %s post-restart turn missing tone-card retraction notice:\n%s", tc.sessionID, blockRestart)
			}
		})
	}
}

// TestInboxTwinWithoutOverrideDoesNotEmitToneCardCleared verifies P2 (#42367 review):
// an Inbox twin with no conversation/contact override intentionally returns empty block/owner
// with carries=true so it keeps its first-message card; Context must NOT emit ToneCardCleared.
// By contrast, an owner-facing conversation whose tone card was removed MUST still emit ToneCardCleared.
func TestInboxTwinWithoutOverrideDoesNotEmitToneCardCleared(t *testing.T) {
	ctx := t.Context()
	hub := &viaTestHub{fleetTestHub: newFleetTestHub(false, assistant.Device{ID: "server", Name: "Server", Online: true})}
	hub.fleetTestHub.mu.Lock()
	hub.fleetTestHub.sessions["server"] = []proto.Session{
		{SessionID: "main-1", MachineID: "server", Assistant: true, Status: proto.StatusIdle},
		{SessionID: "inbox-twin-1", MachineID: "server", Assistant: true, Origin: "inbox", Status: proto.StatusIdle},
	}
	hub.fleetTestHub.mu.Unlock()
	store := newOpeningFreezeToneStore()
	if err := store.PutSetting(ctx, settings.ProfileKey, assistant.Settings{
		MachineID: "server",
		Main:      "main-1",
	}); err != nil {
		t.Fatal(err)
	}
	// Tone set saved (Revision > 0) with only an outward/general card (no conversation/contact override for inbox-twin-1).
	store.setTone(assistantwire.ToneSet{
		Revision: 1,
		Cards: []assistantwire.ToneCard{
			{ID: "tc_00000000000000b1", Version: 1, Name: "outward", Rules: "OUTWARD-GENERAL", Source: assistantwire.ToneCardSourceHandWritten},
		},
		Bindings: []assistantwire.ToneBinding{
			{Surface: assistantwire.ToneSurfaceInboxDraft, Card: "tc_00000000000000b1"},
		},
	})
	svc := assistant.New(assistant.Options{
		Hub:   hub,
		Store: func() assistant.Store { return store },
		KB:    &knowledge.Options{Dir: t.TempDir()},
		Logf:  t.Logf,
	})

	// 1. Inbox twin with no conversation/contact override must NOT receive a tone-card cleared retraction.
	twinSnap := svc.Context(ctx, assistant.ContextParams{MachineID: "server", SessionID: "inbox-twin-1"}).Text
	if strings.Contains(twinSnap, "当前没有生效的语气卡") || strings.Contains(twinSnap, "No tone card is currently active") {
		t.Fatalf("inbox twin without override wrongly received ToneCardCleared:\n%s", twinSnap)
	}

	// 2. Owner-facing main conversation with no active card while Revision > 0 MUST receive ToneCardCleared.
	mainSnap := svc.Context(ctx, assistant.ContextParams{MachineID: "server", SessionID: "main-1"}).Text
	if !strings.Contains(mainSnap, "当前没有生效的语气卡") && !strings.Contains(mainSnap, "No tone card is currently active") {
		t.Fatalf("owner-facing conversation with removed tone card missing ToneCardCleared:\n%s", mainSnap)
	}
}

// TestLeaderDirectionNotesNotClearedWhenStoreFails verifies P2 (#42367 review):
// when direction books fail to load, a leader's live snapshot must omit the direction-notes
// section rather than emitting a spurious cleared retraction. Once direction records load
// cleanly and are genuinely empty, the cleared retraction is emitted.
func TestLeaderDirectionNotesNotClearedWhenStoreFails(t *testing.T) {
	ctx := t.Context()
	hub := &viaTestHub{fleetTestHub: newFleetTestHub(false, assistant.Device{ID: "server", Name: "Server", Online: true})}
	store := newOpeningFreezeToneStore()
	if err := store.PutSetting(ctx, settings.ProfileKey, assistant.Settings{
		MachineID: "server",
		Main:      "main-1",
		Leaders:   []string{"lead-1"},
	}); err != nil {
		t.Fatal(err)
	}
	store.setSettingError(settings.DirectionsKey, errors.New("transient direction store error"))
	svc := assistant.New(assistant.Options{
		Hub:   hub,
		Store: func() assistant.Store { return store },
		KB:    &knowledge.Options{Dir: t.TempDir()},
		Logf:  t.Logf,
	})

	// 1. While direction records fail to load, leader context must NOT emit DirectionNotesCleared.
	unreadableSnap := svc.Context(ctx, assistant.ContextParams{MachineID: "server", SessionID: "lead-1"}).Text
	if strings.Contains(unreadableSnap, "当前没有方向说明") || strings.Contains(unreadableSnap, "No direction notes are currently active") ||
		strings.Contains(unreadableSnap, "- Direction notes:") || strings.Contains(unreadableSnap, "- 方向说明：") {
		t.Fatalf("unreadable direction records wrongly emitted direction-notes section/retraction:\n%s", unreadableSnap)
	}

	// 2. Once direction records load cleanly with empty notes, leader context emits the cleared retraction.
	store.setSettingError("", nil)
	if err := store.PutSetting(ctx, settings.DirectionsKey, map[string]any{
		"lead-1": map[string]any{"machine_id": "server", "name": "Weather", "notes": ""},
	}); err != nil {
		t.Fatal(err)
	}
	clearedSnap := svc.Context(ctx, assistant.ContextParams{MachineID: "server", SessionID: "lead-1"}).Text
	if !strings.Contains(clearedSnap, "当前没有方向说明") && !strings.Contains(clearedSnap, "No direction notes are currently active") {
		t.Fatalf("loaded leader with empty notes missing direction-notes retraction:\n%s", clearedSnap)
	}
}
