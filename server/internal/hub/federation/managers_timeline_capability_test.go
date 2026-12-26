package federation

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/devicewire"
)

func decodeRosterRawManagers(t *testing.T, list []ManagerInfo, defaultOwner string) map[string]map[string]any {
	t.Helper()
	mux := http.NewServeMux()
	RegisterManagerRoutes(mux, ManagerDeps{
		List:           func(context.Context) ([]ManagerInfo, error) { return list, nil },
		DefaultOwner:   func(context.Context) string { return defaultOwner },
		BotConflicts:   func([]ManagerInfo) []ManagerBotConflict { return nil },
		RestartManager: func(http.ResponseWriter, *http.Request) {},
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/managers", nil)
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/managers status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}

	var payload struct {
		Managers []map[string]any `json:"managers"`
		Default  string           `json:"default"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode roster JSON: %v; body = %s", err, rec.Body.String())
	}
	if payload.Default != defaultOwner {
		t.Fatalf("default = %q, want %q", payload.Default, defaultOwner)
	}
	byID := make(map[string]map[string]any, len(payload.Managers))
	for _, raw := range payload.Managers {
		id, _ := raw["id"].(string)
		byID[id] = raw
	}
	return byID
}

func assertRosterTimelineField(t *testing.T, raw map[string]any, id string, want bool) {
	t.Helper()
	val, present := raw["assistant_timeline_v1"]
	if !present {
		t.Fatalf("manager %q assistant_timeline_v1 missing, want explicit %t; raw=%v", id, want, raw)
	}
	got, ok := val.(bool)
	if !ok || got != want {
		t.Fatalf("manager %q assistant_timeline_v1 = %#v, want %t", id, val, want)
	}
}

func TestManagerRosterAssistantTimelineCapability(t *testing.T) {
	t.Run("supported", func(t *testing.T) {
		m := ManagerInfo{ID: "assistant", Name: "Assistant", Online: true, Default: true}
		ApplyManagerCapabilities(&m, []string{
			assistantwire.CapabilityConfigOwn,
			assistantwire.CapabilityUIPlacementsV1,
			assistantwire.CapabilityAssistantTimelineV1,
		})
		if !m.AssistantTimelineV1 || !m.UIPlacementsV1 || m.NeedsUpdate {
			t.Fatalf("unexpected capabilities projection: %+v", m)
		}
		raw := decodeRosterRawManagers(t, []ManagerInfo{m}, "assistant")
		assertRosterTimelineField(t, raw["assistant"], "assistant", true)
	})

	t.Run("unsupported", func(t *testing.T) {
		// Start with AssistantTimelineV1=true to also verify reconnect without the capability clears it.
		m := ManagerInfo{ID: "work", Name: "Work", Online: true, AssistantTimelineV1: true}
		ApplyManagerCapabilities(&m, []string{
			assistantwire.CapabilityConfigOwn,
			assistantwire.CapabilityUIPlacementsV1,
		})
		if m.AssistantTimelineV1 || !m.UIPlacementsV1 || m.NeedsUpdate {
			t.Fatalf("unexpected capabilities projection: %+v", m)
		}
		raw := decodeRosterRawManagers(t, []ManagerInfo{m}, "assistant")
		assertRosterTimelineField(t, raw["work"], "work", false)
	})

	t.Run("legacy_and_offline_explicit_false", func(t *testing.T) {
		legacyOnline := ManagerInfo{ID: "legacy", Name: "Legacy", Online: true}
		ApplyManagerCapabilities(&legacyOnline, nil)
		if legacyOnline.AssistantTimelineV1 || !legacyOnline.NeedsUpdate {
			t.Fatalf("legacy online manager = %+v, want AssistantTimelineV1=false and NeedsUpdate=true", legacyOnline)
		}
		offline := ManagerInfo{ID: "offline", Name: "Offline", Online: false}

		raw := decodeRosterRawManagers(t, []ManagerInfo{legacyOnline, offline}, "assistant")
		assertRosterTimelineField(t, raw["legacy"], "legacy", false)
		assertRosterTimelineField(t, raw["offline"], "offline", false)
	})

	t.Run("default_and_non_default_independent", func(t *testing.T) {
		t.Run("default_supported_non_default_unsupported", func(t *testing.T) {
			def := ManagerInfo{ID: "assistant", Name: "Assistant", Online: true, Default: true}
			ApplyManagerCapabilities(&def, []string{
				assistantwire.CapabilityConfigOwn,
				assistantwire.CapabilityAssistantTimelineV1,
			})
			other := ManagerInfo{ID: "work", Name: "Work", Online: true}
			ApplyManagerCapabilities(&other, []string{
				assistantwire.CapabilityConfigOwn,
			})

			raw := decodeRosterRawManagers(t, []ManagerInfo{def, other}, "assistant")
			assertRosterTimelineField(t, raw["assistant"], "assistant", true)
			assertRosterTimelineField(t, raw["work"], "work", false)
		})

		t.Run("default_unsupported_non_default_supported", func(t *testing.T) {
			def := ManagerInfo{ID: "assistant", Name: "Assistant", Online: true, Default: true}
			ApplyManagerCapabilities(&def, []string{
				assistantwire.CapabilityConfigOwn,
			})
			other := ManagerInfo{ID: "work", Name: "Work", Online: true}
			ApplyManagerCapabilities(&other, []string{
				assistantwire.CapabilityConfigOwn,
				assistantwire.CapabilityAssistantTimelineV1,
			})

			raw := decodeRosterRawManagers(t, []ManagerInfo{def, other}, "assistant")
			assertRosterTimelineField(t, raw["assistant"], "assistant", false)
			assertRosterTimelineField(t, raw["work"], "work", true)
		})
	})

	t.Run("preserves_all_manager_capabilities", func(t *testing.T) {
		var m ManagerInfo
		ApplyManagerCapabilities(&m, []string{
			assistantwire.CapabilityConfigOwn,
			assistantwire.CapabilityCountsView,
			assistantwire.CapabilityIntegrationsProjection,
			assistantwire.CapabilityCatalogV1,
			assistantwire.CapabilityFeedTail,
			assistantwire.CapabilityExtensionInfoAccessScoped,
			assistantwire.CapabilityAssistantNewSegment,
			assistantwire.CapabilityAssistantSegments,
			assistantwire.CapabilityAssistantDirectionClear,
			assistantwire.CapabilityAssistantTimelineV1,
			assistantwire.CapabilityUIPlacementsV1,
			devicewire.ContentSearchCapability,
		})
		if m.NeedsUpdate || !m.CountsView || !m.IntegrationsProjectionV1 || !m.CapabilitiesCatalogV1 ||
			!m.FeedTail || !m.ExtensionInfoAccessScoped || !m.AssistantNewSegment || !m.AssistantSegments ||
			!m.AssistantDirectionClear || !m.AssistantTimelineV1 || !m.UIPlacementsV1 || !m.SessionsContentSearch {
			t.Fatalf("all-capabilities projection incomplete: %+v", m)
		}
		ApplyManagerCapabilities(&m, nil)
		if !m.NeedsUpdate || m.CountsView || m.IntegrationsProjectionV1 || m.CapabilitiesCatalogV1 ||
			m.FeedTail || m.ExtensionInfoAccessScoped || m.AssistantNewSegment || m.AssistantSegments ||
			m.AssistantDirectionClear || m.AssistantTimelineV1 || m.UIPlacementsV1 || m.SessionsContentSearch {
			t.Fatalf("empty-capabilities projection did not clear flags: %+v", m)
		}
	})
}
