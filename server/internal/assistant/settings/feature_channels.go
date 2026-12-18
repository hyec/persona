package settings

import (
	"fmt"
	"maps"
	"net/http"
	"slices"

	"github.com/nwverse/persona/server/internal/apierr"
	"github.com/nwverse/persona/server/internal/assistant/featurechannel"
	"github.com/nwverse/persona/server/internal/assistant/featurechannel/featurechanneladapt"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/i18n"
)

// AcceptFeatureEdit checks a profile patch's feature channel and per-feature choices before anything is written, health
// saying whether the manager runs the Health module (featurechanneladapt.Check), and refuses a choice the same patch
// also sets through its own setting (feature_set_twice). It writes the refusal, 409 for a removed feature and 400
// otherwise, and says false.
func AcceptFeatureEdit(w http.ResponseWriter, fields ProfileFields, e assistantwire.FeatureEdit, health bool) bool {
	rejection, refused := assistantwire.FeatureEditRejection{}, false
	var modules []featurechannel.Module
	if health {
		modules = append(modules, featurechannel.ModuleHealth())
	}
	featurechanneladapt.Check(e, modules...).Match(func(r assistantwire.FeatureEditRejection) { rejection, refused = r, true }, func() {})
	for _, id := range slices.Sorted(maps.Keys(e.FeatureOverrides)) {
		if !refused && fields.Has(id) {
			rejection, refused = assistantwire.FeatureEditRejection{Code: "feature_set_twice", Feature: id}, true
		}
	}
	if !refused {
		return true
	}
	status, args := http.StatusBadRequest, i18n.Args{"id": rejection.Feature}
	if rejection.Removed {
		status = http.StatusConflict
	}
	var err error
	switch rejection.Code {
	case "unknown_feature_channel":
		err = i18n.Err("assistant-profile.unknown_feature_channel")
	case "unknown_feature":
		err = i18n.Err("assistant-profile.unknown_feature", args)
	case "feature_removed":
		err = i18n.Err("assistant-profile.feature_removed", args)
	case "feature_set_through_ui_labs":
		err = i18n.Err("assistant-profile.feature_set_through_ui_labs", args)
	case "feature_set_twice":
		err = i18n.Err("assistant-profile.feature_set_twice", args)
	case "feature_module_off":
		err = UnavailableModuleSetting(rejection.Feature)
	default:
		err = i18n.Err("assistant-profile.feature_not_per_manager", args)
	}
	apierr.WriteCode(w, status, rejection.Code, err)
	return false
}

// PatchLabs is PatchUILabs on labs, then the edit's feature channel and per-feature choices on labs and r
// (featurechanneladapt.Edit). A stale expected value in the edit is ErrLabsConflict, and nothing changes.
func PatchLabs(labs *assistantwire.UILabs, r *featurechanneladapt.Record, patch assistantwire.UILabs,
	expected map[string]*bool, resets map[string]bool, e assistantwire.FeatureEdit) error {
	if err := PatchUILabs(labs, patch, expected, resets); err != nil {
		return err
	}
	edited, record, err := featurechanneladapt.Edit(*labs, *r, e)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrLabsConflict, err)
	}
	*labs, *r = edited, record
	return nil
}
