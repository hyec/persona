package extmgr

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/agents"
	"github.com/nwverse/persona/server/internal/proto"
)

// twoBots is machine-b's roster: "Helper" rests with a question waiting, "Nightly" works.
func twoBots() proto.OrcaBotRoster {
	return proto.OrcaBotRoster{Running: true, Bots: []proto.OrcaBot{
		{BotID: "bot-1", Name: "Helper", Agent: "claude", HomeSessionID: "chat-home", SessionID: "persona-1", LastActiveMs: 1000,
			Folder: "/home/example/.orca/bots/helper", NeedsYou: 1, Open: 2, State: proto.OrcaBotStateIdle, LastSaid: "The fix is ready.", Ask: "Merge it?",
			Waiting: []proto.OrcaBotWaiting{{ID: "i1/e1", SessionID: "persona-3", ChatTitle: "Release notes", Ask: "Merge it?", RaisedFolder: "/home/example/.orca/bots/helper"}}},
		{BotID: "bot-2", Name: "Nightly", Agent: "codex", HomeSessionID: "chat-nightly", SessionID: "persona-2", LastActiveMs: 2000,
			Folder: "/home/example/.orca/bots/nightly", State: proto.OrcaBotStateWorking, LastSaid: "Looking."}}}
}

func botSource(bot, name string) string {
	return "bot_" + agents.DiscoveredBot("machine-b", bot, name).ID
}

// botRows are the bots' rows as the apps get them, by title, over GET /api/v1/agents/sessions.
func botRows(t *testing.T, hd http.Handler, path string) map[string]map[string]any {
	t.Helper()
	code, out := do(t, hd, "GET", path, "")
	if code != http.StatusOK {
		t.Fatalf("%s: %d %v", path, code, out)
	}
	list, ok := out["sessions"].([]any)
	if !ok {
		list, _ = out["items"].([]any)
	}
	rows := map[string]map[string]any{}
	for _, x := range list {
		row, _ := x.(map[string]any)
		if summary, ok := row["summary"].(map[string]any); ok { // a paged list's entry
			row = summary
		}
		rows[row["title"].(string)] = row
	}
	return rows
}

// toldOf are the ids of the "agents" events the apps got since the last call.
func toldOf(h *Manager, seen *int) []string {
	events := hubOf(h).broadcastsOf("agents")
	var ids []string
	for _, e := range events[*seen:] {
		for _, id := range e["session_ids"].([]any) {
			ids = append(ids, id.(string))
		}
	}
	*seen = len(events)
	return ids
}

// wantTold fails unless the apps were told of these ids alone since the last call.
func wantTold(t *testing.T, h *Manager, seen *int, what string, want ...string) {
	t.Helper()
	if ids := toldOf(h, seen); !slices.Equal(ids, want) {
		t.Fatalf("%s: told of %v, want %v", what, ids, want)
	}
}

