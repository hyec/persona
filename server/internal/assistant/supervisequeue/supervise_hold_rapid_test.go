package supervisequeue

// Rapid independent-oracle property tests for the supervisequeue hold,
// release, gate, timer, queue-order, drain, parked, select, delivery, timeout
// and offline state machines (Refs #40625).
//
// Deterministic witnesses run outside rapid.Check and only touch witnessHits.
// Inside rapid.Check, genHits is incremented only after the real production
// branch result has been checked against the independent oracle. Each test
// owns its hit maps locally; no package-level state is shared.

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/apierr"
	"github.com/nwverse/persona/server/internal/proto"
	"pgregory.net/rapid"
)

type superviseRapidTB interface {
	Fatalf(format string, args ...any)
}

// superviseRapidRequireBranchHits checks the unconditional deterministic
// witnesses first. Under -short, rapid.Check runs fewer examples, so the
// generator requirement returns early only after witnessHits cover the exact
// same required branch set. In default mode both sets are fail-hard.
func superviseRapidRequireBranchHits(t *testing.T, witnessHits, genHits map[string]int, names []string) {
	t.Helper()
	var missingWitness []string
	for _, name := range names {
		if witnessHits[name] == 0 {
			missingWitness = append(missingWitness, name)
		}
	}
	if len(missingWitness) > 0 {
		t.Fatalf("deterministic witness branches never executed: %v (all hits: %v)", missingWitness, witnessHits)
	}
	if testing.Short() {
		return
	}
	var missingGen []string
	for _, name := range names {
		if genHits[name] == 0 {
			missingGen = append(missingGen, name)
		}
	}
	if len(missingGen) > 0 {
		t.Fatalf("generator branches never executed: %v (all hits: %v)", missingGen, genHits)
	}
}

// ---------------------------------------------------------------------------
// Hold backoff, retry, notable and Later
// ---------------------------------------------------------------------------

func superviseOracleHoldBackoff(n int) time.Duration {
	d := HoldMin
	for i := 0; i < n; i++ {
		if d >= HoldMax/2 {
			return HoldMax
		}
		d *= 2
	}
	if d > HoldMax {
		return HoldMax
	}
	return d
}

func superviseOracleHoldNotable(count int) bool {
	if count == 1 {
		return true
	}
	return count > 1 &&
		superviseOracleHoldBackoff(count-1) == HoldMax &&
		superviseOracleHoldBackoff(count-2) < HoldMax
}

func superviseHoldBackoffCheck(tb superviseRapidTB, hits map[string]int, steps int, retrySoon bool, busy string) {
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	h := Hold{}
	for i := 1; i <= steps; i++ {
		var retry time.Time
		if retrySoon && i == 1 {
			retry = now.Add(5 * time.Second)
		}
		h = h.Defer(now, retry, busy)
		wantBackoff := superviseOracleHoldBackoff(i - 1)
		wantUntil := now.Add(wantBackoff)
		if retrySoon && i == 1 && retry.After(now) && retry.Before(wantUntil) {
			wantUntil = retry
		}
		if got := h.Due(time.Time{}); !got.Equal(wantUntil) {
			tb.Fatalf("step %d Due = %v, want %v", i, got, wantUntil)
		}
		if !h.Pending(now) {
			tb.Fatalf("step %d hold is not pending at now", i)
		}
		if got, want := h.Notable(), superviseOracleHoldNotable(i); got != want {
			tb.Fatalf("step %d Notable = %v, want %v", i, got, want)
		}
		if i == 1 {
			hits["defer_first"]++
		}
		if got := h.Due(time.Time{}).Sub(now); got > HoldMin {
			hits["defer_growth"]++
		}
		if retrySoon && i == 1 {
			if got := h.Due(time.Time{}); got.Equal(retry) && retry.Before(now.Add(wantBackoff)) {
				hits["defer_sooner_retry"]++
			}
		}
		if h.Notable() {
			hits["defer_notable"]++
		}
	}
	short := Hold{}.Defer(now, now.Add(time.Second), "")
	long := Hold{}.Defer(now, time.Time{}, "")
	if got := short.Later(long).Due(time.Time{}); !got.Equal(long.Due(time.Time{})) {
		tb.Fatalf("short.Later(long) Due = %v, want %v", got, long.Due(time.Time{}))
	}
	if got := long.Later(short).Due(time.Time{}); !got.Equal(long.Due(time.Time{})) {
		tb.Fatalf("long.Later(short) Due = %v, want %v", got, long.Due(time.Time{}))
	}
	if long.Due(time.Time{}).After(short.Due(time.Time{})) {
		hits["later_longer"]++
	}
}

func TestRapidHoldBackoffAndRetry(t *testing.T) {
	required := []string{"defer_first", "defer_growth", "defer_sooner_retry", "defer_notable", "later_longer"}
	witnessHits := map[string]int{}
	witnesses := []struct {
		steps     int
		retrySoon bool
		busy      string
	}{
		{1, false, ""},
		{1, true, "conv"},
		{2, false, ""},
		{4, false, "conv"},
		{5, false, ""},
	}
	for _, w := range witnesses {
		superviseHoldBackoffCheck(t, witnessHits, w.steps, w.retrySoon, w.busy)
	}
	genHits := map[string]int{}
	rapid.Check(t, func(rt *rapid.T) {
		steps := rapid.IntRange(1, 5).Draw(rt, "steps")
		retrySoon := rapid.Bool().Draw(rt, "retrySoon")
		busy := rapid.SampledFrom([]string{"", "conv"}).Draw(rt, "busy")
		superviseHoldBackoffCheck(rt, genHits, steps, retrySoon, busy)
	})
	superviseRapidRequireBranchHits(t, witnessHits, genHits, required)
}

// ---------------------------------------------------------------------------
// Hold release, InTurn and Holds
// ---------------------------------------------------------------------------

type superviseReleaseScenario struct {
	name, status, to string
	listed           bool
	starting         bool
}

func superviseOracleRelease(status, to string, listed, starting bool) bool {
	if to == "" {
		return false
	}
	if !listed {
		return false
	}
	return status != proto.StatusWorking && !starting
}

func superviseReleaseCheck(tb superviseRapidTB, hits map[string]int, sc superviseReleaseScenario, holdsKind string) {
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	session := proto.Session{SessionID: "conv", Status: sc.status, Starting: sc.starting}
	to := InTurn(session, sc.listed, "conv")
	wantTo := ""
	if sc.listed && (sc.status == proto.StatusWorking || sc.starting) {
		wantTo = "conv"
	}
	if to != wantTo {
		tb.Fatalf("%s InTurn = %q, want %q", sc.name, to, wantTo)
	}
	if to != "" {
		if sc.starting {
			hits["inturn_starting"]++
		} else {
			hits["inturn_working"]++
		}
	} else {
		hits["inturn_not_in_turn"]++
	}
	h := Hold{}.Defer(now, time.Time{}, sc.to)
	var list []proto.Session
	if sc.listed {
		list = []proto.Session{session}
	}
	released, ok := h.Release(list)
	wantChanged := superviseOracleRelease(sc.status, sc.to, sc.listed, sc.starting)
	if ok != wantChanged {
		tb.Fatalf("%s Release ok = %v, want %v", sc.name, ok, wantChanged)
	}
	if got := released.Pending(now); got == wantChanged {
		tb.Fatalf("%s released Pending = %v, changed=%v", sc.name, got, wantChanged)
	}
	if wantChanged {
		if !released.Due(time.Time{}).IsZero() {
			tb.Fatalf("%s released Due = %v, want zero", sc.name, released.Due(time.Time{}))
		}
		hits["release_changed"]++
	} else if sc.to == "" {
		hits["release_keeps_no_to"]++
	} else if !sc.listed {
		hits["release_keeps_unlisted"]++
	} else {
		hits["release_keeps_busy"]++
	}
	next := released.Defer(now, time.Time{}, "")
	if got := next.Due(time.Time{}).Sub(now); got != 2*HoldMin {
		tb.Fatalf("%s next backoff = %v, want %v", sc.name, got, 2*HoldMin)
	}

	var notBefore time.Time
	exact := false
	switch holdsKind {
	case "gathering_soon":
		notBefore = now.Add(500 * time.Millisecond)
	case "gathering_future":
		notBefore = now.Add(2 * time.Second)
	case "exact_future":
		notBefore = now.Add(500 * time.Millisecond)
		exact = true
	case "exact_past":
		notBefore = now
		exact = true
	}
	wantHolds := notBefore.After(now)
	if exact {
		wantHolds = notBefore.After(now)
	} else {
		wantHolds = notBefore.After(now.Add(time.Second))
	}
	gotHolds := Holds(notBefore, now, exact)
	if gotHolds != wantHolds {
		tb.Fatalf("%s Holds(%v, exact=%v) = %v, want %v", sc.name, notBefore, exact, gotHolds, wantHolds)
	}
	if exact {
		if gotHolds {
			hits["holds_exact"]++
		} else {
			hits["holds_exact_false"]++
		}
	} else if gotHolds {
		hits["holds_gathering"]++
	} else {
		hits["holds_gathering_second"]++
	}
}

