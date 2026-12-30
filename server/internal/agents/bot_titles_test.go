package agents

import (
	"slices"
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
)

// The names of the chats that wait are in a bot's row only as the title policy of their cards lets them be (#50636): the
// policy is asked with the computer, the session and the folder of the chat, so that the same ids on another computer have an
// answer of their own, and a chat that no list has is judged by the folder. All else a row says is the same either way: the
// entries, where they lead, what they ask, the counts and the status.
func TestHeldBotsNameAChatAsTheTitlePolicyLetsThem(t *testing.T) {
	bot := helperBot()
	bot.BotID, bot.Folder = "a", "/bots/helper"
	bot.Waiting = []proto.OrcaBotWaiting{{ID: "i1/e1", SessionID: "side", ChatTitle: "Release *notes*", Ask: "Merge it?", LastActiveMs: 3, RaisedIn: "side", RaisedFolder: "/bots/helper"},
		{ID: "i2/e1", ChatTitle: "Colors", Ask: "Which blue?", Closed: true, RaisedFolder: "/bots/helper"}, {ID: "chat/x", SessionID: "side-2", OnlyInOrca: true}}
	roster := proto.OrcaBotRoster{Bots: []proto.OrcaBot{bot}, Chats: true}
	sources := map[string]map[proto.OrcaRef][]string{"studio": {"a": {"bot_a", "bot_by_hand"}}, "laptop": {"a": {"bot_a_laptop"}}}
	type asked struct{ machine, session, folder string }
	var kept func(asked) bool
	var held HeldBots
	look := held.UseTitles(func(machine, session, folder string) bool { return kept(asked{machine, session, folder}) })
	hold := func(machine string) []string { return held.Hold(machine, "", roster, true, sources[machine]) }
	titles := func(machine string) (out []string) {
		row, ok := look(machine, "a")
		if !ok {
			t.Fatalf("nothing kept of %s", machine)
		}
		plain := RowOfBot("", "", bot, true).WithChats(true)
		got := row.bot
		got.MachineID, got.Waiting = "", slices.Clone(got.Waiting)
		for i := range got.Waiting {
			out = append(out, got.Waiting[i].ChatTitle)
			got.Waiting[i].ChatTitle, plain.bot.Waiting[i].ChatTitle = "", ""
		}
		if row.bot = got; !row.Same(plain) {
			t.Fatalf("%s: more than the names changed:\n%+v\n%+v", machine, row, plain)
		}
		return out
	}
	want := func(what, machine string, names ...string) {
		t.Helper()
		if got := titles(machine); !slices.Equal(got, names) {
			t.Errorf("%s: %q, want %q", what, got, names)
		}
	}
	none := func(asked) bool { return false }
	kept = none
	hold("studio")
	hold("laptop")
	want("nothing is kept back", "studio", "Release notes", "Colors", "")
	kept = func(a asked) bool { return a == asked{"studio", "side", "/bots/helper"} }
	if got := held.Retitle("studio"); !slices.Equal(got, []string{"bot_a", "bot_by_hand"}) {
		t.Errorf("the rules changed: %v told", got)
	}
	want("one chat is", "studio", "", "Colors", "")
	if got := held.Retitle("laptop"); got != nil {
		t.Errorf("another computer, the same ids: %v told", got)
	}
	want("on another computer", "laptop", "Release notes", "Colors", "")
	if again := append(held.Retitle("studio"), hold("studio")...); again != nil {
		t.Errorf("nothing changed: %v told", again)
	}
	kept = func(a asked) bool { return a.session == "" }
	if got := hold("studio"); !slices.Equal(got, []string{"bot_a", "bot_by_hand"}) {
		t.Errorf("read again under other rules: %v told", got)
	}
	want("a chat no list has is", "studio", "Release notes", "", "")
	held.Hold("studio", "", proto.OrcaBotRoster{}, true, sources["studio"]) // the computer went away
	kept = func(a asked) bool { return a.folder == "/bots/helper" }
	if got := held.Retitle("studio"); !slices.Equal(got, []string{"bot_a", "bot_by_hand"}) {
		t.Errorf("the rules changed while the computer is away: %v told", got)
	}
	if row, _ := look("studio", "a"); slices.ContainsFunc(row.bot.Waiting, func(w proto.SessionBotWaiting) bool { return w.ChatTitle != "" }) || len(row.bot.Waiting) != 3 {
		t.Errorf("of the computer that is away: %+v", row.bot.Waiting)
	}
	kept = none
	held.Retitle("laptop")
	var without HeldBots
	without.Hold("studio", "", roster, true, sources["studio"])
	if row, _ := without.Row("studio", "a"); row.bot.Waiting[0].ChatTitle != "" || row.bot.Waiting[0].Ask != "Merge it?" {
		t.Errorf("without a policy: %+v", row.bot.Waiting[0])
	}
}