// The list, a session and the paged list carry each bot as its computer's roster last had it, and ask no computer: with
// two bots a list used to cost a call for each.
func TestOrcaBotRowsComeFromTheRoster(t *testing.T) {
	h, peer := orcaBotsManager(t, true)
	peer.set(func(p *orcaBotsPeer) { p.roster = twoBots() })
	h.initAgents()
	mux := http.NewServeMux()
	h.agentRoutes(mux)
	h.discoverOrcaBots(t.Context())
	peer.set(func(p *orcaBotsPeer) { p.calls = nil })

	for _, path := range []string{"/api/v1/agents/sessions", "/api/v1/agents/sessions?limit=20"} {
		rows := botRows(t, mux, path)
		helper, nightly := rows["Helper"], rows["Nightly"]
		if len(rows) != 2 || helper == nil || nightly == nil {
			t.Fatalf("%s: %v", path, rows)
		}
		want := map[string]any{"botId": "bot-1", "machineId": "machine-b", "machineName": "Machine B", "sessionId": "persona-1", "agent": "claude",
			"status": "needs_you", "needsYou": 1.0, "openItems": 2.0, "ask": "Merge it?",
			"waiting": []any{map[string]any{"id": "i1/e1", "sessionId": "persona-3", "ask": "Merge it?"}}} // no title policy: no chatTitle
		got, _ := helper["bot"].(map[string]any)
		if a, b := string(mustJSON(got)), string(mustJSON(want)); a != b || helper["previewText"] != "The fix is ready." || helper["canSend"] != true {
			t.Errorf("%s: bot %s, want %s (row %v)", path, a, b, helper)
		}
		if bot, _ := nightly["bot"].(map[string]any); bot["status"] != "working" || bot["ask"] != nil {
			t.Errorf("%s: the bot at work %v", path, nightly)
		}
	}
	code, out := do(t, mux, "GET", "/api/v1/agents/sessions/"+botSource("bot-1", "Helper")+":endpoint", "")
	if s, _ := out["session"].(map[string]any); code != 200 || s["bot"] == nil {
		t.Errorf("one session: %d %v", code, out)
	}
	if code, out = do(t, mux, "GET", "/api/v1/agents", ""); code != 200 || len(out["sources"].([]any)) != 2 {
		t.Errorf("sources: %d %v", code, out)
	}
	if len(peer.calls) != 0 {
		t.Errorf("a list asked the computer: %v", peer.calls)
	}

	// The assistant's list still names each Home Chat, though this roster has no titles of chats: after its bot.
	res, handled := h.CallTool(t.Context(), "machine-a", "conv-1", orcaBotListTool, json.RawMessage(`{}`), true)
	var told struct{ Bots []orcaBotRow }
	if !handled || res.IsError || json.Unmarshal([]byte(res.Content[0].Text), &told) != nil || len(told.Bots) != 2 ||
		told.Bots[0].HomeChat != "Helper" || told.Bots[1].HomeChat != "Nightly" || told.Bots[0].NeedsYou != 1 || told.Bots[0].Open != 2 {
		t.Errorf("the assistant's list: %+v %+v", res, told)
	}
}

// The apps are told of the bots whose rows changed and of no other, once, and of none after a read with nothing new.
func TestOrcaBotsTellOnlyWhatChanged(t *testing.T) {
	h, peer := orcaBotsManager(t, true)
	peer.set(func(p *orcaBotsPeer) { p.roster = twoBots() })
	h.initAgents()
	h.discoverOrcaBots(t.Context())
	seen := 0
	toldOf(h, &seen)
	h.discoverOrcaBots(t.Context())
	h.agents.PollOnce(t.Context())
	h.agents.PollOnce(t.Context())
	wantTold(t, h, &seen, "nothing changed")
	peer.set(func(p *orcaBotsPeer) {
		b := &p.roster.Bots[1]
		b.State, b.LastSaid, b.LastActiveMs = proto.OrcaBotStateIdle, "Nothing broke.", 3000
	})
	h.discoverOrcaBots(t.Context())
	h.agents.PollOnce(t.Context())
	wantTold(t, h, &seen, "one bot came to rest", botSource("bot-2", "Nightly")+":endpoint")
	list, err := h.agents.Sessions(t.Context(), botSource("bot-2", "Nightly"), "")
	if err != nil || len(list) != 1 || list[0].Bot.Status != proto.BotIdle || list[0].PreviewText != "Nothing broke." || list[0].RankTimeMs != 3000 {
		t.Fatalf("after its turn: %+v %v", list, err)
	}

	// What no row shows is no news: Markdown marks, the title of a chat, another order of the bots. A computer's new name
	// is: it stands in the row of each of its bots.
	peer.set(func(p *orcaBotsPeer) {
		b := &p.roster.Bots[0]
		b.LastSaid, b.HomeTitle = "The **fix** is ready.", "Another title"
		slices.Reverse(p.roster.Bots)
	})
	h.discoverOrcaBots(t.Context())
	wantTold(t, h, &seen, "no row says anything else")
	h.machineByID("machine-b").listed.Store(&MachineConfig{ID: "machine-b", Name: "Studio"})
	h.discoverOrcaBots(t.Context())
	both := slices.Sorted(slices.Values([]string{botSource("bot-1", "Helper") + ":endpoint", botSource("bot-2", "Nightly") + ":endpoint"}))
	wantTold(t, h, &seen, "the computer has another name", both...)
}