func TestRapidHoldReleaseAndHolds(t *testing.T) {
	scenarios := []superviseReleaseScenario{
		{"release_changed_idle", proto.StatusIdle, "conv", true, false},
		{"release_changed_offline", proto.StatusOffline, "conv", true, false},
		{"release_keeps_working", proto.StatusWorking, "conv", true, false},
		{"release_keeps_starting", proto.StatusIdle, "conv", true, true},
		{"release_keeps_unlisted", proto.StatusIdle, "conv", false, false},
		{"release_keeps_no_to", proto.StatusIdle, "", true, false},
	}
	holdsKinds := []string{"gathering_soon", "gathering_future", "exact_future", "exact_past"}
	required := []string{
		"release_changed", "release_keeps_busy", "release_keeps_unlisted", "release_keeps_no_to",
		"inturn_working", "inturn_starting", "inturn_not_in_turn",
		"holds_gathering", "holds_gathering_second", "holds_exact", "holds_exact_false",
	}
	witnessHits := map[string]int{}
	for _, sc := range scenarios {
		for _, kind := range holdsKinds {
			superviseReleaseCheck(t, witnessHits, sc, kind)
		}
	}
	genHits := map[string]int{}
	rapid.Check(t, func(rt *rapid.T) {
		sc := scenarios[rapid.IntRange(0, len(scenarios)-1).Draw(rt, "scenario")]
		kind := holdsKinds[rapid.IntRange(0, len(holdsKinds)-1).Draw(rt, "holdsKind")]
		superviseReleaseCheck(rt, genHits, sc, kind)
	})
	superviseRapidRequireBranchHits(t, witnessHits, genHits, required)
}

// ---------------------------------------------------------------------------
// HoldForSessionAt and HoldForSessionInto
// ---------------------------------------------------------------------------

type superviseGateScenario struct {
	name         string
	row          *proto.Session
	supervision  bool
	continuation bool
	branch       string
	usageWait    bool
}

func superviseOracleGate(row *proto.Session, supervision, continuation bool) bool {
	if supervision && row != nil {
		if row.TurnErrorCode == proto.TurnErrorContextStalled {
			return true
		}
		if row.Status != proto.StatusWorking && row.TurnErrorKind == proto.TurnErrorUsageLimit && row.TurnError != "" {
			return true
		}
	}
	return continuation && row != nil && row.Status == proto.StatusBlocked
}

func superviseGateCheck(tb superviseRapidTB, hits map[string]int, sc superviseGateScenario, prefill time.Duration) {
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	want := superviseOracleGate(sc.row, sc.supervision, sc.continuation)
	got := HoldForSessionAt(sc.row, sc.supervision, sc.continuation, now)
	if got != want {
		tb.Fatalf("%s HoldForSessionAt = %v, want %v", sc.name, got, want)
	}
	held := map[string]time.Duration{}
	if prefill > 0 {
		held["conv"] = prefill
	}
	gotInto := HoldForSessionInto(held, "conv", sc.row, sc.supervision, sc.continuation, now)
	if gotInto != want {
		tb.Fatalf("%s HoldForSessionInto = %v, want %v", sc.name, gotInto, want)
	}
	recorded := want && sc.row != nil && sc.row.TurnErrorKind == proto.TurnErrorUsageLimit &&
		sc.row.Status != proto.StatusWorking && sc.row.TurnError != ""
	if recorded {
		wantWait := UsageLimitUnknownRecheck
		if prefill > 0 && prefill < wantWait {
			wantWait = prefill
		}
		if held["conv"] != wantWait {
			tb.Fatalf("%s held wait = %v, want %v", sc.name, held["conv"], wantWait)
		}
		if prefill > 0 && prefill < UsageLimitUnknownRecheck {
			hits["into_kept_smaller"]++
		} else if prefill > UsageLimitUnknownRecheck {
			hits["into_replaced_larger"]++
		}
	} else if prefill > 0 {
		if held["conv"] != prefill || len(held) != 1 {
			tb.Fatalf("%s held = %v, want preserved %v", sc.name, held, prefill)
		}
	} else if len(held) != 0 {
		tb.Fatalf("%s held = %v, want empty", sc.name, held)
	}
	hits[sc.branch]++
	if recorded {
		hits["into_records_usage"]++
	} else {
		hits["into_no_record"]++
	}
}

func TestRapidHoldSessionGate(t *testing.T) {
	scenarios := []superviseGateScenario{
		{
			name: "stalled", branch: "gate_stalled", supervision: true,
			row: &proto.Session{Status: proto.StatusWorking, TurnErrorCode: proto.TurnErrorContextStalled},
		},
		{
			name: "usage", branch: "gate_usage", supervision: true, usageWait: true,
			row: &proto.Session{Status: proto.StatusIdle, TurnErrorKind: proto.TurnErrorUsageLimit, TurnError: "quota"},
		},
		{
			name: "blocked", branch: "gate_blocked", continuation: true,
			row: &proto.Session{Status: proto.StatusBlocked},
		},
		{
			name: "idle_ungated", branch: "gate_ungated", supervision: true,
			row: &proto.Session{Status: proto.StatusIdle},
		},
		{
			name: "working_usage", branch: "gate_usage_while_working", supervision: true,
			row: &proto.Session{Status: proto.StatusWorking, TurnErrorKind: proto.TurnErrorUsageLimit, TurnError: "quota"},
		},
		{
			name: "nil_row", branch: "gate_nil_row", supervision: true, continuation: true,
			row: nil,
		},
	}
	required := []string{
		"gate_stalled", "gate_usage", "gate_blocked", "gate_usage_while_working",
		"gate_nil_row", "gate_ungated", "into_records_usage", "into_no_record",
	}
	witnessHits := map[string]int{}
	for _, sc := range scenarios {
		superviseGateCheck(t, witnessHits, sc, 0)
		superviseGateCheck(t, witnessHits, sc, 10*time.Minute)
	}
	genHits := map[string]int{}
	prefills := []time.Duration{0, time.Minute, 10 * time.Minute}
	rapid.Check(t, func(rt *rapid.T) {
		sc := scenarios[rapid.IntRange(0, len(scenarios)-1).Draw(rt, "scenario")]
		prefill := prefills[rapid.IntRange(0, len(prefills)-1).Draw(rt, "prefill")]
		superviseGateCheck(rt, genHits, sc, prefill)
	})
	superviseRapidRequireBranchHits(t, witnessHits, genHits, required)
}

// ---------------------------------------------------------------------------
// Queue ordering: InsertQueued and OrderQueued
// ---------------------------------------------------------------------------

func superviseTierOf(v int) int { return v % 10 }

