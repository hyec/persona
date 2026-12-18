//go:build !persona_without_computer_use && !persona_core_only

package node

func init() { want = append(want, "computer-use") }