// The title of a chat is judged by that chat, wherever its card is (#50712): the open Home Chat has the card of a chat that no
// list has, and may be shown while that one may not. The computer says which chat it is and where it runs, as far as it knows;
// while neither is known there is no title. An older one says it only of a chat that is not the Home Chat.
func TestAWaitingTitleIsJudgedByTheChatItIsOf(t *testing.T) {
	bot := helperBot()
	bot.BotID, bot.Folder, bot.SessionID = "a", "/bots/helper", "home"
	for name, tc := range map[string]struct {
		w      proto.OrcaBotWaiting
		hidden string // the session or the folder the policy keeps back
		asked  [2]string
		shown  bool
	}{
		"in the Home Chat":                             {w: proto.OrcaBotWaiting{SessionID: "home", RaisedIn: "home", RaisedFolder: "/bots/helper"}, asked: [2]string{"home", "/bots/helper"}, shown: true},
		"in another chat":                              {w: proto.OrcaBotWaiting{SessionID: "side", RaisedIn: "side", RaisedFolder: "/bots/helper"}, asked: [2]string{"side", "/bots/helper"}, shown: true},
		"in one no list has, elsewhere":                {w: proto.OrcaBotWaiting{SessionID: "home", RaisedFolder: "/work/app"}, asked: [2]string{"", "/work/app"}, shown: true},
		"in one no list has, in a hidden folder":       {w: proto.OrcaBotWaiting{SessionID: "home", RaisedFolder: "/work/secret"}, hidden: "/work/secret", asked: [2]string{"", "/work/secret"}},
		"in one nothing is known of, the card at home": {w: proto.OrcaBotWaiting{SessionID: "home"}},
		"in one nothing is known of, the card nowhere": {w: proto.OrcaBotWaiting{}},
		"a hidden one that is listed":                  {w: proto.OrcaBotWaiting{SessionID: "side", RaisedIn: "side"}, hidden: "side", asked: [2]string{"side", ""}},
		"an older computer's, in another chat":         {w: proto.OrcaBotWaiting{SessionID: "side"}, asked: [2]string{"side", ""}, shown: true},
		"an older computer's, hidden, in another chat": {w: proto.OrcaBotWaiting{SessionID: "side"}, hidden: "side", asked: [2]string{"side", ""}},
	} {
		tc.w.ID, tc.w.ChatTitle, tc.w.Ask = "i1/e1", "Release notes", "Merge it?"
		bot.Waiting = []proto.OrcaBotWaiting{tc.w}
		var held HeldBots
		var asked [2]string
		look := held.UseTitles(func(_, session, folder string) bool {
			asked = [2]string{session, folder}
			return session == "" && folder == "" || tc.hidden != "" && (session == tc.hidden || folder == tc.hidden)
		})
		held.Hold("studio", "", proto.OrcaBotRoster{Bots: []proto.OrcaBot{bot}}, true, map[proto.OrcaRef][]string{"a": {"bot_a"}})
		row, _ := look("studio", "a")
		w := row.bot.Waiting[0]
		if asked != tc.asked || (w.ChatTitle != "") != tc.shown {
			t.Errorf("%s: the policy was asked of %q, want %q, and the title is %q", name, asked, tc.asked, w.ChatTitle)
		}
		if w.Ask != "Merge it?" || w.SessionID != tc.w.SessionID {
			t.Errorf("%s: the entry itself changed: %+v", name, w)
		}
	}
}
