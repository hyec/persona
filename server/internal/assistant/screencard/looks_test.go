package screencard

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/screen"
)

const (
	askedModel = "  Pick a model\n\n› 1. gpt-6\n  2. gpt-6-mini\n\n  Press enter to confirm or esc to go back\n"
	askedHooks = "  Hooks need review\n  8 hooks are new or changed.\n\n› 1. Review hooks\n  2. Trust all and continue\n  3. Continue without trusting (hooks won't run)\n\n  enter confirm · esc skip\n"
	atShell    = "Goodbye.\n\nuser@computer project % \n"
)

var errNoAnswer = errors.New("no answer")

// recorded is a screen of Codex as it was recorded.
func recorded(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile("../../screen/testdata/codex-" + name + ".txt")
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// cardOf is the card made of row's terminal while it shows text.
func cardOf(row proto.Session, text string) *proto.Interaction {
	ix := Interaction("m", row, text, Dialog(text, "", i18n.Default), time.Unix(900, 0))
	return &ix
}

func TestShownBy(t *testing.T) {
	for _, c := range []struct {
		name, agent, text string
		err               error
		want              shown
	}{
		{"a failed read", "codex", askedModel, errNoAnswer, showsNothing},
		{"a blank screen", "codex", "\n  \n", nil, showsNothing},
		{"a blank screen of Claude", "claude", "\n", nil, showsNothing},
		{"a picker", "codex", askedModel, nil, showsDialog},
		{"a hook review", "codex", askedHooks, nil, showsDialog},
		{"an approval", "codex", recorded(t, "0.163.0-exec-approval-120"), nil, showsDialog},
		{"the transcript over an approval", "codex", recorded(t, "0.153.4-transcript-pending-approval-120"), nil, showsHidden},
		{"the last rows of the transcript, in a tall pane", "codex", strings.Join(strings.SplitAfter(recorded(t, "0.153.4-transcript-pending-approval-120"), "\n")[3:], ""), nil, showsHidden},
		{"a list scrolled past its first rows", "codex", "  14. gpt-6-nano\n  15. gpt-6-old\n\n  Press enter to confirm or esc to cancel\n", nil, showsPart},
		{"the input box", "codex", recorded(t, "0.163.0-empty-120"), nil, showsInput},
		{"a draft in the input box", "codex", recorded(t, "0.153.4-draft-120"), nil, showsInput},
		{"a shell", "codex", atShell, nil, showsElsewhere},
		{"a shell where Claude was", "claude", atShell, nil, showsUnknown},
	} {
		if got := shownBy(c.agent, c.text, Dialog(c.text, "", i18n.Default), c.err); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// A dialog caught while it is drawn, or with its first rows out of the pane, is never its absence: such reads, however
// many, leave the card.
func TestPartOfADialogIsNotItsAbsence(t *testing.T) {
	row := proto.Session{SessionID: "s", Agent: "codex", Status: proto.StatusBlocked}
	for _, asked := range []string{askedModel, askedHooks} {
		card := cardOf(row, "user@computer project % codex\n\n"+asked)
		rows := strings.SplitAfter(asked, "\n")
		for i := range rows {
			for _, text := range []string{strings.Join(rows[:i+1], ""), strings.Join(rows[i:], "")} {
				var p Probes
				d := Dialog(text, "", i18n.Default)
				if shownBy("codex", text, d, nil) == showsInput {
					t.Errorf("read as the input box:\n%s", text)
				}
				if Trim(text) == "" {
					continue // it shows nothing: TestLooksDecideByWhatTheReadsAgreeOn
				}
				for n := range 10 {
					if v := p.look("m", row, card, text, d, nil, time.Unix(int64(1000+30*n), 0)); v != (Verdict{}) {
						t.Errorf("after %d reads: %+v of\n%s", n+1, v, text)
						break
					}
				}
			}
		}
	}
}

// The card goes only by reads that agree: never by one, never by one that says nothing or that the dialog can be under,
// and always in the end. The verdict is worked out here from every read so far, where look keeps two times.
func TestLooksDecideByWhatTheReadsAgreeOn(t *testing.T) {
	transcript, input := recorded(t, "0.153.4-transcript-pending-approval-120"), recorded(t, "0.163.0-empty-120")
	row := proto.Session{SessionID: "s", Agent: "codex", Status: proto.StatusBlocked}
	card, placeholder := cardOf(row, askedModel), &proto.Interaction{Kind: proto.IxScreen}
	d := card.Dialog
	kinds := []struct {
		name, text string
		d          *screen.Dialog
		err        error
	}{
		{"dialog", askedModel, d, nil}, {"shell", atShell, nil, nil}, {"blank", "\n \n", nil, nil}, {"fails", "", nil, errNoAnswer},
		{"half drawn", "  Pick a model\n\n› 1. gpt-6\n", nil, nil}, {"its first row", "  Pick a model\n", nil, nil},
		{"transcript", transcript, nil, nil}, {"input", input, nil, nil},
	}
	watched := func(p *Probes, now time.Time) bool {
		return p.Due(map[[2]string]bool{}, now)[[2]string{"m", "s"}]
	}
	rapid.Check(t, func(t *rapid.T) {
		type read struct {
			kind      string
			elsewhere bool
			at        time.Time
		}
		var p Probes
		var reads []read // since the dialog, or a screen it can be under, was read
		up, lost, now := card, false, time.Unix(1000, 0)
		for range rapid.IntRange(1, 12).Draw(t, "stretches") {
			kind := rapid.SampledFrom(kinds).Draw(t, "shows")
			for range rapid.IntRange(1, 8).Draw(t, "reads") {
				now = now.Add(time.Duration(rapid.IntRange(1, 45).Draw(t, "seconds later")) * time.Second)
				// A placeholder is for any screen without a dialog; without a card there is none to be part of.
				elsewhere := up != placeholder && (kind.name == "shell" || kind.name == "its first row" && up == nil)
				reads = append(reads, read{kind.name, elsewhere, now})
				alone, part := now, now
				for i := len(reads) - 1; i >= 0 && reads[i].elsewhere; i-- {
					alone = reads[i].at
				}
				for i := len(reads) - 1; i >= 0 && reads[i].kind == "half drawn"; i-- {
					part = reads[i].at
				}
				var want Verdict
				switch {
				case kind.name == "dialog":
					up, lost, reads = card, false, nil
				case kind.name == "input":
					up, lost, reads = nil, false, nil // the caller takes the card down (createScreenInteraction)
					want.over = true
				case up == nil && !lost: // no card, and none lost: the terminal is not followed
					reads = nil
				case lost && kind.name == "half drawn" && now.Sub(part) >= 15*time.Second:
					up, lost, reads = placeholder, false, nil // the caller makes a card of it, though it cannot read the dialog
				case elsewhere:
					if want.stop = lost; now.Sub(alone) >= 15*time.Second {
						want = Verdict{down: up, over: true, stop: true}
					}
				case kind.name != "blank" && kind.name != "fails":
					if want.stop = lost; !lost {
						reads = nil
					}
				default:
					if want.stop = lost; up != nil && now.Sub(reads[0].at) >= 2*time.Minute {
						want = Verdict{down: up, reason: proto.DismissedUnreadable, stop: true}
					}
				}
				if got := p.look("m", row, up, kind.text, kind.d, kind.err, now); got != want {
					t.Fatalf("%s at %v after %v: %+v, want %+v", kind.name, now, reads, got, want)
				}
				if want.down != nil {
					up, lost = nil, true
				}
				if watched(&p, now) != (len(reads) > 0) {
					t.Fatalf("read on: %v, after %v", watched(&p, now), reads)
				}
			}
		}
	})
}

// A supervisor's card is not put away: it asks nothing of the owner yet.
func TestSupervisorsCardIsNotPutAway(t *testing.T) {
	var p Probes
	row := proto.Session{SessionID: "s", Agent: "codex", Status: proto.StatusBlocked}
	held := cardOf(row, askedModel)
	held.Delegating = true
	for n := range 20 {
		if v := p.look("m", row, held, "", nil, errNoAnswer, time.Unix(int64(1000+30*n), 0)); v != (Verdict{}) {
			t.Fatalf("after %d reads: %+v", n+1, v)
		}
	}
}

func TestTerminalsAreNotReadOnForEver(t *testing.T) {
	now, at := time.Unix(1000, 0), [2]string{"m", "s"}
	row := proto.Session{SessionID: "s", Agent: "codex", PaneID: "p", Status: proto.StatusBlocked}
	works, away := row, row
	works.Status, away.Status = proto.StatusWorking, proto.StatusUnknown
	lost := func() *Probes {
		p := &Probes{}
		p.look("m", row, cardOf(row, askedModel), "", nil, errNoAnswer, now)
		return p
	}
	watched := func(p *Probes, now time.Time) bool { return p.Due(map[[2]string]bool{}, now)[at] }
	if p := lost(); !watched(p, now.Add(24*time.Hour-time.Second)) || watched(p, now.Add(24*time.Hour)) {
		t.Fatal("reads go on for a day, then stop")
	}
	for _, c := range []struct {
		name    string
		machine string
		lists   [][]proto.Session // ten seconds apart
		want    bool
	}{
		{"it works again", "m", [][]proto.Session{{works}, {works}, {works}}, false},
		{"another computer's list", "other", [][]proto.Session{{works}, {works}, {works}}, true},
		{"one odd list", "m", [][]proto.Session{{row}, {works}, {row}, {works}, {row}}, true},
		{"the computer went away", "m", [][]proto.Session{{away}, {away}, {away}, {away}}, true},
		{"its row is missing", "m", [][]proto.Session{nil, nil, nil, nil}, true},
		{"a second row of it waits", "m", [][]proto.Session{{works, row}, {row, works}, {works, row}}, true},
	} {
		p, at := lost(), now
		for _, list := range c.lists {
			at = at.Add(10 * time.Second)
			p.MovedOn(c.machine, list, nil, at, time.Minute)
		}
		if watched(p, at) != c.want {
			t.Errorf("%s: read on %v, want %v", c.name, !c.want, c.want)
		}
	}
}

// A card put away while its terminal cannot be read comes back as the same one, whatever its computer's lists said
// meanwhile, short of the Agent going on.
func TestPutAwayCardComesBackAsItself(t *testing.T) {
	start := time.Unix(1000, 0)
	card := proto.Interaction{ID: "scr_m_s_rev", MachineID: "m", SessionID: "s"}
	row := proto.Session{SessionID: "s", Agent: "codex", Status: proto.StatusBlocked}
	works, away := row, row
	works.Status, away.Status = proto.StatusWorking, proto.StatusUnknown
	for _, c := range []struct {
		name  string
		every time.Duration
		lists [][]proto.Session // over and over
		back  bool
	}{
		{"nothing changed", 30 * time.Second, [][]proto.Session{{row}}, true},
		{"the computer was away", 30 * time.Second, [][]proto.Session{{away}, nil}, true},
		{"odd lists, put right at once", 10 * time.Second, [][]proto.Session{{row}, {works}, {row}}, true},
		{"the Agent went on", 30 * time.Second, [][]proto.Session{{works}}, false},
		{"the Agent went on, and asks", 30 * time.Second, [][]proto.Session{{row}, {works}, {row}}, false},
	} {
		var p Probes
		now, book := start, PutAway(nil, card, true, true, start)
		for i := range 120 {
			now = now.Add(c.every)
			p.MovedOn("m", c.lists[i%len(c.lists)], book, now, 3*time.Minute)
			p.MovedOn("other", nil, book, now, 3*time.Minute)
		}
		if back, _, _ := Back(book, "m", "s", "scr_m_s_next", true, now, 3*time.Minute); back {
			t.Errorf("%s: another question passed for it", c.name)
		}
		if back, rang, told := Back(book, "m", "s", card.ID, true, now, 3*time.Minute); back != c.back || rang != c.back || told != c.back {
			t.Errorf("%s: back %v, rang %v, told %v", c.name, back, rang, told)
		}
	}
	var p Probes
	book := PutAway(nil, card, true, true, start)
	if p.MovedOn("m", []proto.Session{row}, book, start.Add(24*time.Hour+time.Second), 3*time.Minute); len(book) != 0 {
		t.Error("remembered for longer than its terminal is read")
	}
}

// A dialog left to the computer stays there through reads that say nothing of it; another one is asked.
func TestHandedBackThroughOddReads(t *testing.T) {
	const id = "scr_m_s_rev"
	type read struct {
		shown shown
		id    string
		after int // seconds since the last
		held  bool
	}
	for _, c := range []struct {
		name  string
		reads []read
	}{
		{"nothing, a screen over it and a half-drawn one", []read{{showsNothing, "scr_m_s", 1, true}, {showsHidden, "scr_m_s", 60, true},
			{showsElsewhere, "scr_m_s", 60, true}, {showsDialog, id, 5, true}, {showsElsewhere, "scr_m_s", 60, true}, {showsNothing, "scr_m_s", 20, true}, {showsElsewhere, "scr_m_s", 1, true}, {showsDialog, id, 5, true}}},
		{"another screen that stays: no card of it, and the question is new", []read{{showsElsewhere, "scr_m_s", 1, true}, {showsElsewhere, "scr_m_s", 15, true}, {showsDialog, id, 1, false}}},
		{"its list is scrolled at the computer", []read{{showsPart, "scr_m_s", 1, true}, {showsPart, "scr_m_s", 60, true}, {showsPart, "scr_m_s", 60, true}, {showsDialog, id, 1, true}}},
		{"another dialog", []read{{showsDialog, "scr_m_s_next", 1, false}, {showsDialog, id, 1, false}}},
		{"the input box", []read{{showsInput, "", 1, false}, {showsDialog, id, 1, false}}},
		{"another Agent's unnamed screen", []read{{showsUnknown, "scr_m_s", 1, false}, {showsDialog, id, 1, false}}},
	} {
		var p Probes
		now := time.Unix(1000, 0)
		book := map[string]Gone{id: NewGone("m", "s", now, nil, false, false), "scr_m_t_rev": NewGone("m", "t", now, nil, false, false)}
		for i, r := range c.reads {
			now = now.Add(time.Duration(r.after) * time.Second)
			if held := p.handedBack(book, "m", "s", r.id, r.shown, now); held != r.held {
				t.Errorf("%s: read %d: held back %v, want %v", c.name, i+1, held, r.held)
			}
		}
		if lost := p.Due(map[[2]string]bool{}, now)[[2]string{"m", "s"}]; lost != strings.Contains(c.name, "no card of it") {
			t.Errorf("%s: read on for the next question: %v", c.name, lost)
		}
		if _, ok := book["scr_m_t_rev"]; !ok {
			t.Errorf("%s: it reached another terminal's", c.name)
		}
	}
}

// A question that went, by itself or because nobody could read it, and that the terminal is past, is a new one when it is
// asked again: nothing is remembered of the first.
func TestTheSameQuestionAskedLaterIsNew(t *testing.T) {
	row := proto.Session{SessionID: "s", Agent: "codex", Status: proto.StatusBlocked}
	card := cardOf(row, askedModel)
	input := recorded(t, "0.163.0-empty-120")
	for _, c := range []struct {
		name   string
		shows  []string // half a minute apart, after the card is put away; "" cannot be read
		new    bool
		handed int // cards handed back that are still remembered, one of another terminal
	}{
		{"still not read", []string{"", ""}, false, 2},
		{"a shell, once", []string{atShell, ""}, false, 2},
		{"a shell", []string{atShell, atShell}, true, 1},
		{"the input box", []string{input}, true, 1},
		{"the transcript", []string{recorded(t, "0.153.4-transcript-pending-approval-120"), "", "", ""}, false, 2},
		{"the question itself", []string{askedModel}, false, 2},
		{"another dialog", []string{askedHooks}, true, 2}, // HandedBack sees to that one
	} {
		var p Probes
		var detached map[string]Gone
		handed := map[string]Gone{card.ID: NewGone("m", "s", time.Unix(1000, 0), nil, false, false), "scr_m_t": NewGone("m", "t", time.Unix(1000, 0), nil, false, false)}
		now, up := time.Unix(1000, 0), NewUp(card, true, true)
		read := func(text string) (v Verdict) {
			now = now.Add(30 * time.Second)
			var err error
			if text == "" {
				err = errNoAnswer
			}
			return p.Settle("m", row, up, text, Dialog(text, "", i18n.Default), err, &detached, handed, now)
		}
		for range 4 {
			if v := read(""); v != (Verdict{}) {
				t.Fatalf("%s: taken down early: %+v", c.name, v)
			}
		}
		if v := read(""); v.down != card || v.reason != proto.DismissedUnreadable {
			t.Fatalf("%s: not put away: %+v", c.name, v)
		}
		up = Up{}
		for _, text := range c.shows {
			if v := read(text); v.down != nil {
				t.Fatalf("%s: a second card down: %+v", c.name, v)
			}
		}
		back, rang, _ := Back(detached, "m", "s", card.ID, true, now, 3*time.Minute)
		if back == c.new || rang == c.new {
			t.Errorf("%s: back %v, rang %v", c.name, back, rang)
		}
		if _, other := handed["scr_m_t"]; !other || len(handed) != c.handed {
			t.Errorf("%s: what was handed back: %v", c.name, handed)
		}
	}
}

// Once its card was answered or left to the computer, a terminal is not read on for the failed read before.
func TestATerminalWithoutItsCardIsNotReadOn(t *testing.T) {
	var p Probes
	row := proto.Session{SessionID: "s", Agent: "codex", Status: proto.StatusBlocked}
	p.look("m", row, cardOf(row, askedModel), "", nil, errNoAnswer, time.Unix(1000, 0))
	for _, text := range []string{"", atShell} {
		if v := p.look("m", row, nil, text, nil, nil, time.Unix(1030, 0)); v != (Verdict{}) || len(p.Due(map[[2]string]bool{}, time.Unix(1030, 0))) != 0 {
			t.Fatalf("%q: %+v, read on: %v", text, v, p.looks)
		}
	}
}
