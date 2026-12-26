package nodekit

import (
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
)

func TestLinkPersonaSides(t *testing.T) {
	row := func(id string, aliases ...string) proto.Session {
		s := proto.Session{SessionID: id}
		if len(aliases) > 0 {
			s.SetAliases(aliases)
		}
		return s
	}
	desktop := row("desktop-side")
	desktop.SetParentAgentID("p")
	list := []proto.Session{row("p"), row("side"), row("pane-2", "agy-conv"), row("orphan"), row("a"), row("b"), desktop, row("agy-parent-row", "agy-parent")}
	LinkPersonaSides(list, map[string]string{
		"side":         "p",
		"agy-conv":     "agy-parent",
		"orphan":       "gone",
		"a":            "b",
		"b":            "a",
		"desktop-side": "side",
	})
	got := map[string]string{}
	for i := range list {
		got[list[i].SessionID] = list[i].ParentAgentID()
	}
	want := map[string]string{"p": "", "side": "p", "pane-2": "agy-parent-row", "orphan": "", "a": "", "b": "", "desktop-side": "p", "agy-parent-row": ""}
	for id, w := range want {
		if got[id] != w {
			t.Errorf("%s: parent_agent_id %q, want %q", id, got[id], w)
		}
	}
}

func TestSideRefusalAndRunning(t *testing.T) {
	const sep = "::subagent::"
	for _, c := range []struct {
		s         proto.Session
		assistant bool
		refused   bool
	}{
		{proto.Session{SessionID: "x", Agent: "agy"}, false, false},
		{proto.Session{SessionID: "x", Agent: "codex"}, false, false},
		{proto.Session{SessionID: "x", Assistant: true}, false, true},
		{proto.Session{SessionID: "x"}, true, true},
		{proto.Session{SessionID: "x", IsSubagent: true}, false, true},
		{proto.Session{SessionID: "x" + sep + "y"}, false, true},
		{proto.Session{SessionID: "x", Archived: true}, false, true},
		{proto.Session{SessionID: "x", Starting: true}, false, true},
	} {
		if got := SideRefusal(c.s, c.assistant, sep) != ""; got != c.refused {
			t.Errorf("%+v assistant=%v: refused %v, want %v", c.s.SessionID, c.assistant, got, c.refused)
		}
	}
	for status, want := range map[string]bool{proto.StatusWorking: true, proto.StatusBlocked: true, proto.StatusIdle: false, proto.StatusDone: false, proto.StatusOffline: false} {
		if got := SideRunning(proto.Session{Status: status}); got != want {
			t.Errorf("%s: running %v, want %v", status, got, want)
		}
	}
}
