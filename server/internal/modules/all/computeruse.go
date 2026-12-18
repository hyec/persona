//go:build !persona_without_computer_use && !persona_core_only

package all

import computeruse "github.com/nwverse/persona/server/internal/modules/computer-use"

// The computer-use module: the ego browser program and the computer peripherals run on the computers
// (internal/modules/all/node); the manager's list holds its manifest, so a hub announces module.computer-use and a
// connected node keeps the ego bridge on. A build with persona_without_computer_use or persona_core_only leaves the
// module out of both composition roots.
func init() { modules = append(modules, computeruse.Module{}) }