func superviseOracleStableOrder(queue []int, pinHead bool) []int {
	out := append([]int(nil), queue...)
	start := 0
	if pinHead && len(out) > 0 {
		start = 1
	}
	for i := start + 1; i < len(out); i++ {
		for j := i; j > start && superviseTierOf(out[j]) < superviseTierOf(out[j-1]); j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

func superviseSameInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func superviseIndexOfInt(values []int, want int) int {
	for i, v := range values {
		if v == want {
			return i
		}
	}
	return -1
}

func superviseQueueModeCheck(tb superviseRapidTB, hits map[string]int, mode string) {
	tierOf := superviseTierOf
	switch mode {
	case "insert_lower":
		prev := InsertQueued([]int(nil), 12, false, tierOf)
		before := append([]int(nil), prev...)
		out := InsertQueued(prev, 20, false, tierOf)
		want := superviseOracleStableOrder([]int{12, 20}, false)
		if !superviseSameInts(out, want) {
			tb.Fatalf("%s InsertQueued = %v, want %v", mode, out, want)
		}
		if !superviseSameInts(prev, before) {
			tb.Fatalf("%s mutated input %v -> %v", mode, before, prev)
		}
		if len(out) == 2 && out[0] == 20 && out[1] == 12 {
			hits["insert_lower_before_head"]++
		}
	case "insert_higher":
		prev := InsertQueued([]int(nil), 10, false, tierOf)
		out := InsertQueued(prev, 22, false, tierOf)
		want := superviseOracleStableOrder([]int{10, 22}, false)
		if !superviseSameInts(out, want) {
			tb.Fatalf("%s InsertQueued = %v, want %v", mode, out, want)
		}
		if len(out) == 2 && out[1] == 22 {
			hits["insert_higher_after"]++
		}
	case "insert_equal":
		prev := InsertQueued([]int(nil), 11, false, tierOf)
		out := InsertQueued(prev, 21, false, tierOf)
		want := superviseOracleStableOrder([]int{11, 21}, false)
		if !superviseSameInts(out, want) {
			tb.Fatalf("%s InsertQueued = %v, want %v", mode, out, want)
		}
		if superviseIndexOfInt(out, 21) > superviseIndexOfInt(out, 11) {
			hits["insert_equal_fifo"]++
		}
	case "pin_lower":
		prev := InsertQueued([]int(nil), 12, true, tierOf)
		out := InsertQueued(prev, 20, true, tierOf)
		want := superviseOracleStableOrder([]int{12, 20}, true)
		if !superviseSameInts(out, want) {
			tb.Fatalf("%s InsertQueued = %v, want %v", mode, out, want)
		}
		if len(out) == 2 && out[0] == 12 && out[1] == 20 {
			hits["pin_preserves_head"]++
		}
	case "coalesce_reorder":
		q := InsertQueued([]int(nil), 10, false, tierOf)
		q = InsertQueued(q, 21, false, tierOf)
		q = InsertQueued(q, 32, false, tierOf)
		input := []int{10, 21, 30}
		if len(q) != 3 {
			tb.Fatalf("%s built queue = %v", mode, q)
		}
		before := append([]int(nil), input...)
		out := OrderQueued(input, false, tierOf)
		want := superviseOracleStableOrder([]int{10, 21, 30}, false)
		if !superviseSameInts(out, want) {
			tb.Fatalf("%s OrderQueued = %v, want %v", mode, out, want)
		}
		if !superviseSameInts(input, before) {
			tb.Fatalf("%s mutated input %v -> %v", mode, before, input)
		}
		if !superviseSameInts(out, input) {
			hits["coalesce_reorders"]++
		}
	case "coalesce_pin_reorder":
		q := InsertQueued([]int(nil), 11, true, tierOf)
		q = InsertQueued(q, 20, true, tierOf)
		q = InsertQueued(q, 31, true, tierOf)
		q = InsertQueued(q, 42, true, tierOf)
		if len(q) != 4 {
			tb.Fatalf("%s built queue = %v", mode, q)
		}
		input := []int{11, 20, 31, 40}
		out := OrderQueued(input, true, tierOf)
		want := superviseOracleStableOrder([]int{11, 20, 31, 40}, true)
		if !superviseSameInts(out, want) {
			tb.Fatalf("%s OrderQueued = %v, want %v", mode, out, want)
		}
		if len(out) == 4 && out[0] == 11 && !superviseSameInts(out[1:], input[1:]) {
			hits["coalesce_pin_reorders"]++
		}
	}
}

func TestRapidQueueOrdering(t *testing.T) {
	modes := []string{
		"insert_lower", "insert_higher", "insert_equal",
		"pin_lower", "coalesce_reorder", "coalesce_pin_reorder",
	}
	required := []string{
		"insert_lower_before_head", "insert_higher_after", "insert_equal_fifo",
		"pin_preserves_head", "coalesce_reorders", "coalesce_pin_reorders",
	}
	witnessHits := map[string]int{}
	for _, mode := range modes {
		superviseQueueModeCheck(t, witnessHits, mode)
	}
	genHits := map[string]int{}
	rapid.Check(t, func(rt *rapid.T) {
		mode := modes[rapid.IntRange(0, len(modes)-1).Draw(rt, "mode")]
		superviseQueueModeCheck(rt, genHits, mode)
	})
	superviseRapidRequireBranchHits(t, witnessHits, genHits, required)
}

// ---------------------------------------------------------------------------
// DrainTurns lifecycle
// ---------------------------------------------------------------------------

type superviseDrainOracle struct {
	tracked       bool
	started       bool
	finished      bool
	waitUntil     time.Time
	settlingUntil time.Time
}

func (o *superviseDrainOracle) begin() {
	o.tracked = true
	o.started = false
	o.finished = false
	o.waitUntil = time.Time{}
}

func (o *superviseDrainOracle) settling(now time.Time, limit time.Duration) {
	o.settlingUntil = now.Add(limit)
}

func (o *superviseDrainOracle) observe(working bool, now time.Time) {
	if !o.tracked {
		return
	}
	if !o.waitUntil.IsZero() && !now.Before(o.waitUntil) {
		o.tracked = false
		return
	}
	if working {
		if !o.waitUntil.IsZero() {
			o.tracked = false
			return
		}
		o.started = true
		o.finished = false
	} else if o.started {
		o.finished = true
	}
}

func (o *superviseDrainOracle) end(waitForStart bool, now time.Time, limit time.Duration) bool {
	if !o.tracked {
		return false
	}
	finished := o.finished
	if waitForStart && !o.started && o.settlingUntil.After(now) {
		o.waitUntil = now.Add(limit)
	} else {
		o.tracked = false
	}
	return finished
}

func (o *superviseDrainOracle) remaining(now time.Time) time.Duration {
	if !o.tracked {
		return 0
	}
	if d := o.waitUntil.Sub(now); d > 0 {
		return d
	}
	return 0
}

func superviseDrainModeCheck(tb superviseRapidTB, hits map[string]int, mode string, limit time.Duration) {
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	var d DrainTurns
	var o superviseDrainOracle
	working := []proto.Session{{SessionID: "conv", Status: proto.StatusWorking}}
	idle := []proto.Session{{SessionID: "conv", Status: proto.StatusIdle}}

	checkEnd := func(waitForStart bool, at time.Time) bool {
		got := d.End("conv", waitForStart, at, limit)
		want := o.end(waitForStart, at, limit)
		if got != want {
			tb.Fatalf("%s End = %v, want %v", mode, got, want)
		}
		return got
	}
	checkRemaining := func(at time.Time) time.Duration {
		got := d.Remaining("conv", at)
		want := o.remaining(at)
		if got != want {
			tb.Fatalf("%s Remaining = %v, want %v", mode, got, want)
		}
		return got
	}
	observe := func(workingNow bool, at time.Time) {
		if workingNow {
			d.Observe(working, at)
		} else {
			d.Observe(idle, at)
		}
		o.observe(workingNow, at)
	}
	begin := func() {
		d.Begin("conv")
		o.begin()
	}
	settling := func(at time.Time) {
		d.Settling("conv", at, limit)
		o.settling(at, limit)
	}

	switch mode {
	case "fast_turn":
		begin()
		observe(true, now)
		observe(false, now)
		if checkEnd(false, now) {
			hits["drain_finished"]++
		}
	case "wait_then_start":
		begin()
		settling(now)
		if checkEnd(true, now) {
			tb.Fatalf("%s finished before start", mode)
		}
		hits["drain_wait_started"]++
		if checkRemaining(now.Add(limit/2)) > 0 {
			hits["drain_remaining_positive"]++
		}
		observe(true, now.Add(limit/2))
		observe(false, now.Add(limit/2))
		if checkEnd(false, now.Add(limit/2)) {
			hits["drain_finished"]++
		}
	case "wait_expires":
		begin()
		settling(now)
		if checkEnd(true, now) {
			tb.Fatalf("%s finished before start", mode)
		}
		if checkRemaining(now.Add(limit)) != 0 {
			tb.Fatalf("%s remaining at deadline is not zero", mode)
		}
		hits["drain_remaining_zero"]++
		hits["drain_wait_expired"]++
		observe(false, now.Add(limit))
		if checkEnd(false, now.Add(limit)) {
			tb.Fatalf("%s finished without start", mode)
		}
	case "idle_without_working":
		begin()
		observe(false, now)
		if checkEnd(false, now) {
			tb.Fatalf("%s finished without working edge", mode)
		}
		hits["drain_not_started_no_finish"]++
	case "end_without_begin":
		if checkEnd(false, now) {
			tb.Fatalf("%s untracked end finished", mode)
		}
		if checkRemaining(now) != 0 {
			tb.Fatalf("%s untracked remaining is not zero", mode)
		}
		hits["drain_untracked_end"]++
	case "settling_without_begin":
		settling(now)
		if checkEnd(true, now) {
			tb.Fatalf("%s settling-only end finished", mode)
		}
		if checkRemaining(now.Add(limit/2)) != 0 {
			tb.Fatalf("%s settling-only remaining is not zero", mode)
		}
		hits["drain_settling_without_begin"]++
	}
}

func TestRapidDrainTurns(t *testing.T) {
	modes := []string{
		"fast_turn", "wait_then_start", "wait_expires",
		"idle_without_working", "end_without_begin", "settling_without_begin",
	}
	required := []string{
		"drain_finished", "drain_wait_started", "drain_remaining_positive",
		"drain_remaining_zero", "drain_wait_expired", "drain_not_started_no_finish",
		"drain_untracked_end", "drain_settling_without_begin",
	}
	limits := []time.Duration{10 * time.Second, time.Minute}
	witnessHits := map[string]int{}
	for _, mode := range modes {
		for _, limit := range limits {
			superviseDrainModeCheck(t, witnessHits, mode, limit)
		}
	}
	genHits := map[string]int{}
	rapid.Check(t, func(rt *rapid.T) {
		mode := modes[rapid.IntRange(0, len(modes)-1).Draw(rt, "mode")]
		limit := limits[rapid.IntRange(0, len(limits)-1).Draw(rt, "limit")]
		superviseDrainModeCheck(rt, genHits, mode, limit)
	})
	superviseRapidRequireBranchHits(t, witnessHits, genHits, required)
}

// ---------------------------------------------------------------------------
// HeldBack conservation
// ---------------------------------------------------------------------------

func TestRapidHeldBackConservation(t *testing.T) {
	required := []string{
		"heldback_add_new", "heldback_add_duplicate", "heldback_take_nonempty",
		"heldback_take_empty", "heldback_second_take_empty",
	}
	ids := []string{"a", "b", "c"}
	check := func(tb superviseRapidTB, hits map[string]int, picks []int) {
		var h HeldBack
		oracle := map[string]bool{}
		hadNew, hadDup := false, false
		for _, p := range picks {
			id := ids[p]
			if oracle[id] {
				hadDup = true
			} else {
				hadNew = true
			}
			oracle[id] = true
			h.Add(id)
		}
		taken := h.Take()
		if len(taken) != len(oracle) {
			tb.Fatalf("Take len = %d, want %d (oracle %v, got %v)", len(taken), len(oracle), oracle, taken)
		}
		for id := range oracle {
			if !taken[id] {
				tb.Fatalf("Take missing %q", id)
			}
		}
		if hadNew {
			hits["heldback_add_new"]++
		}
		if hadDup {
			hits["heldback_add_duplicate"]++
		}
		if len(taken) > 0 {
			hits["heldback_take_nonempty"]++
		} else {
			hits["heldback_take_empty"]++
		}
		if second := h.Take(); len(second) == 0 {
			hits["heldback_second_take_empty"]++
		} else {
			tb.Fatalf("second Take = %v, want empty", second)
		}
	}
	witnessHits := map[string]int{}
	check(t, witnessHits, nil)
	check(t, witnessHits, []int{0, 1})
	check(t, witnessHits, []int{0, 0, 2})
	genHits := map[string]int{}
	rapid.Check(t, func(rt *rapid.T) {
		n := rapid.IntRange(0, 4).Draw(rt, "n")
		picks := make([]int, n)
		for i := 0; i < n; i++ {
			picks[i] = rapid.IntRange(0, len(ids)-1).Draw(rt, fmt.Sprintf("pick%d", i))
		}
		check(rt, genHits, picks)
	})
	superviseRapidRequireBranchHits(t, witnessHits, genHits, required)
}

// ---------------------------------------------------------------------------
// Parked runtime queue classification, selection and recheck wait
// ---------------------------------------------------------------------------

func superviseOracleIdleParked(s proto.Session) bool {
	if s.Status != proto.StatusIdle && s.Status != proto.StatusDone {
		return false
	}
	if s.Starting {
		return false
	}
	if s.Capabilities == nil || s.Capabilities.QueueSendNow == nil || !*s.Capabilities.QueueSendNow {
		return false
	}
	own := len(s.Queued) - int(s.QueuedRelayed)
	if own < 0 {
		own = 0
	}
	if own == 0 {
		return false
	}
	for i := 0; i < own; i++ {
		unconfirmed := false
		if s.Hierarchy != nil {
			for _, idx := range s.Hierarchy.QueuedUnconfirmed {
				if idx == i {
					unconfirmed = true
					break
				}
			}
		}
		if !unconfirmed {
			return true
		}
	}
	return false
}

func TestRapidParkedClassification(t *testing.T) {
	yes, no := true, false
	cases := []struct {
		name     string
		session  proto.Session
		branch   string
		disabled bool
	}{
		{
			name: "idle_parked", branch: "parked_idle_true",
			session: proto.Session{Status: proto.StatusIdle, Queued: []string{"owner"}, Capabilities: &proto.SessionCapabilities{QueueSendNow: &yes}},
		},
		{
			name: "done_parked", branch: "parked_done_true",
			session: proto.Session{Status: proto.StatusDone, Queued: []string{"owner"}, Capabilities: &proto.SessionCapabilities{QueueSendNow: &yes}},
		},
		{
			name: "working", branch: "parked_working_false",
			session: proto.Session{Status: proto.StatusWorking, Queued: []string{"owner"}, Capabilities: &proto.SessionCapabilities{QueueSendNow: &yes}},
		},
		{
			name: "starting", branch: "parked_starting_false",
			session: proto.Session{Status: proto.StatusIdle, Starting: true, Queued: []string{"owner"}, Capabilities: &proto.SessionCapabilities{QueueSendNow: &yes}},
		},
		{
			name: "disabled", branch: "parked_disabled_false", disabled: true,
			session: proto.Session{Status: proto.StatusIdle, Queued: []string{"owner"}, Capabilities: &proto.SessionCapabilities{QueueSendNow: &no}},
		},
		{
			name: "relayed_only", branch: "parked_relayed_only_false",
			session: proto.Session{Status: proto.StatusIdle, Queued: []string{"relayed"}, QueuedRelayed: 1, Capabilities: &proto.SessionCapabilities{QueueSendNow: &yes}},
		},
		{
			name: "unconfirmed_only", branch: "parked_unconfirmed_only_false",
			session: proto.Session{Status: proto.StatusIdle, Queued: []string{"written"}, Hierarchy: &proto.SessionHierarchy{QueuedUnconfirmed: []int{0}}, Capabilities: &proto.SessionCapabilities{QueueSendNow: &yes}},
		},
		{
			name: "unconfirmed_plus_waiting", branch: "parked_unconfirmed_plus_waiting_true",
			session: proto.Session{Status: proto.StatusIdle, Queued: []string{"written", "waiting"}, Hierarchy: &proto.SessionHierarchy{QueuedUnconfirmed: []int{0}}, Capabilities: &proto.SessionCapabilities{QueueSendNow: &yes}},
		},
	}
	required := []string{
		"parked_idle_true", "parked_done_true", "parked_working_false",
		"parked_starting_false", "parked_disabled_false", "parked_relayed_only_false",
		"parked_unconfirmed_only_false", "parked_unconfirmed_plus_waiting_true",
	}
	check := func(tb superviseRapidTB, hits map[string]int, c struct {
		name     string
		session  proto.Session
		branch   string
		disabled bool
	}, useNilCap bool) {
		s := c.session
		if c.disabled && useNilCap {
			s.Capabilities = nil
		}
		want := superviseOracleIdleParked(s)
		got := IdleParkedRuntimeQueue(s)
		if got != want {
			tb.Fatalf("%s IdleParkedRuntimeQueue = %v, want %v", c.name, got, want)
		}
		if got {
			hits[c.branch]++
		} else if c.disabled {
			hits["parked_disabled_false"]++
		} else {
			hits[c.branch]++
		}
	}
	witnessHits := map[string]int{}
	for _, c := range cases {
		check(t, witnessHits, c, false)
		check(t, witnessHits, c, true)
	}
	genHits := map[string]int{}
	rapid.Check(t, func(rt *rapid.T) {
		idx := rapid.IntRange(0, len(cases)-1).Draw(rt, "case")
		useNilCap := rapid.Bool().Draw(rt, "nilCap")
		check(rt, genHits, cases[idx], useNilCap)
	})
	superviseRapidRequireBranchHits(t, witnessHits, genHits, required)
}

func superviseOracleSelectParked(n, picked int, now time.Time, withdrawn, queued []bool, lookAfter []time.Time) (int, time.Duration) {
	if picked >= 0 && picked < n && (queued[picked] || withdrawn[picked]) {
		return picked, 0
	}
	var altWait time.Duration
	for j := 0; j < n; j++ {
		if withdrawn[j] {
			return j, 0
		}
		if !queued[j] {
			continue
		}
		if w := lookAfter[j].Sub(now); w > 0 {
			if altWait == 0 || w < altWait {
				altWait = w
			}
			continue
		}
		return j, 0
	}
	return -1, altWait
}

func TestRapidParkedSelect(t *testing.T) {
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	type scenario struct {
		name      string
		picked    int
		withdrawn []bool
		queued    []bool
		lookAfter []time.Time
		branch    string
	}
	scenarios := []scenario{
		{"picked_withdrawn", 0, []bool{true, false}, []bool{false, false}, []time.Time{{}, {}}, "select_picked_withdrawn"},
		{"picked_due", 0, []bool{false, false}, []bool{true, false}, []time.Time{now.Add(-time.Second), {}}, "select_picked_due"},
		{"alt_withdrawn", 0, []bool{false, true}, []bool{false, false}, []time.Time{{}, {}}, "select_alt_withdrawn"},
		{"alt_due", 0, []bool{false, false}, []bool{false, true}, []time.Time{{}, now}, "select_alt_due"},
		{"wait_min", 0, []bool{false, false, false}, []bool{false, true, true}, []time.Time{{}, now.Add(90 * time.Second), now.Add(30 * time.Second)}, "select_wait_min"},
		{"none", -1, []bool{false, false}, []bool{false, false}, []time.Time{{}, {}}, "select_none"},
	}
	required := []string{
		"select_picked_withdrawn", "select_picked_due", "select_alt_withdrawn",
		"select_alt_due", "select_wait_min", "select_none",
	}
	check := func(tb superviseRapidTB, hits map[string]int, sc scenario) {
		n := len(sc.withdrawn)
		get := func(i int) (bool, bool, time.Time) {
			return sc.withdrawn[i], sc.queued[i], sc.lookAfter[i]
		}
		gotIdx, gotWait := SelectForParkedRuntimeQueue(n, sc.picked, now, get)
		wantIdx, wantWait := superviseOracleSelectParked(n, sc.picked, now, sc.withdrawn, sc.queued, sc.lookAfter)
		if gotIdx != wantIdx || gotWait != wantWait {
			tb.Fatalf("%s SelectForParkedRuntimeQueue = (%d, %v), want (%d, %v)", sc.name, gotIdx, gotWait, wantIdx, wantWait)
		}
		switch {
		case gotIdx == sc.picked && sc.picked >= 0 && sc.withdrawn[sc.picked]:
			hits["select_picked_withdrawn"]++
		case gotIdx == sc.picked && sc.picked >= 0 && sc.queued[sc.picked]:
			hits["select_picked_due"]++
		case gotIdx >= 0 && sc.withdrawn[gotIdx]:
			hits["select_alt_withdrawn"]++
		case gotIdx >= 0 && sc.queued[gotIdx]:
			hits["select_alt_due"]++
		case gotIdx < 0 && gotWait > 0:
			hits["select_wait_min"]++
		case gotIdx < 0 && gotWait == 0:
			hits["select_none"]++
		}
	}
	witnessHits := map[string]int{}
	for _, sc := range scenarios {
		check(t, witnessHits, sc)
	}
	genHits := map[string]int{}
	rapid.Check(t, func(rt *rapid.T) {
		sc := scenarios[rapid.IntRange(0, len(scenarios)-1).Draw(rt, "scenario")]
		check(rt, genHits, sc)
	})
	superviseRapidRequireBranchHits(t, witnessHits, genHits, required)
}

func superviseOracleRecheckWait(lookGap, maxWait time.Duration) time.Duration {
	wait := lookGap
	if wait < time.Minute {
		wait = time.Minute
	}
	if maxWait > 0 && maxWait < wait {
		wait = lookGap
		if maxWait > wait {
			wait = maxWait
		}
	}
	return wait
}

func TestRapidParkedRecheckWait(t *testing.T) {
	required := []string{"recheck_capped", "recheck_zero_maxwait", "recheck_uncapped"}
	gaps := []time.Duration{0, 10 * time.Second, 30 * time.Second, 90 * time.Second}
	maxWaits := []time.Duration{0, 20 * time.Second, 30 * time.Second, 45 * time.Second, 2 * time.Minute}
	check := func(tb superviseRapidTB, hits map[string]int, gap, maxWait time.Duration) {
		got := ParkedDeliveryQueuedRecheckWait(gap, maxWait)
		want := superviseOracleRecheckWait(gap, maxWait)
		if got != want {
			tb.Fatalf("ParkedDeliveryQueuedRecheckWait(%v, %v) = %v, want %v", gap, maxWait, got, want)
		}
		base := gap
		if base < time.Minute {
			base = time.Minute
		}
		switch {
		case maxWait == 0:
			hits["recheck_zero_maxwait"]++
		case maxWait < base:
			hits["recheck_capped"]++
		default:
			hits["recheck_uncapped"]++
		}
	}
	witnessHits := map[string]int{}
	for _, gap := range gaps {
		for _, maxWait := range maxWaits {
			check(t, witnessHits, gap, maxWait)
		}
	}
	genHits := map[string]int{}
	rapid.Check(t, func(rt *rapid.T) {
		gap := gaps[rapid.IntRange(0, len(gaps)-1).Draw(rt, "gap")]
		maxWait := maxWaits[rapid.IntRange(0, len(maxWaits)-1).Draw(rt, "maxWait")]
		check(rt, genHits, gap, maxWait)
	})
	superviseRapidRequireBranchHits(t, witnessHits, genHits, required)
}

// ---------------------------------------------------------------------------
// PickRelayIndex selection
// ---------------------------------------------------------------------------

type supervisePickCandidate struct {
	hold        time.Duration
	stuck       bool
	owner       bool
	urgentConv  bool
	rank        int
	queuedSince time.Time
}

func superviseOraclePickRelay(items []supervisePickCandidate, now time.Time, maxWait time.Duration, urgentRelay bool) (int, time.Duration) {
	normalize := func(m supervisePickCandidate) supervisePickCandidate {
		if !urgentRelay {
			m.urgentConv = false
			if m.rank == RankUrgentP0 || m.rank == RankUrgent {
				m.rank = RankOther
			}
		}
		return m
	}
	idx := -1
	stuck := -1
	var wait time.Duration
	for j, m := range items {
		if m.hold > 0 {
			if wait == 0 || m.hold < wait {
				wait = m.hold
			}
			continue
		}
		if m.stuck && stuck < 0 && (m.queuedSince.IsZero() || now.Sub(m.queuedSince) < maxWait) {
			stuck = j
			continue
		}
		m = normalize(m)
		if idx < 0 {
			idx = j
			continue
		}
		picked := normalize(items[idx])
		if m.owner != picked.owner {
			if m.owner {
				idx = j
			}
			continue
		}
		if min(m.rank, picked.rank) <= RankDecision && m.rank != picked.rank {
			if m.rank < picked.rank {
				idx = j
			}
			continue
		}
		aged := !m.queuedSince.IsZero() && now.Sub(m.queuedSince) >= maxWait
		pickedAged := !picked.queuedSince.IsZero() && now.Sub(picked.queuedSince) >= maxWait
		if aged || pickedAged {
			if aged && (!pickedAged || m.queuedSince.Before(picked.queuedSince)) {
				idx = j
			}
			continue
		}
		if m.urgentConv != picked.urgentConv {
			if m.urgentConv {
				idx = j
			}
			continue
		}
		if m.urgentConv && m.rank != picked.rank {
			if m.rank < picked.rank {
				idx = j
			}
			continue
		}
		if m.rank < picked.rank {
			idx = j
		}
	}
	if idx < 0 {
		idx = stuck
	}
	if idx >= 0 {
		wait = 0
	}
	return idx, wait
}

func TestRapidPickRelayIndex(t *testing.T) {
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	type mode struct {
		name        string
		urgentRelay bool
		candidates  []supervisePickCandidate
		branch      string
	}
	modes := []mode{
		{
			name: "answer_over_report", urgentRelay: true, branch: "pick_decision_rank",
			candidates: []supervisePickCandidate{
				{rank: RankReport},
				{rank: RankAnswer},
			},
		},
		{
			name: "owner_over_answer", urgentRelay: true, branch: "pick_owner",
			candidates: []supervisePickCandidate{
				{rank: RankReport, owner: true},
				{rank: RankAnswer},
			},
		},
		{
			name: "aged_oldest", urgentRelay: true, branch: "pick_aged",
			candidates: []supervisePickCandidate{
				{rank: RankReport, queuedSince: now},
				{rank: RankOther, queuedSince: now.Add(-10 * time.Minute)},
			},
		},
		{
			name: "urgent_conv_first", urgentRelay: true, branch: "pick_urgent_conv",
			candidates: []supervisePickCandidate{
				{rank: RankReport},
				{rank: RankOther, urgentConv: true},
			},
		},
		{
			name: "report_before_other", urgentRelay: true, branch: "pick_rank",
			candidates: []supervisePickCandidate{
				{rank: RankReport},
				{rank: RankOther},
			},
		},
		{
			name: "held_wait", urgentRelay: true, branch: "pick_all_held",
			candidates: []supervisePickCandidate{
				{hold: 30 * time.Second, rank: RankOther},
				{hold: 60 * time.Second, rank: RankOther},
			},
		},
		{
			name: "stuck_after_held", urgentRelay: true, branch: "pick_stuck_fallback",
			candidates: []supervisePickCandidate{
				{stuck: true, rank: RankOther},
				{hold: 30 * time.Second, rank: RankOther},
			},
		},
		{
			name: "urgent_disabled_report_first", urgentRelay: false, branch: "pick_urgent_disabled",
			candidates: []supervisePickCandidate{
				{rank: RankReport},
				{rank: RankUrgent},
			},
		},
		{
			name: "empty_candidates", urgentRelay: true, branch: "pick_empty",
			candidates: nil,
		},
	}
	required := []string{
		"pick_decision_rank", "pick_owner", "pick_aged", "pick_urgent_conv",
		"pick_rank", "pick_all_held", "pick_stuck_fallback", "pick_urgent_disabled", "pick_empty",
	}
	check := func(tb superviseRapidTB, hits map[string]int, m mode) {
		candidates := make([]RelayCandidate, len(m.candidates))
		for i, c := range m.candidates {
			candidates[i] = NewRelayCandidate(c.hold, c.stuck, c.owner, c.urgentConv, c.rank, c.queuedSince)
		}
		gotIdx, gotWait := PickRelayIndex(candidates, now, 5*time.Minute, m.urgentRelay)
		wantIdx, wantWait := superviseOraclePickRelay(m.candidates, now, 5*time.Minute, m.urgentRelay)
		if gotIdx != wantIdx || gotWait != wantWait {
			tb.Fatalf("%s PickRelayIndex = (%d, %v), want (%d, %v)", m.name, gotIdx, gotWait, wantIdx, wantWait)
		}
		hits[m.branch]++
	}
	witnessHits := map[string]int{}
	for _, m := range modes {
		check(t, witnessHits, m)
	}
	genHits := map[string]int{}
	rapid.Check(t, func(rt *rapid.T) {
		reps := rapid.IntRange(1, 2).Draw(rt, "reps")
		for i := 0; i < reps; i++ {
			m := modes[rapid.IntRange(0, len(modes)-1).Draw(rt, fmt.Sprintf("mode%d", i))]
			check(rt, genHits, m)
		}
	})
	superviseRapidRequireBranchHits(t, witnessHits, genHits, required)
}

// ---------------------------------------------------------------------------
// DeliveredTracker retention and dedup
// ---------------------------------------------------------------------------

type superviseOracleDelivered struct {
	byTarget map[string]map[string]time.Time
}

func (o *superviseOracleDelivered) record(target string, keys []string, now time.Time) {
	if target == "" || len(keys) == 0 {
		return
	}
	if o.byTarget == nil {
		o.byTarget = map[string]map[string]time.Time{}
	}
	m := o.byTarget[target]
	if m == nil {
		m = map[string]time.Time{}
		o.byTarget[target] = m
	}
	cutoff := now.Add(-24 * time.Hour)
	for k, at := range m {
		if at.Before(cutoff) {
			delete(m, k)
		}
	}
	for _, k := range keys {
		m[k] = now
	}
}

func (o *superviseOracleDelivered) has(target, key string) bool {
	_, ok := o.byTarget[target][key]
	return ok
}

func (o *superviseOracleDelivered) snapshot(target string) map[string]time.Time {
	out := map[string]time.Time{}
	for k, v := range o.byTarget[target] {
		out[k] = v
	}
	return out
}

func superviseDeliveredCompare(tb superviseRapidTB, tracker *DeliveredTracker, oracle *superviseOracleDelivered, target string, keys []string) {
	for _, key := range keys {
		if got, want := tracker.Has(target, key), oracle.has(target, key); got != want {
			tb.Fatalf("Has(%q, %q) = %v, want %v", target, key, got, want)
		}
	}
	got := tracker.Snapshot(target)
	want := oracle.snapshot(target)
	if len(got) != len(want) {
		tb.Fatalf("Snapshot(%q) len = %d, want %d", target, len(got), len(want))
	}
	for key := range want {
		if _, ok := got[key]; !ok {
			tb.Fatalf("Snapshot(%q) missing %q", target, key)
		}
	}
}

func TestRapidDeliveredTracker(t *testing.T) {
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	keys := []string{SignalKey("sig", "k1"), SignalKey("sig", "k2")}
	required := []string{
		"record_new", "record_duplicate", "record_second_key", "record_pruned_old",
		"record_ignored_empty", "query_hit", "query_miss", "snapshot_isolated",
	}
	modes := []string{
		"new_then_duplicate", "two_keys_then_snapshot", "prune_old_key",
		"ignore_empty_keys", "ignore_empty_target", "query_miss_and_hit",
	}
	check := func(tb superviseRapidTB, hits map[string]int, mode string) {
		var tracker DeliveredTracker
		oracle := &superviseOracleDelivered{}
		record := func(target string, batch []string, at time.Time) {
			before := map[string]bool{}
			for _, k := range keys {
				before[k] = oracle.has(target, k)
			}
			tracker.Record(target, batch, at)
			oracle.record(target, batch, at)
			superviseDeliveredCompare(tb, &tracker, oracle, "target", keys)
			if target == "" || len(batch) == 0 {
				hits["record_ignored_empty"]++
				return
			}
			for _, k := range batch {
				if before[k] {
					hits["record_duplicate"]++
				} else {
					hits["record_new"]++
				}
			}
			if before[keys[0]] && !oracle.has(target, keys[0]) {
				hits["record_pruned_old"]++
			}
			if before[keys[0]] && oracle.has(target, keys[1]) {
				hits["record_second_key"]++
			}
		}
		switch mode {
		case "new_then_duplicate":
			record("target", []string{keys[0]}, now)
			record("target", []string{keys[0]}, now)
		case "two_keys_then_snapshot":
			record("target", []string{keys[0]}, now)
			record("target", []string{keys[1]}, now)
			snap := tracker.Snapshot("target")
			delete(snap, keys[0])
			snap["injected"] = now
			superviseDeliveredCompare(tb, &tracker, oracle, "target", keys)
			if tracker.Has("target", keys[0]) && !tracker.Has("target", "injected") {
				hits["snapshot_isolated"]++
			}
		case "prune_old_key":
			record("target", []string{keys[0]}, now)
			record("target", []string{keys[1]}, now.Add(25*time.Hour))
		case "ignore_empty_keys":
			record("target", []string{keys[0]}, now)
			record("target", nil, now)
		case "ignore_empty_target":
			record("target", []string{keys[0]}, now)
			record("", []string{keys[1]}, now)
		case "query_miss_and_hit":
			record("target", []string{keys[0]}, now)
			if tracker.Has("target", keys[0]) && oracle.has("target", keys[0]) {
				hits["query_hit"]++
			}
			if !tracker.Has("target", keys[1]) && !oracle.has("target", keys[1]) {
				hits["query_miss"]++
			}
		}
	}
	witnessHits := map[string]int{}
	for _, mode := range modes {
		check(t, witnessHits, mode)
	}
	genHits := map[string]int{}
	rapid.Check(t, func(rt *rapid.T) {
		mode := modes[rapid.IntRange(0, len(modes)-1).Draw(rt, "mode")]
		check(rt, genHits, mode)
	})
	superviseRapidRequireBranchHits(t, witnessHits, genHits, required)
}

// ---------------------------------------------------------------------------
// UnconfirmedRestDue threshold and tell-once
// ---------------------------------------------------------------------------

type superviseOracleUnconfirmed struct {
	key   string
	since time.Time
	told  bool
	known bool
}

func superviseOracleUnconfirmedKey(s proto.Session) string {
	own := len(s.Queued) - int(s.QueuedRelayed)
	if s.Hierarchy == nil || own <= 0 {
		return ""
	}
	var texts []string
	for _, idx := range s.Hierarchy.QueuedUnconfirmed {
		if idx >= 0 && idx < own {
			texts = append(texts, s.Queued[idx])
		}
	}
	sort.Strings(texts)
	var compact []string
	for _, text := range texts {
		if len(compact) == 0 || compact[len(compact)-1] != text {
			compact = append(compact, text)
		}
	}
	return strings.Join(compact, "\x00")
}

func (o *superviseOracleUnconfirmed) due(s proto.Session, now time.Time, after time.Duration) bool {
	key := superviseOracleUnconfirmedKey(s)
	if key == "" {
		o.known = false
		return false
	}
	if !o.known || o.key != key {
		o.key = key
		o.since = now
		o.told = false
		o.known = true
	}
	if (s.Status != proto.StatusIdle && s.Status != proto.StatusDone) || s.Starting {
		o.since = now
	} else if !o.told && now.Sub(o.since) >= after {
		o.told = true
		return true
	}
	return false
}

func superviseUnconfirmedStep(tb superviseRapidTB, tracker *SetupTracker, oracle *superviseOracleUnconfirmed, s proto.Session, now time.Time, after time.Duration) bool {
	due := tracker.UnconfirmedRestDue([]proto.Session{s}, now, after)
	want := oracle.due(s, now, after)
	if len(due) != 0 && len(due) != 1 {
		tb.Fatalf("UnconfirmedRestDue returned %d sessions, want at most 1", len(due))
	}
	got := len(due) == 1
	if got != want {
		tb.Fatalf("UnconfirmedRestDue due = %v, want %v", got, want)
	}
	if got && due[0].SessionID != s.SessionID {
		tb.Fatalf("UnconfirmedRestDue session = %q, want %q", due[0].SessionID, s.SessionID)
	}
	return got
}

func superviseRestSession(status string, starting bool, texts []string, unconfirmed []int) proto.Session {
	s := proto.Session{SessionID: "conv", Status: status, Starting: starting, Queued: texts}
	if unconfirmed != nil {
		s.Hierarchy = &proto.SessionHierarchy{QueuedUnconfirmed: unconfirmed}
	}
	return s
}

func superviseUnconfirmedModeCheck(tb superviseRapidTB, hits map[string]int, mode string, after time.Duration) {
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	var tracker SetupTracker
	oracle := &superviseOracleUnconfirmed{}
	step := func(s proto.Session, at time.Time) bool {
		return superviseUnconfirmedStep(tb, &tracker, oracle, s, at, after)
	}
	idle := superviseRestSession(proto.StatusIdle, false, []string{"owner msg"}, []int{0})
	switch mode {
	case "threshold_told_once":
		if step(idle, now) {
			tb.Fatalf("%s due at start", mode)
		}
		if step(idle, now.Add(after/3)) || step(idle, now.Add(2*after/3)) {
			tb.Fatalf("%s due before threshold", mode)
		}
		hits["rest_not_due_before_threshold"]++
		if !step(idle, now.Add(after)) {
			tb.Fatalf("%s not due at threshold", mode)
		}
		hits["rest_due_once"]++
		if step(idle, now.Add(2*after)) {
			tb.Fatalf("%s due twice", mode)
		}
		hits["rest_told_once"]++
	case "not_due_before_threshold":
		if step(idle, now) {
			tb.Fatalf("%s due at start", mode)
		}
		if step(idle, now.Add(after-time.Second)) {
			tb.Fatalf("%s due before threshold", mode)
		}
		hits["rest_not_due_before_threshold"]++
	case "work_resets_since":
		if step(idle, now) {
			tb.Fatalf("%s due at start", mode)
		}
		if step(idle, now.Add(after/2)) {
			tb.Fatalf("%s due early", mode)
		}
		working := superviseRestSession(proto.StatusWorking, false, []string{"owner msg"}, []int{0})
		if step(working, now.Add(after)) {
			tb.Fatalf("%s due while working", mode)
		}
		if step(idle, now.Add(after+after/2)) {
			tb.Fatalf("%s due after work reset", mode)
		}
		hits["rest_work_resets_since"]++
	case "key_change_retells":
		if step(idle, now) {
			tb.Fatalf("%s due at start", mode)
		}
		if !step(idle, now.Add(after)) {
			tb.Fatalf("%s not due at threshold", mode)
		}
		changed := superviseRestSession(proto.StatusIdle, false, []string{"new msg"}, []int{0})
		changedAt := now.Add(after + after/2)
		if step(changed, changedAt) {
			tb.Fatalf("%s due immediately after key change", mode)
		}
		if !step(changed, changedAt.Add(after)) {
			tb.Fatalf("%s not due after key change threshold", mode)
		}
		hits["rest_key_change_resets"]++
	case "no_unconfirmed_forgets":
		if step(idle, now) {
			tb.Fatalf("%s due at start", mode)
		}
		cleared := superviseRestSession(proto.StatusIdle, false, []string{"owner msg"}, nil)
		if step(cleared, now.Add(after/2)) {
			tb.Fatalf("%s due without unconfirmed message", mode)
		}
		if step(idle, now.Add(after)) {
			tb.Fatalf("%s did not restart after forget", mode)
		}
		if !step(idle, now.Add(2*after)) {
			tb.Fatalf("%s not due after restarted threshold", mode)
		}
		hits["rest_no_unconfirmed_forgets"]++
	case "starting_resets":
		if step(idle, now) {
			tb.Fatalf("%s due at start", mode)
		}
		starting := superviseRestSession(proto.StatusIdle, true, []string{"owner msg"}, []int{0})
		if step(starting, now.Add(after)) {
			tb.Fatalf("%s due while starting", mode)
		}
		if step(idle, now.Add(after+after/2)) {
			tb.Fatalf("%s due after starting reset", mode)
		}
		hits["rest_starting_resets"]++
	}
}

func TestRapidUnconfirmedRest(t *testing.T) {
	required := []string{
		"rest_not_due_before_threshold", "rest_due_once", "rest_told_once",
		"rest_work_resets_since", "rest_key_change_resets",
		"rest_no_unconfirmed_forgets", "rest_starting_resets",
	}
	modes := []string{
		"threshold_told_once", "not_due_before_threshold", "work_resets_since",
		"key_change_retells", "no_unconfirmed_forgets", "starting_resets",
	}
	afters := []time.Duration{10 * time.Minute, 30 * time.Minute}
	witnessHits := map[string]int{}
	for _, mode := range modes {
		for _, after := range afters {
			superviseUnconfirmedModeCheck(t, witnessHits, mode, after)
		}
	}
	genHits := map[string]int{}
	rapid.Check(t, func(rt *rapid.T) {
		mode := modes[rapid.IntRange(0, len(modes)-1).Draw(rt, "mode")]
		after := afters[rapid.IntRange(0, len(afters)-1).Draw(rt, "after")]
		superviseUnconfirmedModeCheck(rt, genHits, mode, after)
	})
	superviseRapidRequireBranchHits(t, witnessHits, genHits, required)
}

// ---------------------------------------------------------------------------
// AdvanceRelayLook delivery-queued timeout
// ---------------------------------------------------------------------------

func superviseOracleDeliveryGap(elapsed, lookGap, maxWait time.Duration) time.Duration {
	gap := lookGap
	if elapsed >= 5*time.Minute {
		if gap < time.Minute {
			gap = time.Minute
		}
	} else if elapsed >= time.Minute {
		if gap < 30*time.Second {
			gap = 30 * time.Second
		}
	}
	if maxWait > 0 {
		remaining := maxWait - elapsed
		if remaining > 0 && remaining < gap {
			gap = remaining
			if gap < lookGap {
				gap = lookGap
			}
		}
	}
	return gap
}

func superviseOracleAdvanceLook(
	deliveryQueued bool, looks int, lookAfter time.Time,
	triedAt, doubtedAt, queuedAt, at, now time.Time,
	lookGap, maxWait time.Duration, lookLimit int,
) (time.Duration, time.Duration, bool, bool, int, time.Time) {
	dq := deliveryQueued
	lk := looks
	la := lookAfter
	if dq {
		var since time.Time
		switch {
		case !triedAt.IsZero():
			since = triedAt
		case !doubtedAt.IsZero():
			since = doubtedAt
		case !queuedAt.IsZero():
			since = queuedAt
		default:
			since = at
		}
		var elapsed time.Duration
		if since.IsZero() {
			if maxWait > 0 {
				elapsed = maxWait
			}
		} else if d := now.Sub(since); d > 0 {
			elapsed = d
		}
		expired := maxWait <= 0 || since.IsZero() || now.Sub(since) >= maxWait
		if !expired {
			wait := superviseOracleDeliveryGap(elapsed, lookGap, maxWait)
			la = now.Add(wait)
			return wait, 0, false, dq, lk, la
		}
		dq = false
		lk = min(lk+1, lookLimit)
		la = now.Add(lookGap)
		return lookGap, elapsed, true, dq, lk, la
	}
	lk = min(lk+1, lookLimit)
	la = now.Add(lookGap)
	return lookGap, 0, false, dq, lk, la
}

func TestRapidAdvanceRelayLook(t *testing.T) {
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	required := []string{
		"look_queued_under_minute", "look_queued_floor_30s", "look_queued_floor_1m",
		"look_queued_clamped", "look_queued_expired", "look_released_clears",
		"look_released_updates_schedule", "look_since_tried", "look_since_doubted",
		"look_since_queued", "look_since_at",
	}
	type lookMode struct {
		name     string
		elapsed  time.Duration
		maxWait  time.Duration
		forceGap time.Duration
	}
	modes := []lookMode{
		{"under_minute", 20 * time.Second, 10 * time.Minute, 0},
		{"floor_30s", 2 * time.Minute, 10 * time.Minute, 0},
		{"floor_1m", 5 * time.Minute, 10 * time.Minute, 0},
		{"clamped", 80 * time.Second, 90 * time.Second, 5 * time.Second},
		{"expired_cap", time.Minute, time.Minute, 0},
		{"expired_zero_cap", time.Minute, 0, 0},
	}
	sinceModes := []string{"tried", "doubted", "queued", "at"}
	lookGaps := []time.Duration{5 * time.Second, 30 * time.Second, 60 * time.Second}

	check := func(tb superviseRapidTB, hits map[string]int, m lookMode, sinceMode string, lookGap time.Duration, looks, lookLimit int) {
		if m.forceGap > 0 {
			lookGap = m.forceGap
		}
		since := now.Add(-m.elapsed)
		var triedAt, doubtedAt, queuedAt, at time.Time
		switch sinceMode {
		case "tried":
			triedAt = since
			doubtedAt = now.Add(-30 * time.Second)
			queuedAt = now.Add(-20 * time.Second)
			at = now.Add(-10 * time.Second)
		case "doubted":
			doubtedAt = since
			queuedAt = now.Add(-20 * time.Second)
			at = now.Add(-10 * time.Second)
		case "queued":
			queuedAt = since
			at = now.Add(-10 * time.Second)
		case "at":
			at = since
		}
		if got := DeliveryQueuedSince(triedAt, doubtedAt, queuedAt, at); !got.Equal(since) {
			tb.Fatalf("%s DeliveryQueuedSince = %v, want %v", sinceMode, got, since)
		}
		switch sinceMode {
		case "tried":
			hits["look_since_tried"]++
		case "doubted":
			hits["look_since_doubted"]++
		case "queued":
			hits["look_since_queued"]++
		case "at":
			hits["look_since_at"]++
		}
		deliveryQueued := true
		lookAfter := now.Add(-time.Hour)
		gotLooks := looks
		gotWait, gotElapsed, gotReleased := AdvanceRelayLook(
			&deliveryQueued, &gotLooks, &lookAfter, triedAt, doubtedAt, queuedAt, at, now,
			lookGap, m.maxWait, lookLimit,
		)
		wantWait, wantElapsed, wantReleased, wantDQ, wantLooks, wantLookAfter := superviseOracleAdvanceLook(
			true, looks, now.Add(-time.Hour), triedAt, doubtedAt, queuedAt, at, now,
			lookGap, m.maxWait, lookLimit,
		)
		if gotWait != wantWait || gotElapsed != wantElapsed || gotReleased != wantReleased ||
			deliveryQueued != wantDQ || gotLooks != wantLooks || !lookAfter.Equal(wantLookAfter) {
			tb.Fatalf("%s/%s AdvanceRelayLook = (%v, %v, %v, dq=%v, looks=%d, after=%v), want (%v, %v, %v, dq=%v, looks=%d, after=%v)",
				m.name, sinceMode, gotWait, gotElapsed, gotReleased, deliveryQueued, gotLooks, lookAfter,
				wantWait, wantElapsed, wantReleased, wantDQ, wantLooks, wantLookAfter)
		}
		if gotReleased {
			hits["look_queued_expired"]++
			if !deliveryQueued {
				hits["look_released_clears"]++
			}
			if gotLooks == wantLooks && lookAfter.Equal(now.Add(lookGap)) {
				hits["look_released_updates_schedule"]++
			}
		} else {
			switch {
			case m.elapsed < time.Minute:
				hits["look_queued_under_minute"]++
			case m.elapsed < 5*time.Minute:
				hits["look_queued_floor_30s"]++
			default:
				hits["look_queued_floor_1m"]++
			}
			if gotWait != lookGap {
				hits["look_queued_clamped"]++
			}
		}
	}
	witnessHits := map[string]int{}
	for _, m := range modes {
		for _, sm := range sinceModes {
			check(t, witnessHits, m, sm, 30*time.Second, 0, 3)
		}
	}
	genHits := map[string]int{}
	rapid.Check(t, func(rt *rapid.T) {
		m := modes[rapid.IntRange(0, len(modes)-1).Draw(rt, "mode")]
		sm := sinceModes[rapid.IntRange(0, len(sinceModes)-1).Draw(rt, "sinceMode")]
		gap := lookGaps[rapid.IntRange(0, len(lookGaps)-1).Draw(rt, "lookGap")]
		looks := rapid.IntRange(0, 2).Draw(rt, "looks")
		lookLimit := rapid.IntRange(1, 3).Draw(rt, "lookLimit")
		check(rt, genHits, m, sm, gap, looks, lookLimit)
	})
	superviseRapidRequireBranchHits(t, witnessHits, genHits, required)
}

// ---------------------------------------------------------------------------
// WakePhase closed vocabulary
// ---------------------------------------------------------------------------

func TestRapidWakePhase(t *testing.T) {
	tokens := []string{"queued", "pending_confirmation", "delivered", "", "unknown", "QUEUED"}
	required := []string{
		"wake_decode_queued", "wake_decode_confirming",
		"wake_decode_delivered", "wake_decode_unknown_default",
	}
	check := func(tb superviseRapidTB, hits map[string]int, token string) {
		var phase WakePhase
		if err := phase.UnmarshalText([]byte(token)); err != nil {
			tb.Fatalf("UnmarshalText(%q) error: %v", token, err)
		}
		text, err := phase.MarshalText()
		if err != nil {
			tb.Fatalf("MarshalText error: %v", err)
		}
		wantCode := "pending_confirmation"
		if token == "queued" {
			wantCode = "queued"
		} else if token == "delivered" {
			wantCode = "delivered"
		}
		if string(text) != wantCode {
			tb.Fatalf("UnmarshalText(%q) marshaled to %q, want %q", token, text, wantCode)
		}
		var roundtrip WakePhase
		if err := roundtrip.UnmarshalText(text); err != nil {
			tb.Fatalf("roundtrip UnmarshalText error: %v", err)
		}
		roundtripText, err := roundtrip.MarshalText()
		if err != nil || string(roundtripText) != wantCode {
			tb.Fatalf("roundtrip MarshalText = %q, %v, want %q", roundtripText, err, wantCode)
		}
		constructors := []struct {
			phase WakePhase
			code  string
		}{
			{WakeQueued(), "queued"},
			{WakeConfirming(), "pending_confirmation"},
			{WakeDelivered(), "delivered"},
		}
		for _, c := range constructors {
			got, err := c.phase.MarshalText()
			if err != nil || string(got) != c.code {
				tb.Fatalf("constructor MarshalText = %q, %v, want %q", got, err, c.code)
			}
		}
		switch wantCode {
		case "queued":
			hits["wake_decode_queued"]++
		case "delivered":
			hits["wake_decode_delivered"]++
		default:
			if token == "pending_confirmation" {
				hits["wake_decode_confirming"]++
			} else {
				hits["wake_decode_unknown_default"]++
			}
		}
	}
	witnessHits := map[string]int{}
	for _, token := range tokens {
		check(t, witnessHits, token)
	}
	genHits := map[string]int{}
	rapid.Check(t, func(rt *rapid.T) {
		token := tokens[rapid.IntRange(0, len(tokens)-1).Draw(rt, "token")]
		check(rt, genHits, token)
	})
	superviseRapidRequireBranchHits(t, witnessHits, genHits, required)
}

// ---------------------------------------------------------------------------
// OfflineTracker backoff, rate-limited log and Clear
// ---------------------------------------------------------------------------

func superviseOracleSetupDelay(base, maxCap time.Duration, fails int) time.Duration {
	if base <= 0 {
		return 0
	}
	if maxCap < base {
		maxCap = base
	}
	if fails < 1 {
		fails = 1
	}
	d := base
	for n := 1; n < fails; n++ {
		if d >= maxCap/2 {
			return maxCap
		}
		d *= 2
	}
	if d > maxCap {
		return maxCap
	}
	return d
}

type superviseOracleOfflineEntry struct {
	fails      int
	until      time.Time
	lastLogged time.Time
	suppressed int
}

type superviseOracleOfflineTracker struct {
	entries map[string]*superviseOracleOfflineEntry
}

func (o *superviseOracleOfflineTracker) record(conv string, base, maxCap, logInterval time.Duration, now time.Time) (time.Duration, bool, int) {
	if o.entries == nil {
		o.entries = map[string]*superviseOracleOfflineEntry{}
	}
	e := o.entries[conv]
	if e == nil {
		e = &superviseOracleOfflineEntry{}
		o.entries[conv] = e
	}
	e.fails++
	delay := superviseOracleSetupDelay(base, maxCap, e.fails)
	e.until = now.Add(delay)
	if e.lastLogged.IsZero() || logInterval <= 0 || now.Sub(e.lastLogged) >= logInterval {
		suppressed := e.suppressed
		e.suppressed = 0
		e.lastLogged = now
		return delay, true, suppressed
	}
	e.suppressed++
	return delay, false, 0
}

func (o *superviseOracleOfflineTracker) remaining(conv string, now time.Time) time.Duration {
	e := o.entries[conv]
	if e == nil || e.until.IsZero() {
		return 0
	}
	if d := e.until.Sub(now); d > 0 {
		return d
	}
	return 0
}

func (o *superviseOracleOfflineTracker) fails(conv string) int {
	if e := o.entries[conv]; e != nil {
		return e.fails
	}
	return 0
}

func (o *superviseOracleOfflineTracker) clear(conv string) bool {
	if _, ok := o.entries[conv]; !ok {
		return false
	}
	delete(o.entries, conv)
	return true
}

func TestRapidOfflineTracker(t *testing.T) {
	now0 := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	required := []string{
		"offline_logged", "offline_suppressed", "offline_backoff_grows",
		"offline_backoff_capped", "offline_remaining_positive",
		"offline_remaining_zero", "offline_zero_base",
		"offline_clear_existing", "offline_clear_missing",
	}
	advancesPool := []time.Duration{0, 5 * time.Minute, 10 * time.Minute}
	check := func(tb superviseRapidTB, hits map[string]int, steps int, base, maxCap, logInterval time.Duration, advances []time.Duration) {
		now := now0
		var tracker OfflineTracker
		oracle := &superviseOracleOfflineTracker{}
		for i := 0; i < steps; i++ {
			now = now.Add(advances[i])
			gotDelay, gotLog, gotSup := tracker.Record("conv", base, maxCap, logInterval, now)
			wantDelay, wantLog, wantSup := oracle.record("conv", base, maxCap, logInterval, now)
			if gotDelay != wantDelay || gotLog != wantLog || gotSup != wantSup {
				tb.Fatalf("Record %d = (%v, %v, %d), want (%v, %v, %d)",
					i, gotDelay, gotLog, gotSup, wantDelay, wantLog, wantSup)
			}
			if tracker.Fails("conv") != oracle.fails("conv") {
				tb.Fatalf("Fails = %d, want %d", tracker.Fails("conv"), oracle.fails("conv"))
			}
			if tracker.Len() != len(oracle.entries) {
				tb.Fatalf("Len = %d, want %d", tracker.Len(), len(oracle.entries))
			}
			gotRem := tracker.Remaining("conv", now)
			if gotRem != oracle.remaining("conv", now) {
				tb.Fatalf("Remaining = %v, want %v", gotRem, oracle.remaining("conv", now))
			}
			if tracker.Remaining("conv", now.Add(gotDelay)) != 0 {
				tb.Fatalf("Remaining at deadline = %v, want 0", tracker.Remaining("conv", now.Add(gotDelay)))
			}
			if gotLog {
				hits["offline_logged"]++
			} else {
				hits["offline_suppressed"]++
			}
			if base == 0 && gotDelay == 0 {
				hits["offline_zero_base"]++
			}
			fails := oracle.fails("conv")
			if base > 0 && fails >= 2 && gotDelay > base {
				hits["offline_backoff_grows"]++
			}
			if base > 0 {
				raw := base
				for n := 1; n < fails; n++ {
					if raw > maxCap {
						break
					}
					raw *= 2
				}
				if raw > maxCap && gotDelay == maxCap {
					hits["offline_backoff_capped"]++
				}
			}
			if gotRem > 0 {
				hits["offline_remaining_positive"]++
			} else {
				hits["offline_remaining_zero"]++
			}
		}
		existed := tracker.Clear("conv")
		wantExisted := oracle.clear("conv")
		if existed != wantExisted {
			tb.Fatalf("Clear = %v, want %v", existed, wantExisted)
		}
		if existed {
			hits["offline_clear_existing"]++
		} else {
			hits["offline_clear_missing"]++
		}
		if tracker.Fails("conv") != 0 || tracker.Len() != 0 || tracker.Remaining("conv", now) != 0 {
			tb.Fatalf("cleared tracker fails=%d len=%d remaining=%v",
				tracker.Fails("conv"), tracker.Len(), tracker.Remaining("conv", now))
		}
	}
	witnessHits := map[string]int{}
	check(t, witnessHits, 4, 30*time.Second, 90*time.Second, 10*time.Minute,
		[]time.Duration{0, 0, 10 * time.Minute, 10 * time.Minute})
	check(t, witnessHits, 1, 0, 90*time.Second, 10*time.Minute,
		[]time.Duration{0})
	check(t, witnessHits, 0, 30*time.Second, 90*time.Second, 10*time.Minute, nil)
	check(t, witnessHits, 2, 30*time.Second, 5*time.Minute, 0,
		[]time.Duration{0, 0})
	genHits := map[string]int{}
	rapid.Check(t, func(rt *rapid.T) {
		steps := rapid.IntRange(0, 5).Draw(rt, "steps")
		base := rapid.SampledFrom([]time.Duration{0, 30 * time.Second}).Draw(rt, "base")
		maxCap := rapid.SampledFrom([]time.Duration{90 * time.Second, 90 * time.Second, 5 * time.Minute}).Draw(rt, "maxCap")
		logInterval := rapid.SampledFrom([]time.Duration{0, 10 * time.Minute}).Draw(rt, "logInterval")
		advances := make([]time.Duration, steps)
		for i := 0; i < steps; i++ {
			advances[i] = advancesPool[rapid.IntRange(0, len(advancesPool)-1).Draw(rt, fmt.Sprintf("advance%d", i))]
		}
		check(rt, genHits, steps, base, maxCap, logInterval, advances)
	})
	superviseRapidRequireBranchHits(t, witnessHits, genHits, required)
}

func TestRapidOfflineErrorClassification(t *testing.T) {
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	type mode struct {
		name               string
		branch             string
		err                error
		code               string
		machineOfflineCode string
	}
	modes := []mode{
		{"nil_error", "offline_err_nil", nil, "", ""},
		{"sentinel", "offline_err_sentinel", fmt.Errorf("wrapped: %w", apierr.ErrOffline), "", ""},
		{"code_match", "offline_err_code_match", errors.New("boom"), "machine_offline", "machine_offline"},
		{"other_error", "offline_err_other", errors.New("boom"), "other", "machine_offline"},
		{"code_empty", "offline_err_code_empty", errors.New("boom"), "", ""},
	}
	required := []string{
		"offline_err_nil", "offline_err_sentinel", "offline_err_code_match",
		"offline_err_other", "offline_err_code_empty",
	}
	check := func(tb superviseRapidTB, hits map[string]int, m mode) {
		want := m.err != nil && (errors.Is(m.err, apierr.ErrOffline) ||
			(m.machineOfflineCode != "" && m.code == m.machineOfflineCode))
		if got := IsOfflineRelayError(m.err, m.code, m.machineOfflineCode); got != want {
			tb.Fatalf("%s IsOfflineRelayError = %v, want %v", m.name, got, want)
		}
		var tracker OfflineTracker
		delay, line, handled := tracker.RecordIfOffline("conv", "conv", m.err, m.code, m.machineOfflineCode, 30*time.Second, now)
		if handled != want {
			tb.Fatalf("%s RecordIfOffline handled = %v, want %v", m.name, handled, want)
		}
		if want {
			if delay != 30*time.Second || line == "" || tracker.Fails("conv") != 1 {
				tb.Fatalf("%s RecordIfOffline = (%v, %q, fails=%d)", m.name, delay, line, tracker.Fails("conv"))
			}
		} else if delay != 0 || line != "" || tracker.Fails("conv") != 0 {
			tb.Fatalf("%s non-offline RecordIfOffline = (%v, %q, fails=%d)", m.name, delay, line, tracker.Fails("conv"))
		}
		hits[m.branch]++
	}
	witnessHits := map[string]int{}
	for _, m := range modes {
		check(t, witnessHits, m)
	}
	genHits := map[string]int{}
	rapid.Check(t, func(rt *rapid.T) {
		m := modes[rapid.IntRange(0, len(modes)-1).Draw(rt, "mode")]
		check(rt, genHits, m)
	})
	superviseRapidRequireBranchHits(t, witnessHits, genHits, required)
}
