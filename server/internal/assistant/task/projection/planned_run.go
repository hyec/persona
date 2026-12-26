package projection

import (
	"strings"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/wireids"
)

// PlannedRun is who a launch the manager resolved names, or nil for one without a computer or an engine. What a plan only
// asked for does not count: a launcher may carry the owner's own name, which says no engine. Nor do the model or reasoning
// effort a launcher takes by itself: nobody chose them.
func PlannedRun(launch *assistantwire.ResolvedLaunchWire) *assistantwire.TaskPlannedRun {
	if launch == nil {
		return nil
	}
	machine := wireids.MachineID(strings.TrimSpace(string(launch.Machine)))
	runtime := strings.TrimSpace(launch.Runtime)
	if machine == "" || runtime == "" {
		return nil
	}
	return &assistantwire.TaskPlannedRun{
		MachineID: machine,
		Runtime:   assistantwire.TaskRuntimeName(runtime),
		Model:     assistantwire.TaskModelName(strings.TrimSpace(launch.EffectiveModel())),
		Preset:    assistantwire.TaskPresetName(strings.TrimSpace(launch.Preset)),
		Effort:    assistantwire.TaskEffortName(launch.EffectiveEffort()),
	}
}