// A computer that goes offline keeps its bots, which say they cannot be reached, and are read again as soon as it is
// back. The apps are told of each both times, and of nothing when it was back before anybody could see it gone.
func TestOrcaBotsOfAComputerThatGoesOffline(t *testing.T) {
	h, peer := orcaBotsManager(t, true)
	peer.set(func(p *orcaBotsPeer) { p.roster = twoBots() })
	seen, kept := 0, false
	h.opts.KeepsChatTitle = func(machine, session, folder string) bool { return kept || folder != "/home/example/.orca/bots/helper" }
	h.initAgents()
	h.discoverOrcaBots(t.Context())
	toldOf(h, &seen)
	m := h.machineByID("machine-b")
	online := func(on bool) { m.mu.Lock(); m.online = on; m.mu.Unlock() }
	both := slices.Sorted(slices.Values([]string{botSource("bot-1", "Helper") + ":endpoint", botSource("bot-2", "Nightly") + ":endpoint"}))
	statuses := func() map[string]proto.BotStatus {
		list, err := h.agents.Sessions(t.Context(), "", "")
		out := map[string]proto.BotStatus{}
		for _, s := range list {
			out[s.Title] = s.Bot.Status
			if len(s.Bot.Waiting) > 0 && (s.Bot.Waiting[0].ChatTitle == "") != kept {
				t.Errorf("kept back: %t, and it waits in %+v", kept, s.Bot.Waiting[0])
			}
		}
		if err != nil || len(out) != 2 {
			t.Fatal(out, err)
		}
		return out
	}

	online(false)
	if got := statuses(); got["Helper"] != proto.BotNeedsYou || got["Nightly"] != proto.BotWorking {
		t.Fatalf("a row changed before the apps were told: %v", got)
	}
	read := func() { // the read a connect starts, to its end
		t.Helper()
		peer.set(func(p *orcaBotsPeer) { p.calls = nil })
		h.orcaBotsChanged("machine-b")
		eventually(t, 5*time.Second, "the bots read again", func() bool {
			asked := false
			peer.set(func(p *orcaBotsPeer) { asked = len(p.calls) > 0 })
			h.orcaBots.mu.Lock()
			defer h.orcaBots.mu.Unlock()
			return asked && len(h.orcaBots.reading) == 0
		})
	}
	online(true)
	read()
	wantTold(t, h, &seen, "back before anybody noticed")

	online(false)
	h.discoverOrcaBots(t.Context())
	wantTold(t, h, &seen, "offline", both...)
	if got := statuses(); got["Helper"] != proto.BotUnavailable || got["Nightly"] != proto.BotUnavailable {
		t.Fatalf("offline: %v", got)
	}
	for _, st := range h.agents.Statuses(t.Context()) { // an error would have the apps say that a bot cannot be listed
		if st.Error != "" || st.Providers[0].Available {
			t.Errorf("offline: a listed bot's source says %+v", st)
		}
	}
	h.discoverOrcaBots(t.Context())
	wantTold(t, h, &seen, "still offline")
	kept = true // the title policy changes meanwhile (#50636)
	h.NodeEvent("machine-b", proto.EventOrcaBotsChanged, nil)
	wantTold(t, h, &seen, "another title policy while offline", botSource("bot-1", "Helper")+":endpoint")
	statuses()

	online(true)
	read()
	if got := statuses(); got["Helper"] != proto.BotNeedsYou || got["Nightly"] != proto.BotWorking {
		t.Fatalf("back online: %v", got)
	}
	wantTold(t, h, &seen, "back online", both...)
}

