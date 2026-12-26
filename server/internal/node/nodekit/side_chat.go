// Side-chat pure helpers shared by internal/node's side chat orchestration and tests.
package nodekit

import (
	"encoding/json"
	"strings"

	"github.com/nwverse/persona/server/internal/proto"
)

// SideRefusal reports why session s cannot have an Agent side chat, or "" when it can.
func SideRefusal(s proto.Session, assistant bool, subagentSep string) string {
	switch {
	case s.Assistant || assistant:
		return "Side chats are for Agent sessions; branch an assistant chat to a new chat instead"
	case s.IsSubagent || strings.Contains(s.SessionID, subagentSep):
		return "A subagent cannot have a side chat"
	case s.Archived:
		return "This session is archived"
	case s.Starting:
		return "This session is still starting"
	}
	return ""
}

// SideRunning reports whether session s is mid-turn (or waiting on the user within one).
func SideRunning(s proto.Session) bool {
	return s.Status == proto.StatusWorking || s.Status == proto.StatusBlocked
}

// SideItems extracts proto.Item rows from a session.items reply regardless of its concrete shape.
func SideItems(out any) []proto.Item {
	b, err := json.Marshal(out)
	if err != nil {
		return nil
	}
	var page struct {
		Items []proto.Item `json:"items"`
	}
	if json.Unmarshal(b, &page) != nil {
		return nil
	}
	return page.Items
}

// LinkPersonaSides draws each side chat the node opened under the session it was opened from (parent_agent_id),
// matching aliases when either side or parent is listed under an alias and skipping loops or existing parent links.
func LinkPersonaSides(list []proto.Session, links map[string]string) {
	if len(links) == 0 {
		return
	}
	rowOf := make(map[string]string, len(list))
	for i := range list {
		rowOf[list[i].SessionID] = list[i].SessionID
	}
	for i := range list {
		for _, a := range list[i].Aliases() {
			if _, taken := rowOf[a]; !taken {
				rowOf[a] = list[i].SessionID
			}
		}
	}
	parents := map[string]string{}
	for side, parent := range links {
		s, p := rowOf[side], rowOf[parent]
		if s != "" && p != "" && s != p {
			parents[s] = p
		}
	}
	for i := range list {
		s := &list[i]
		if p := parents[s.SessionID]; p != "" && s.ParentAgentID() == "" && !loopsBack(s.SessionID, parents) {
			s.SetParentAgentID(p)
		}
	}
}

func loopsBack(id string, parents map[string]string) bool {
	seen := map[string]bool{}
	for p := parents[id]; p != ""; p = parents[p] {
		if p == id {
			return true
		}
		if seen[p] {
			return false // a loop above id, which does not contain it
		}
		seen[p] = true
	}
	return false
}
