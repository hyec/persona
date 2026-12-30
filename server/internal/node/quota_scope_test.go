package node

import (
	"path/filepath"
	"sync"
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
)

func TestTerminalQuotaScopeWiredToProfileSources(t *testing.T) {
	home := t.TempDir()
	claudePath := filepath.Join(home, ".claude", "projects", "-home", "s1.jsonl")
	_ = claudePath
	codexHome := filepath.Join(home, ".codex")
	n := &Node{
		mu: sync.Mutex{},

		codices: &codexRegistry{mu: sync.Mutex{}, threads: map[string]codexSource{"t1": {home: codexHome}}},
	}
	for _, tc := range []struct {
		id, agent, want string
	}{
		{"s1", "claude", quotaProfileScope("claude", filepath.Join(home, ".claude"))},
		{"s1", "", quotaProfileScope("claude", filepath.Join(home, ".claude"))},
		{"t1", "codex", quotaProfileScope("codex", codexHome)},
		{"s1", "cursor", ""},
		{"missing", "codex", ""},
	} {
		row := proto.Session{SessionID: tc.id, Agent: tc.agent, TurnErrorKind: proto.TurnErrorUsageLimit}
		n.setTerminalQuotaScope(&row)
		if got := row.QuotaScope(); got != tc.want {
			t.Fatalf("%s/%s scope %q, want %q", tc.id, tc.agent, got, tc.want)
		}
	}
}

func TestAgyProfileRuntimeScopeSurvivesUpdatesHistoryAndReconnect(t *testing.T) {
	host := saidHello(&runtimeConn{hello: runtimeHello{Runtime: agyRuntimeID, Agent: agyAgent}})
	node := &Node{state: newState()}
	row := proto.Session{SessionID: "agy-limited", Launcher: "agy", TurnErrorKind: proto.TurnErrorUsageLimit}
	offline := normalizeRuntimeSessions(host, []proto.Session{row})[0]
	node.state.merge(map[string]sessionState{row.SessionID: {Launcher: "agy@work"}})
	node.decorateState(&offline, false)
	live := node.normalizeRuntimeSessionsWithForkDenied(host, []proto.Session{row}, nil)[0]
	history := node.normalizeRuntimeRowsWithForkDenied(host, []proto.Session{row}, func(_, text string) string { return text }, nil)[0]
	row.Launcher, row.TurnErrorKind = "", ""
	recovered := node.normalizeRuntimeSessionsWithForkDenied(host, []proto.Session{row}, nil)[0]
	for _, session := range []proto.Session{offline, live, history, recovered} {
		if session.Launcher != "agy@work" || session.QuotaScope() != "agy-profile:work" {
			t.Fatalf("launcher %q, scope %q", session.Launcher, session.QuotaScope())
		}
	}
}

func TestCodexAliasQuotaScopesUseConfiguredHomes(t *testing.T) {
	dir := t.TempDir()
	first, second := filepath.Join(dir, "one"), filepath.Join(dir, "two")
	aliases, _ := parseCodexAliases("one\x1fCODEX_HOME=" + first + "\x1fcodex\x1f\x1etwo\x1fCODEX_HOME=" + second + "\x1fcodex\x1f")
	if len(aliases) != 2 || aliases[0].QuotaScope != quotaProfileScope("codex", first) ||
		aliases[1].QuotaScope != quotaProfileScope("codex", second) || aliases[0].QuotaScope == aliases[1].QuotaScope {
		t.Fatalf("Codex accounts: %+v", aliases)
	}
}