// A node that says its bots changed has them read at once, not at the next look. Any other event is still left to the hub.
func TestOrcaBotsAreReadWhenTheirNodeSaysSo(t *testing.T) {
	h, peer := orcaBotsManager(t, true)
	h.initAgents()
	h.discoverOrcaBots(t.Context())
	peer.set(func(p *orcaBotsPeer) { p.roster.Bots[0].Paused, p.roster.Bots[0].NeedsYou = true, 0 })
	if !h.NodeEvent("machine-b", proto.EventOrcaBotsChanged, json.RawMessage(`{}`)) {
		t.Fatal("the event went on to the hub")
	}
	if h.NodeEvent("machine-b", "sessions.revs", json.RawMessage(`{}`)) {
		t.Fatal("another event was kept from the hub")
	}
	eventually(t, 5*time.Second, "the pause in the row", func() bool {
		list, err := h.agents.Sessions(t.Context(), botSource("bot-1", "Helper"), "")
		return err == nil && len(list) == 1 && list[0].Bot.Status == proto.BotPaused
	})
	h.NodeEvent("machine-gone", proto.EventOrcaBotsChanged, json.RawMessage(`{}`)) // a computer nobody knows: nothing
}

// An endpoint registered by hand for a bot has the same row, also with discovery off, when only such bots are read; one
// for a session keeps asking its computer and has no `bot`. When the bot's Orca stops, the first says so.
func TestOrcaBotRegisteredByHandHasTheSameRow(t *testing.T) {
	h, peer := orcaBotsManager(t, true)
	peer.set(func(p *orcaBotsPeer) { p.roster = twoBots() })
	h.cfg.Bots.Discovery = "off"
	h.cfg.Bots.Endpoints = []agents.BotRegistration{{ID: "mine", Provider: "orca", Title: "My helper", MachineID: "machine-b", BotID: "bot-1"}}
	h.initAgents()
	h.discoverOrcaBots(t.Context())
	list, err := h.agents.Sessions(t.Context(), "", "")
	if err != nil || len(list) != 1 || list[0].Title != "My helper" || list[0].Bot == nil || list[0].Bot.Status != proto.BotNeedsYou || list[0].Bot.SessionID != "persona-1" {
		t.Fatalf("rows %+v %v", list, err)
	}
	if len(h.orcaBots.found) != 0 || h.orcaBots.held.Len() != 1 {
		t.Fatalf("discovery is off: found %v, kept %v", h.orcaBots.found, h.orcaBots.held.Len())
	}
	peer.set(func(p *orcaBotsPeer) { p.roster = proto.OrcaBotRoster{Running: false} })
	h.discoverOrcaBots(t.Context())
	if list, err = h.agents.Sessions(t.Context(), "bot_mine", ""); err != nil || len(list) != 1 || list[0].Bot.Status != proto.BotUnavailable || list[0].CanSend {
		t.Fatalf("after Orca stopped: %+v %v", list, err)
	}

	h, peer = orcaBotsManager(t, true)
	h.cfg.Bots.Discovery = "off"
	h.cfg.Bots.Endpoints = []agents.BotRegistration{{ID: "chat", Provider: "orca", Title: "One chat", MachineID: "machine-b", SessionID: "chat-home"}}
	h.initAgents()
	done, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	h.orcaBotsLoop(done) // nobody wants a bot: it returns at once
	h.discoverOrcaBots(t.Context())
	if done.Err() != nil || slices.ContainsFunc(peer.calls, func(c string) bool { return strings.HasPrefix(c, "agentbot.roster") }) {
		t.Fatalf("with discovery off and no bot registered the computer was asked: %v", peer.calls)
	}
}

// An older node's roster has none of the new facts: its bots' rows say what it knows, and no more.
func TestOrcaBotRowsWithAnOlderNode(t *testing.T) {
	h, _ := orcaBotsManager(t, true) // helperRoster is what a node before #41188 answers
	h.initAgents()
	h.discoverOrcaBots(t.Context())
	list, err := h.agents.Sessions(t.Context(), "", "")
	if err != nil || len(list) != 1 || list[0].Bot == nil {
		t.Fatalf("rows %+v %v", list, err)
	}
	if got, want := string(mustJSON(list[0].Bot)), `{"botId":"bot-1","machineId":"machine-b","machineName":"Machine B","agent":"claude","purpose":"Tidies the workspace.",`+
		`"status":"needs_you","needsYou":1,"openItems":1}`; got != want {
		t.Errorf("bot %s, want %s", got, want)
	}
}
