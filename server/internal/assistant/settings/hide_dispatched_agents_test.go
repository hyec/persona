package settings

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/i18n"
)

type fakeHideDispatchedStore struct {
	on        bool
	refreshes int
}

func (f *fakeHideDispatchedStore) ReadDisplay(context.Context) (assistantwire.AgentsDisplay, error) {
	return assistantwire.AgentsDisplay{HideDispatchedAgents: f.on}, nil
}

func (f *fakeHideDispatchedStore) SetHideDispatchedAgents(_ context.Context, on bool) error {
	if f.on != on {
		f.on = on
		f.refreshes++
	}
	return nil
}

func TestHideDispatchedAgentsSettingGetSetAndCatalog(t *testing.T) {
	entry := ManagerEntry(HideDispatchedAgentsKey, []string{"get", "set"})
	if entry.Key != HideDispatchedAgentsKey || entry.Title == "" || entry.About == "" {
		t.Fatalf("unexpected catalog entry: %+v", entry)
	}
	if CardTitleKeys[HideDispatchedAgentsKey] != "title_hide_dispatched_agents" {
		t.Fatalf("CardTitleKeys[%q] = %q", HideDispatchedAgentsKey, CardTitleKeys[HideDispatchedAgentsKey])
	}
	if ReversibleSettingAutoApproved(HideDispatchedAgentsKey) || InternalFleetAutoApproved(HideDispatchedAgentsKey) {
		t.Fatalf("the assistant may change %s without asking", HideDispatchedAgentsKey)
	}
	if IsTemplateExcluded(HideDispatchedAgentsKey) {
		t.Fatalf("a template the owner applies may no longer carry %s", HideDispatchedAgentsKey)
	}

	prefs := &fakeHideDispatchedStore{}
	type adapted struct {
		summary  string
		cardText func(i18n.Lang) string
		apply    func(context.Context) (string, error)
	}
	adapt := func(summary string, cardText func(i18n.Lang) string, apply func(context.Context) (string, error), err error) (*adapted, error) {
		if err != nil {
			return nil, err
		}
		return &adapted{summary: summary, cardText: cardText, apply: apply}, nil
	}

	get := HideDispatchedAgentsGet(func() *fakeHideDispatchedStore { return prefs })
	set := HideDispatchedAgentsSet(func() *fakeHideDispatchedStore { return prefs }, adapt)

	got, err := get(t.Context())
	if err != nil || got != "false" {
		t.Fatalf("default get = %q, %v", got, err)
	}
	if _, err := set(t.Context(), json.RawMessage(`"yes"`)); err == nil {
		t.Fatal("non-boolean value should fail")
	}
	if _, err := set(t.Context(), json.RawMessage(`null`)); err == nil {
		t.Fatal("null value should fail")
	}
	ch, err := set(t.Context(), json.RawMessage(`false`))
	if err != nil || ch.apply != nil || !strings.Contains(ch.summary, "unchanged") {
		t.Fatalf("unchanged set = %+v, %v", ch, err)
	}
	ch, err = set(t.Context(), json.RawMessage(`true`))
	if err != nil || ch.apply == nil || ch.cardText == nil || ch.cardText(i18n.En) == "" {
		t.Fatalf("enable set = %+v, %v", ch, err)
	}
	applied, err := ch.apply(t.Context())
	if err != nil || !strings.Contains(applied, HideDispatchedAgentsKey) {
		t.Fatalf("apply true = %q, %v", applied, err)
	}
	if !prefs.on || prefs.refreshes != 1 {
		t.Fatalf("cached=%v refreshes=%d", prefs.on, prefs.refreshes)
	}
	got, err = get(t.Context())
	if err != nil || got != "true" {
		t.Fatalf("get after true = %q, %v", got, err)
	}
}
