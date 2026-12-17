package builtin

import (
	"github.com/nwverse/persona/server/internal/agentexec"
	"github.com/nwverse/persona/server/internal/proto"
)

// defaultRegistry is the assembly-time table of the four built-in descriptors.
// It is built once and read-only afterwards; every lookup returns a deep copy
// via the registry/descriptor boundary.
var defaultRegistry = newDefaultRegistry()

func newDefaultRegistry() *agentexec.Registry {
	r := &agentexec.Registry{}
	if err := Register(r); err != nil {
		panic("builtin: " + err.Error())
	}
	return r
}

// DescriptorForFamily resolves a canonical family id or one of its declared
// aliases to the built-in descriptor. A miss (an extension or a family this
// build does not ship) returns false; callers render it generically or fall
// back to the legacy vocabulary rather than failing identification.
func DescriptorForFamily(family string) (agentexec.DriverDescriptor, bool) {
	return defaultRegistry.DescriptorByFamily(family)
}

// WireForFamily projects the matching built-in descriptor onto the additive
// client wire DTO. It returns nil for an unmatched family so callers can leave
// Launcher.Driver empty without an error.
func WireForFamily(family string) *proto.DriverDescriptorWire {
	d, ok := DescriptorForFamily(family)
	if !ok {
		return nil
	}
	w := d.ToWire()
	return &w
}

// EffortSupported reports whether family accepts effort. The descriptor is the
// fact source for the four built-in families; a family without a descriptor
// (for example cursor) keeps the retained proto compatibility vocabulary so
// its historical effort rule is unchanged until it gains a descriptor.
func EffortSupported(family, effort string) bool {
	if d, ok := DescriptorForFamily(family); ok {
		return d.AcceptsEffort(effort)
	}
	return proto.ValidModelRunEffort(family, effort)
}
