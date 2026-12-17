package uiplacementshttp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/platform/platformtest"
	w "github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/i18n"
)

const headerTarget = `{"scope":"web:regular","region_id":"core/conversation.header","id":"core/conversation.new-segment"}`
const pinSegment = `{"op":"set_visibility","target":` + headerTarget + `,"visibility":"pinned"}`
const composerTarget = `{"scope":"web:compact","region_id":"core/composer.actions","id":"core/composer.model"}`

func editValue(ops ...string) json.RawMessage {
	return json.RawMessage(`{"operations":[` + strings.Join(ops, ",") + `]}`)
}

func TestLayoutSettingReadEditReset(t *testing.T) {
	ctx := t.Context()
	st := &platformtest.MemStore{}
	owner := w.UIPlacementOwnerRef{Kind: w.UIPlacementOwnerKindHubPublic, HubScope: "test-hub", ManagerID: "layouts"}
	var events []w.UIPlacementInvalidation
	publish := func(ctx context.Context, e w.UIPlacementInvalidation) {
		var row w.UIPlacementLayout
		ok, err := st.Setting(ctx, settingKey(owner), &row)
		if err != nil || !ok || e.Owner != owner || e.Revision != row.Revision {
			t.Fatal("broadcast before commit or wrong owner")
		}
		events = append(events, e)
	}
	store := func() Store { return st }
	s := NewSetting("layouts", func(context.Context) w.Hello { return w.Hello{UIPlacementsOwner: owner} }, store, publish)
	view, err := s.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("layout size %d bytes", len(view))
	for _, key := range []string{"web:regular", "ios:compact", "web:compact", "core/conversation.new-segment", "recommended", "effective", "entry_choices", "bottom-bar", "visibilities"} {
		if !strings.Contains(view, key) {
			t.Errorf("missing %s", key)
		}
	}
	if !json.Valid([]byte(view)) || strings.Contains(view, owner.HubScope) {
		t.Fatal("invalid or unscoped output")
	}
	prepare := func(action string, v json.RawMessage) *proposal {
		t.Helper()
		p, err := s.Prepare(ctx, action, v)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	apply := func(p *proposal) {
		t.Helper()
		if p == nil {
			t.Fatal("unexpected no-op")
		}
		if _, err := p.Apply(ctx); err != nil {
			t.Fatal(err)
		}
	}
	patch := editValue(pinSegment, `{"op":"set_slot","target":`+composerTarget+`,"slot":"bottom-bar"}`, `{"op":"set_entry_variant","target":`+composerTarget+`,"variant":"compact"}`,
		`{"op":"move_before","target":`+headerTarget+`,"before_id":"core/conversation.tasks"}`)
	p := prepare("set", patch)
	if p == nil {
		t.Fatal("missing proposal")
	}
	for _, l := range []i18n.Lang{i18n.En, i18n.ZhHans, i18n.Ja} {
		card := p.Card(l)
		t.Log(card)
		if !strings.Contains(card, "web:regular") || !strings.Contains(card, " → ") || strings.Contains(card, layoutLocale) {
			t.Fatalf("card %s", card)
		}
	}
	if ok, _ := st.Setting(ctx, settingKey(owner), new(json.RawMessage)); ok {
		t.Fatal("preview initialized row")
	}
	st.FailPuts(errors.New("write failed"))
	if _, err := p.Apply(ctx); err == nil || len(events) != 0 {
		t.Fatal("failed save notified clients")
	}
	st.FailPuts(nil)
	apply(p)
	if len(events) != 1 || !slices.Equal(events[0].Scopes, []w.UIPlacementScope{"web:regular", "web:compact"}) {
		t.Fatal(events)
	}
	mux := http.NewServeMux()
	Routes(muxBinder(mux), "layouts", store, publish, UpgradeBaseline)
	read := func() w.UIPlacementState {
		return response[w.UIPlacementState](t, uiPlacementRequest(mux, "GET", presentationPath, owner.HubScope, "full", nil), 200)
	}
	check := func(vis w.UIPlacementVisibility, first w.UIPlacementID) {
		t.Helper()
		got := read()
		b := composerBucket(got.Effective, "web:regular", ConversationHeader)
		e := composerEntry(b, "core/conversation.new-segment")
		if e.Visibility != vis {
			t.Fatalf("wrong visibility %+v", e)
		}
		if b.Entries[0].ID != first {
			t.Fatalf("first entry = %s, want %s", b.Entries[0].ID, first)
		}
	}
	check(pinned, "core/conversation.new-segment")
	model := composerEntry(composerBucket(read().Effective, "web:compact", "core/composer.actions"), "core/composer.model")
	if model.Slot != "bottom-bar" || model.Variant != "compact" {
		t.Fatal(model)
	}
	if prepare("set", patch) != nil {
		t.Fatal("identical batch should be a no-op")
	}
	if _, err := p.Apply(ctx); !errors.Is(err, errLayoutChanged) || len(events) != 1 {
		t.Fatal("stale proposal")
	}
	apply(prepare("reset", json.RawMessage(headerTarget)))
	check(more, ConversationTasks)
	if prepare("reset", json.RawMessage(headerTarget)) != nil {
		t.Fatal("second reset")
	}
	apply(prepare("reset", json.RawMessage(`{"scope":"web:compact","region_id":"core/composer.actions"}`)))
	model = composerEntry(composerBucket(read().Effective, "web:compact", "core/composer.actions"), "core/composer.model")
	if model.Slot != "in-composer" || model.Variant != "full" {
		t.Fatalf("reset defaults: %+v", model)
	}
	apply(prepare("set", patch))
	check(pinned, "core/conversation.new-segment")
	apply(prepare("reset", json.RawMessage(`{"all":true}`)))
	check(more, ConversationTasks)
	if prepare("reset", json.RawMessage(`{"all":true}`)) != nil || len(events) != 5 {
		t.Fatal(events)
	}
}

func TestLayoutSettingRejectsInvalidBatch(t *testing.T) {
	st := &platformtest.MemStore{}
	owner := w.UIPlacementOwnerRef{Kind: w.UIPlacementOwnerKindHubPublic, HubScope: "test-hub", ManagerID: "layouts"}
	s := NewSetting("layouts", func(context.Context) w.Hello { return w.Hello{UIPlacementsOwner: owner} }, func() Store { return st }, func(context.Context, w.UIPlacementInvalidation) { t.Fatal("unexpected broadcast") })
	for _, bad := range []string{
		strings.Replace(pinSegment, "web:regular", "other:regular", 1),
		strings.Replace(pinSegment, "conversation.header", "nonexistent", 1),
		strings.Replace(pinSegment, "new-segment", "unknown", 1),
		strings.Replace(pinSegment, "pinned", "other", 1),
		strings.Replace(pinSegment, "set_visibility", "set_other", 1),
		strings.Replace(pinSegment, `"pinned"`, `"pinned","slot":"x"`, 1),
		`{"op":"set_slot","target":` + composerTarget + `,"slot":"elsewhere"}`,
		`{"op":"set_entry_variant","target":` + composerTarget + `,"variant":"invalid"}`,
		`{"op":"move_before","target":` + headerTarget + `,"before_id":"core/no-such-entry"}`,
		`{"op":"set_visibility","target":{"scope":"web:compact","region_id":"core/navigation.sidebar-header","id":"core/navigation.search-chats"},"visibility":"more"}`,
	} {
		if _, err := s.Prepare(t.Context(), "set", editValue(pinSegment, bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	for _, bad := range []string{`{}`, `{"scope":"web:regular","region_id":"core/unknown"}`, `{"all":true,"id":"bad"}`, `{"all":true,"typo":true}`} {
		if _, err := s.Prepare(t.Context(), "reset", json.RawMessage(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	if ok, _ := st.Setting(t.Context(), settingKey(owner), new(json.RawMessage)); ok {
		t.Fatal("rejected edits persisted")
	}
	owner.ManagerID = "other"
	if _, err := s.Get(t.Context()); err == nil {
		t.Fatal("wrong manager")
	}
	owner = w.UIPlacementOwnerRef{}
	if _, err := s.Get(t.Context()); err == nil {
		t.Fatal("missing hello")
	}
}
