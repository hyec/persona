package settings

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/featurechannel/featurechanneladapt"
	"github.com/nwverse/persona/server/internal/assistantwire"
)

// A feature edit the manager cannot write is refused before anything is written: 409 for a removed feature, 400 for
// the rest, with the reason's code; one it can write passes.
func TestAcceptFeatureEditRefusesWithTheReason(t *testing.T) {
	on, canary := true, "canary"
	for _, tc := range []struct {
		name   string
		fields ProfileFields
		edit   assistantwire.FeatureEdit
		status int
		code   string
	}{
		{"a removed feature", nil, assistantwire.FeatureEdit{FeatureOverrides: map[string]*bool{"tasks_kernel": &on}},
			http.StatusConflict, "feature_removed"},
		{"an unknown channel", nil, assistantwire.FeatureEdit{FeatureChannel: &canary}, http.StatusBadRequest,
			"unknown_feature_channel"},
		{"a choice the patch also sets by name", ProfileFields{"review_report": json.RawMessage("false")},
			assistantwire.FeatureEdit{FeatureOverrides: map[string]*bool{"review_report": &on}}, http.StatusBadRequest,
			"feature_set_twice"},
		{"a feature of a module the manager does not run", nil,
			assistantwire.FeatureEdit{FeatureOverrides: map[string]*bool{"health_strength_atlas": &on}}, http.StatusBadRequest,
			"feature_module_off"},
	} {
		w := httptest.NewRecorder()
		if AcceptFeatureEdit(w, tc.fields, tc.edit, false) {
			t.Errorf("%s: accepted", tc.name)
			continue
		}
		var body struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != tc.status || body.Code != tc.code {
			t.Errorf("%s: %d %s (%v), want %d %s", tc.name, w.Code, w.Body.String(), err, tc.status, tc.code)
		}
	}
	w := httptest.NewRecorder()
	if !AcceptFeatureEdit(w, ProfileFields{"feature_overrides": nil},
		assistantwire.FeatureEdit{FeatureOverrides: map[string]*bool{"review_report": &on, "health_strength_atlas": &on}}, true) {
		t.Fatalf("refused a writable choice: %d %s", w.Code, w.Body.String())
	}
}

// PatchLabs writes the feature edit after the Labs patch; a stale expected channel is ErrLabsConflict and changes
// nothing.
func TestPatchLabsWritesTheFeatureEdit(t *testing.T) {
	beta, stable := "beta", "stable"
	var labs assistantwire.UILabs
	var r featurechanneladapt.Record
	if err := PatchLabs(&labs, &r, assistantwire.UILabs{}, nil, nil, assistantwire.FeatureEdit{FeatureChannel: &beta,
		ExpectedFeatureChannel: &stable}); err != nil || r.FeatureChannel != "beta" {
		t.Fatalf("first write: err %v, channel %q", err, r.FeatureChannel)
	}
	err := PatchLabs(&labs, &r, assistantwire.UILabs{}, nil, nil, assistantwire.FeatureEdit{FeatureChannel: &stable,
		ExpectedFeatureChannel: &stable})
	if !errors.Is(err, ErrLabsConflict) || r.FeatureChannel != "beta" {
		t.Fatalf("stale write: err %v, channel %q", err, r.FeatureChannel)
	}
}
