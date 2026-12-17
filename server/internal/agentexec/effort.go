package agentexec

import "slices"

// AcceptsEffort reports whether this descriptor's driver accepts effort as a
// model.run / start effort selection. An empty effort is always accepted (the
// driver decides its own default). A non-empty value is valid when it is one
// of Vocabulary.EffortLevels or, when Vocabulary.AllowAutoEffort is set, the
// "auto" model-default selection. This is the descriptor-owned replacement
// for the per-family effort switch: the lists and the auto bit are the single
// fact the node and control plane query.
func (d DriverDescriptor) AcceptsEffort(effort string) bool {
	if effort == "" {
		return true
	}
	if d.Vocabulary.AllowAutoEffort && effort == "auto" {
		return true
	}
	return slices.Contains(d.Vocabulary.EffortLevels, EffortLevel(effort))
}
