package supervisequeue

// Formal trace refinement tests for the bounded SuperviseHoldU1 TLA+ model
// (spec/formal/supervisequeue/SuperviseHoldU1.tla). Every scenario drives the
// real production functions of this package (Hold, HoldForSessionAt,
// HoldCallbacks, InsertQueued, OrderQueued, DrainTurns, HeldBack,
// IdleParkedRuntimeQueue, SelectForParkedRuntimeQueue,
// ParkedDeliveryQueuedRecheckWait, PickRelayIndex, DeliveredTracker,
// AdvanceRelayLook, UnconfirmedRestDue, WakePhase and OfflineTracker) and
// records the resulting bounded model state. No shadow implementation
// synthesizes production state.
//
// When PERSONA_SUPERVISEQUEUE_TRACE_DIR is set, each scenario writes one
// <scenario>.jsonl file. When the variable is unset nothing is written and the
// same assertions run in memory, so ordinary go test stays clean.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

const superviseTraceEnv = "PERSONA_SUPERVISEQUEUE_TRACE_DIR"

type superviseTraceRow struct {
	Scenario string         `json:"scenario"`
	Seq      int            `json:"seq"`
	Actions  []string       `json:"actions"`
	State    map[string]any `json:"state"`
}

type superviseTraceRecorder struct {
	scenario  string
	component string
	state     map[string]any
	rows      []superviseTraceRow
}

// baseTraceState returns the neutral state of every TLA component with the
// named component selected. It mirrors the neutral conjunctions in
// SuperviseHoldU1.tla.
func baseTraceState(component string) map[string]any {
	return map[string]any{
		"component": component,
		// hold
		"clock": 0, "holdPhase": "none", "holdCount": 0, "holdUntil": 0,
		"holdTo": "none", "recipient": "idle", "listed": false,
		"releaseRecipientFree": false, "expiredWhenDue": false,
		// gate
		"stalled": false, "usageHold": false, "blocked": false,
		"supervision": false, "continuation": false, "gated": false,
		"evaluated": false, "dispatched": false, "dispatchedWhileGated": false,
		// timer
		"timerPhase": "idle", "timerReplaced": false, "timerStaleFired": false,
		"timerDrains": 0, "drainInFlight": false, "everClosed": false,
		"staleDrained": false,
		// queue
		"queueSeq": []int{}, "pinHead": false, "pinnedHeadId": 0,
		"queueReorders": 0,
		// drain
		"drainPhase": "idle", "drainRetry": "none", "settling": false,
		"drainStarted": false, "drainWaitSettled": false,
		"drainRegressed": false, "drainSettlingExpired": false,
		"heldBackState": "empty", "heldBackIssued": 0, "heldBackReturned": 0,
		// parked
		"parkedMode": "none", "parkedPickKind": "none", "parkedIndex": -1,
		"parkedWaitStep": 0, "parkedDone": false, "sessionStatus": "working",
		"starting": false, "queueSendNow": false, "waitingQueued": false,
		"parkedSession": false, "lookGap": 0, "maxWait": 0, "recheckWait": 0,
		// select
		"selectMode": "answer_over_report", "selectDone": false,
		"selectIdx": -1, "selectWait": 0,
		// delivered
		"deliveredState": "none", "deliveredAged": false,
		"deliveredPruned": false, "deliveredLiveK1": false,
		"deliveredLiveK2": false, "deliveredFresh": false,
		// timeout
		"lookPhase": "none", "lookElapsed": 0, "restState": "none",
		"restTicks": 0, "restEverTold": false, "restDueWhenReady": false,
		"wakePhase": "none", "wakeEverDelivered": false,
		// offline
		"offlineFails": 0, "offlineBackoffStep": 0, "offlineRemaining": 0,
		"offlineLogState": "never", "offlineLogCount": 0,
		"offlineSuppressed": 0, "offlineClock": 0, "offlineCleared": false,
	}
}

func newSuperviseTraceRecorder(scenario, component string, init map[string]any) *superviseTraceRecorder {
	state := baseTraceState(component)
	for key, value := range init {
		state[key] = value
	}
	r := &superviseTraceRecorder{
		scenario:  scenario,
		component: component,
		state:     state,
	}
	r.emit(nil)
	return r
}

func (r *superviseTraceRecorder) emit(actions []string) {
	if actions == nil {
		actions = []string{}
	}
	state := make(map[string]any, len(r.state))
	for key, value := range r.state {
		state[key] = value
	}
	r.rows = append(r.rows, superviseTraceRow{
		Scenario: r.scenario,
		Seq:      len(r.rows),
		Actions:  actions,
		State:    state,
	})
}

func (r *superviseTraceRecorder) step(actions []string, updates map[string]any) {
	for key, value := range updates {
		r.state[key] = value
	}
	r.emit(actions)
}

// superviseTraceScenarios runs every scenario in order. Each scenario returns
// the recorded real-code trace after asserting the production outcome it
// exercises.
func superviseTraceScenarios(t *testing.T) []*superviseTraceRecorder {
	t.Helper()
	recorders := make([]*superviseTraceRecorder, 0, 39)
	add := func(r *superviseTraceRecorder) {
		recorders = append(recorders, r)
	}

	add(superviseTraceHoldDeferRelease(t))
	add(superviseTraceHoldExpire(t))
	add(superviseTraceHoldSoonerRetry(t))
	add(superviseTraceHoldExpireRedefer(t))

	add(superviseTraceGateStalledContext(t))
	add(superviseTraceGateUsageLimit(t))
	add(superviseTraceGateBlockedContinuation(t))
	add(superviseTraceGateUngatedDispatch(t))

	add(superviseTraceTimerDrain(t))
	add(superviseTraceTimerRescheduleStale(t))
	add(superviseTraceTimerStopLocked(t))
	add(superviseTraceTimerClose(t))

	add(superviseTraceQueueTierOrder(t))
	add(superviseTraceQueuePinnedHead(t))
	add(superviseTraceQueueReorder(t))
	add(superviseTraceQueueFifoTie(t))

	add(superviseTraceDrainFinish(t))
	add(superviseTraceDrainWaitExpired(t))
	add(superviseTraceDrainWaitWorkingRegressed(t))
	add(superviseTraceDrainSettlingExpired(t))
	add(superviseTraceHeldBackTake(t))

	add(superviseTraceParkedClassified(t))
	add(superviseTraceParkedWorkingNotClassified(t))
	add(superviseTraceParkedHeldWait(t))
	add(superviseTraceParkedAltWithdrawn(t))
	add(superviseTraceParkedRecheckCap(t))

	add(superviseTraceSelectAnswerOverReport(t))
	add(superviseTraceSelectHeldWait(t))
	add(superviseTraceSelectAgedOldest(t))
	add(superviseTraceSelectOwnerOverAnswer(t))
	add(superviseTraceSelectStuckAfterHeld(t))

	add(superviseTraceDeliveredBoth(t))
	add(superviseTraceDeliveredPruned(t))
	add(superviseTraceDeliveredPostPruneSecondKey(t))

	add(superviseTraceTimeoutLookReleased(t))
	add(superviseTraceTimeoutRestTold(t))
	add(superviseTraceTimeoutRestResetTold(t))
	add(superviseTraceTimeoutWakeDelivered(t))
	add(superviseTraceTimeoutWakeUnknown(t))

	add(superviseTraceOfflineBackoffCapped(t))
	add(superviseTraceOfflineSuppressed(t))
	add(superviseTraceOfflineCleared(t))

	return recorders
}

// ---------------------------------------------------------------------------
// Hold scenarios (hold.go)
// ---------------------------------------------------------------------------

func superviseTraceHoldDeferRelease(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	busy := proto.Session{SessionID: "conv1", Status: proto.StatusWorking}
	to := InTurn(busy, true, "conv1")
	if to != "conv1" {
		t.Fatalf("InTurn = %q, want conv1", to)
	}
	r := newSuperviseTraceRecorder("hold_defer_release", "hold", map[string]any{
		"recipient": "working", "listed": true,
	})
	h := (Hold{}).Defer(now, time.Time{}, to)
	if !h.Pending(now) {
		t.Fatal("deferred hold is not pending")
	}
	r.step([]string{"HoldDefer"}, map[string]any{
		"holdPhase": "active", "holdCount": 1, "holdUntil": 1, "holdTo": "conv",
		"recipient": "working", "listed": true,
	})
	r.step([]string{"RecipientFree"}, map[string]any{"recipient": "idle"})
	idle := proto.Session{SessionID: "conv1", Status: proto.StatusIdle}
	released, ok := h.Release([]proto.Session{idle})
	if !ok || released.Pending(now) {
		t.Fatalf("Release = (_, %v), pending=%v; want released", ok, released.Pending(now))
	}
	r.step([]string{"HoldRelease"}, map[string]any{
		"holdPhase": "released", "holdCount": 1, "holdUntil": 0,
		"holdTo": "none", "releaseRecipientFree": true,
	})
	return r
}

func superviseTraceHoldExpire(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	r := newSuperviseTraceRecorder("hold_expire", "hold", map[string]any{
		"recipient": "idle", "listed": false,
	})
	h := (Hold{}).Defer(now, time.Time{}, "")
	r.step([]string{"HoldDefer"}, map[string]any{
		"holdPhase": "active", "holdCount": 1, "holdUntil": 1, "holdTo": "none",
	})
	later := now.Add(HoldMin)
	if h.Pending(later) || !h.Due(time.Time{}).Equal(later) {
		t.Fatalf("hold pending=%v due=%v at %v", h.Pending(later), h.Due(time.Time{}), later)
	}
	r.step([]string{"HoldTick"}, map[string]any{"clock": 1})
	r.step([]string{"HoldExpire"}, map[string]any{
		"holdPhase": "expired", "holdUntil": 0, "holdTo": "none",
		"expiredWhenDue": true,
	})
	return r
}

func superviseTraceHoldSoonerRetry(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	busy := proto.Session{SessionID: "conv1", Status: proto.StatusWorking}
	r := newSuperviseTraceRecorder("hold_sooner_retry", "hold", map[string]any{
		"recipient": "working", "listed": true,
	})
	h := (Hold{}).Defer(now, time.Time{}, InTurn(busy, true, "conv1"))
	r.step([]string{"HoldDefer"}, map[string]any{
		"holdPhase": "active", "holdCount": 1, "holdUntil": 1, "holdTo": "conv",
	})
	r.step([]string{"RecipientFree"}, map[string]any{"recipient": "idle"})
	idle := proto.Session{SessionID: "conv1", Status: proto.StatusIdle}
	released, ok := h.Release([]proto.Session{idle})
	if !ok {
		t.Fatal("Release did not release the free recipient")
	}
	r.step([]string{"HoldRelease"}, map[string]any{
		"holdPhase": "released", "holdUntil": 0, "holdTo": "none",
		"releaseRecipientFree": true,
	})
	wake := now.Add(5 * time.Second)
	sooner := released.Defer(now, wake, "")
	if got := sooner.Due(time.Time{}); !got.Equal(wake) {
		t.Fatalf("sooner retry due = %v, want %v", got, wake)
	}
	r.step([]string{"HoldDeferSooner"}, map[string]any{
		"holdPhase": "active", "holdCount": 2, "holdUntil": 1, "holdTo": "none",
	})
	return r
}

func superviseTraceHoldExpireRedefer(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	r := newSuperviseTraceRecorder("hold_expire_redefer", "hold", map[string]any{
		"recipient": "idle", "listed": false,
	})
	h := (Hold{}).Defer(now, time.Time{}, "")
	r.step([]string{"HoldDefer"}, map[string]any{
		"holdPhase": "active", "holdCount": 1, "holdUntil": 1, "holdTo": "none",
	})
	later := now.Add(HoldMin)
	if h.Pending(later) {
		t.Fatal("hold still pending after HoldMin")
	}
	r.step([]string{"HoldTick"}, map[string]any{"clock": 1})
	r.step([]string{"HoldExpire"}, map[string]any{
		"holdPhase": "expired", "holdUntil": 0, "holdTo": "none",
		"expiredWhenDue": true,
	})
	again := h.Defer(later, time.Time{}, "")
	if got := again.Due(time.Time{}).Sub(later); got != 2*HoldMin {
		t.Fatalf("re-defer backoff = %v, want %v", got, 2*HoldMin)
	}
	r.step([]string{"HoldDefer"}, map[string]any{
		"holdPhase": "active", "holdCount": 2, "holdUntil": 3, "holdTo": "none",
	})
	return r
}

// ---------------------------------------------------------------------------
// Gate scenarios (HoldForSessionAt in relay_policy.go)
// ---------------------------------------------------------------------------

func superviseTraceGateStalledContext(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	r := newSuperviseTraceRecorder("gate_stalled_context", "gate", nil)
	row := proto.Session{
		SessionID:     "conv",
		Status:        proto.StatusWorking,
		TurnErrorCode: proto.TurnErrorContextStalled,
	}
	if !HoldForSessionAt(&row, true, false, now) {
		t.Fatal("stalled context did not gate supervision")
	}
	r.step([]string{"EvaluateHoldGate"}, map[string]any{
		"stalled": true, "supervision": true, "gated": true, "evaluated": true,
	})
	return r
}

func superviseTraceGateUsageLimit(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	r := newSuperviseTraceRecorder("gate_usage_limit", "gate", nil)
	row := proto.Session{
		SessionID:     "conv",
		Status:        proto.StatusIdle,
		TurnErrorKind: proto.TurnErrorUsageLimit,
		TurnError:     "usage limit reached",
	}
	if !HoldForSessionAt(&row, true, false, now) {
		t.Fatal("active usage limit did not gate supervision")
	}
	r.step([]string{"EvaluateHoldGate"}, map[string]any{
		"usageHold": true, "supervision": true, "gated": true, "evaluated": true,
	})
	return r
}

func superviseTraceGateBlockedContinuation(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	r := newSuperviseTraceRecorder("gate_blocked_continuation", "gate", nil)
	row := proto.Session{SessionID: "conv", Status: proto.StatusBlocked}
	if !HoldForSessionAt(&row, false, true, now) {
		t.Fatal("blocked continuation was not gated")
	}
	r.step([]string{"EvaluateHoldGate"}, map[string]any{
		"blocked": true, "continuation": true, "gated": true, "evaluated": true,
	})
	return r
}

func superviseTraceGateUngatedDispatch(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	r := newSuperviseTraceRecorder("gate_ungated_dispatch", "gate", nil)
	row := proto.Session{SessionID: "conv", Status: proto.StatusIdle}
	if HoldForSessionAt(&row, true, false, now) {
		t.Fatal("idle session was gated")
	}
	r.step([]string{"EvaluateHoldGate"}, map[string]any{
		"supervision": true, "evaluated": true,
	})
	if !QueuedReceiptCompletesSupervision(true, true, true, false) {
		t.Fatal("ungated dispatch did not complete supervision receipt")
	}
	r.step([]string{"AttemptDispatch"}, map[string]any{
		"dispatched": true, "dispatchedWhileGated": false,
	})
	return r
}

// ---------------------------------------------------------------------------
// Timer scenarios (hold_timer.go)
// ---------------------------------------------------------------------------

func superviseTraceTimerDrain(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	var rec *superviseTraceRecorder
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		var callbacks HoldCallbacks
		timers := HoldTimers{}
		rec = newSuperviseTraceRecorder("timer_drain", "timer", nil)
		ran := false
		mu.Lock()
		callbacks.ScheduleLocked(&mu, timers, "conv", 0, func() {
			mu.Lock()
			ran = true
			mu.Unlock()
		})
		if timers["conv"] == nil {
			mu.Unlock()
			t.Fatal("ScheduleLocked did not index the pending timer")
		}
		rec.step([]string{"TimerSchedule"}, map[string]any{"timerPhase": "scheduled"})
		mu.Unlock()
		synctest.Wait()
		if !ran || len(timers) != 0 {
			t.Fatalf("ran=%v timers=%d; want fired drain and empty index", ran, len(timers))
		}
		rec.step([]string{"TimerFire", "TimerDrain"}, map[string]any{
			"timerPhase": "done", "timerDrains": 1, "drainInFlight": false,
		})
		callbacks.Close(&mu, &timers)
	})
	return rec
}

func superviseTraceTimerRescheduleStale(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	var mu sync.Mutex
	var callbacks HoldCallbacks
	timers := HoldTimers{}
	fired := make(chan string, 2)
	rec := newSuperviseTraceRecorder("timer_reschedule_stale", "timer", nil)
	mu.Lock()
	callbacks.ScheduleLocked(&mu, timers, "conv", 15*time.Millisecond, func() { fired <- "stale" })
	rec.step([]string{"TimerSchedule"}, map[string]any{"timerPhase": "scheduled"})
	<-time.After(35 * time.Millisecond)
	callbacks.ScheduleLocked(&mu, timers, "conv", time.Hour, func() { fired <- "fresh" })
	rec.step([]string{"TimerReschedule"}, map[string]any{
		"timerPhase": "scheduled", "timerReplaced": true,
	})
	mu.Unlock()
	select {
	case got := <-fired:
		t.Fatalf("cancelled callback fired after reschedule: %s", got)
	case <-time.After(40 * time.Millisecond):
	}
	rec.step([]string{"TimerStaleCallback"}, map[string]any{
		"timerStaleFired": true, "timerDrains": 0, "staleDrained": false,
	})
	callbacks.Close(&mu, &timers)
	return rec
}

func superviseTraceTimerStopLocked(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	var rec *superviseTraceRecorder
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		var callbacks HoldCallbacks
		timers := HoldTimers{}
		ran := false
		rec = newSuperviseTraceRecorder("timer_stop_locked", "timer", nil)
		mu.Lock()
		callbacks.ScheduleLocked(&mu, timers, "conv", time.Hour, func() { ran = true })
		rec.step([]string{"TimerSchedule"}, map[string]any{"timerPhase": "scheduled"})
		timers.StopLocked("conv")
		if len(timers) != 0 {
			mu.Unlock()
			t.Fatal("StopLocked left the timer indexed")
		}
		rec.step([]string{"TimerStopLocked"}, map[string]any{"timerPhase": "idle"})
		mu.Unlock()
		synctest.Wait()
		if ran {
			t.Fatal("stopped timer callback ran")
		}
		callbacks.Close(&mu, &timers)
	})
	return rec
}

func superviseTraceTimerClose(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	var rec *superviseTraceRecorder
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		var callbacks HoldCallbacks
		timers := HoldTimers{}
		ran := false
		rec = newSuperviseTraceRecorder("timer_close", "timer", nil)
		mu.Lock()
		callbacks.ScheduleLocked(&mu, timers, "conv", time.Hour, func() { ran = true })
		rec.step([]string{"TimerSchedule"}, map[string]any{"timerPhase": "scheduled"})
		mu.Unlock()
		callbacks.Close(&mu, &timers)
		rec.step([]string{"TimerClose"}, map[string]any{
			"timerPhase": "closed", "everClosed": true,
		})
		mu.Lock()
		callbacks.ScheduleLocked(&mu, timers, "conv", 0, func() { ran = true })
		rearmed := len(timers) != 0
		mu.Unlock()
		synctest.Wait()
		if rearmed || ran {
			t.Fatalf("closed callbacks rearmed=%v ran=%v", rearmed, ran)
		}
	})
	return rec
}

// ---------------------------------------------------------------------------
// Queue scenarios (queue_order.go)
// ---------------------------------------------------------------------------

func superviseTraceQueueTierOrder(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	tierOf := func(v int) int { return v % 10 }
	r := newSuperviseTraceRecorder("queue_tier_order", "queue", map[string]any{
		"pinHead": false,
	})
	q := InsertQueued([]int(nil), 11, false, tierOf)
	r.step([]string{"QueueInsert"}, map[string]any{"queueSeq": q})
	q = InsertQueued(q, 20, false, tierOf)
	r.step([]string{"QueueInsert"}, map[string]any{"queueSeq": q})
	if len(q) != 2 || q[0] != 20 || q[1] != 11 {
		t.Fatalf("InsertQueued = %v, want [20 11]", q)
	}
	return r
}

func superviseTraceQueuePinnedHead(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	tierOf := func(v int) int { return v % 10 }
	r := newSuperviseTraceRecorder("queue_pinned_head", "queue", map[string]any{
		"pinHead": true,
	})
	q := InsertQueued([]int(nil), 11, true, tierOf)
	r.step([]string{"QueueInsert"}, map[string]any{
		"queueSeq": q, "pinnedHeadId": 1,
	})
	q = InsertQueued(q, 20, true, tierOf)
	r.step([]string{"QueueInsert"}, map[string]any{"queueSeq": q})
	if len(q) != 2 || q[0] != 11 || q[1] != 20 {
		t.Fatalf("InsertQueued with pinned head = %v, want [11 20]", q)
	}
	return r
}

func superviseTraceQueueReorder(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	tierOf := func(v int) int { return v % 10 }
	r := newSuperviseTraceRecorder("queue_reorder", "queue", map[string]any{
		"pinHead": false,
	})
	q := InsertQueued([]int(nil), 10, false, tierOf)
	r.step([]string{"QueueInsert"}, map[string]any{"queueSeq": q})
	q = InsertQueued(q, 22, false, tierOf)
	r.step([]string{"QueueInsert"}, map[string]any{"queueSeq": q})
	coalesced := []int{12, 22}
	ordered := OrderQueued(coalesced, false, tierOf)
	r.step([]string{"QueueReorder"}, map[string]any{
		"queueSeq": ordered, "queueReorders": 1,
	})
	if len(ordered) != 2 || ordered[0] != 12 || ordered[1] != 22 {
		t.Fatalf("OrderQueued = %v, want [12 22]", ordered)
	}
	return r
}

func superviseTraceQueueFifoTie(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	tierOf := func(v int) int { return v % 10 }
	r := newSuperviseTraceRecorder("queue_fifo_tie", "queue", map[string]any{
		"pinHead": false,
	})
	q := InsertQueued([]int(nil), 10, false, tierOf)
	r.step([]string{"QueueInsert"}, map[string]any{"queueSeq": q})
	q = InsertQueued(q, 20, false, tierOf)
	r.step([]string{"QueueInsert"}, map[string]any{"queueSeq": q})
	if len(q) != 2 || q[0] != 10 || q[1] != 20 {
		t.Fatalf("FIFO within equal tier = %v, want [10 20]", q)
	}
	return r
}

// ---------------------------------------------------------------------------
// Drain and held-back scenarios (drain_turns.go, held_back.go)
// ---------------------------------------------------------------------------

func superviseTraceDrainFinish(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	limit := time.Minute
	r := newSuperviseTraceRecorder("drain_finish", "drain", nil)
	var d DrainTurns
	d.Begin("conv")
	r.step([]string{"DrainBegin"}, map[string]any{"drainPhase": "accepted"})
	d.Observe([]proto.Session{{SessionID: "conv", Status: proto.StatusWorking}}, now)
	r.step([]string{"DrainObserveWorking"}, map[string]any{
		"drainPhase": "working", "drainStarted": true,
	})
	d.Observe([]proto.Session{{SessionID: "conv", Status: proto.StatusIdle}}, now)
	r.step([]string{"DrainObserveFinished"}, map[string]any{"drainPhase": "finished"})
	finished := d.End("conv", false, now, limit)
	r.step([]string{"DrainEnd"}, map[string]any{
		"drainPhase": "idle", "drainRetry": "none", "drainStarted": false,
	})
	if !finished {
		t.Fatal("End did not report the finished turn")
	}
	return r
}

func superviseTraceDrainWaitExpired(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	limit := 10 * time.Second
	r := newSuperviseTraceRecorder("drain_wait_expired", "drain", nil)
	var d DrainTurns
	d.Begin("conv")
	r.step([]string{"DrainBegin"}, map[string]any{"drainPhase": "accepted"})
	d.Settling("conv", now, limit)
	r.step([]string{"DrainSettling"}, map[string]any{"settling": true})
	if finished := d.End("conv", true, now, limit); finished {
		t.Fatal("End reported a finished turn before it started")
	}
	r.step([]string{"DrainEndWaiting"}, map[string]any{
		"drainPhase": "accepted", "drainRetry": "waiting",
		"drainWaitSettled": true, "settling": false,
	})
	later := now.Add(limit)
	if remaining := d.Remaining("conv", later); remaining != 0 {
		t.Fatalf("Remaining at deadline = %v, want 0", remaining)
	}
	d.Observe(nil, later)
	r.step([]string{"DrainWaitExpired"}, map[string]any{
		"drainPhase": "idle", "drainRetry": "expired",
		"drainWaitSettled": false, "drainStarted": false,
	})
	return r
}

func superviseTraceDrainWaitWorkingRegressed(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	limit := 10 * time.Second
	r := newSuperviseTraceRecorder("drain_wait_working_regressed", "drain", nil)
	var d DrainTurns
	d.Begin("conv")
	r.step([]string{"DrainBegin"}, map[string]any{"drainPhase": "accepted"})
	d.Settling("conv", now, limit)
	r.step([]string{"DrainSettling"}, map[string]any{"settling": true})
	if finished := d.End("conv", true, now, limit); finished {
		t.Fatal("End reported a finished turn before it started")
	}
	r.step([]string{"DrainEndWaiting"}, map[string]any{
		"drainPhase": "accepted", "drainRetry": "waiting",
		"drainWaitSettled": true, "settling": false,
	})
	at := now.Add(limit / 2)
	d.Observe([]proto.Session{{SessionID: "conv", Status: proto.StatusWorking}}, at)
	if remaining := d.Remaining("conv", at); remaining != 0 {
		t.Fatalf("Remaining after waiting working observation = %v, want 0", remaining)
	}
	if finished := d.End("conv", false, at, limit); finished {
		t.Fatal("End after waiting working observation reported finished")
	}
	r.step([]string{"DrainObserveWaitingWorking"}, map[string]any{
		"drainPhase": "idle", "drainRetry": "none",
		"drainWaitSettled": false, "drainStarted": false,
		"drainRegressed": true,
	})
	return r
}

func superviseTraceDrainSettlingExpired(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	limit := 10 * time.Second
	r := newSuperviseTraceRecorder("drain_settling_expired", "drain", nil)
	var d DrainTurns
	d.Begin("conv")
	r.step([]string{"DrainBegin"}, map[string]any{"drainPhase": "accepted"})
	d.Settling("conv", now, limit)
	r.step([]string{"DrainSettling"}, map[string]any{"settling": true})
	later := now.Add(limit)
	d.Observe([]proto.Session{{SessionID: "conv", Status: proto.StatusIdle}}, later)
	r.step([]string{"DrainSettlingExpire"}, map[string]any{
		"settling": false, "drainSettlingExpired": true,
	})
	if finished := d.End("conv", false, later, limit); finished {
		t.Fatal("End after expired settling reported finished")
	}
	r.step([]string{"DrainEndWithoutWait"}, map[string]any{
		"drainPhase": "idle", "drainRetry": "none",
	})
	return r
}

func superviseTraceHeldBackTake(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	r := newSuperviseTraceRecorder("heldback_take", "drain", nil)
	var h HeldBack
	h.Add("todo-1")
	r.step([]string{"HeldBackAdd"}, map[string]any{
		"heldBackState": "staged", "heldBackIssued": 1, "heldBackReturned": 0,
	})
	taken := h.Take()
	r.step([]string{"HeldBackTake"}, map[string]any{
		"heldBackState": "empty", "heldBackIssued": 1, "heldBackReturned": 1,
	})
	if len(taken) != 1 || !taken["todo-1"] {
		t.Fatalf("Take = %v, want todo-1", taken)
	}
	if empty := h.Take(); len(empty) != 0 {
		t.Fatalf("second Take = %v, want empty", empty)
	}
	return r
}

// ---------------------------------------------------------------------------
// Parked scenarios (parked_queue.go)
// ---------------------------------------------------------------------------

func superviseTraceParkedClassified(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	yes := true
	sess := proto.Session{
		Status:       proto.StatusIdle,
		Queued:       []string{"owner msg"},
		Capabilities: &proto.SessionCapabilities{QueueSendNow: &yes},
	}
	if !IdleParkedRuntimeQueue(sess) {
		t.Fatal("idle session with queued non-relayed input was not parked")
	}
	r := newSuperviseTraceRecorder("parked_classified", "parked", map[string]any{
		"parkedMode": "classify", "sessionStatus": "idle", "queueSendNow": true,
		"waitingQueued": true,
	})
	r.step([]string{"ClassifyParkedSession"}, map[string]any{
		"parkedSession": true, "parkedDone": true,
	})
	return r
}

func superviseTraceParkedWorkingNotClassified(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	yes := true
	sess := proto.Session{
		Status:       proto.StatusWorking,
		Queued:       []string{"owner msg"},
		Capabilities: &proto.SessionCapabilities{QueueSendNow: &yes},
	}
	if IdleParkedRuntimeQueue(sess) {
		t.Fatal("working session was classified as idle parked")
	}
	r := newSuperviseTraceRecorder("parked_working_not_classified", "parked", map[string]any{
		"parkedMode": "classify", "sessionStatus": "working", "queueSendNow": true,
		"waitingQueued": true,
	})
	r.step([]string{"ClassifyParkedSession"}, map[string]any{
		"parkedSession": false, "parkedDone": true,
	})
	return r
}

type superviseParkedRow struct {
	withdrawn, queued bool
	lookAfter         time.Time
}

func superviseTraceParkedHeldWait(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	rows := []superviseParkedRow{
		{},
		{queued: true, lookAfter: now.Add(30 * time.Second)},
	}
	get := func(i int) (bool, bool, time.Time) {
		return rows[i].withdrawn, rows[i].queued, rows[i].lookAfter
	}
	idx, wait := SelectForParkedRuntimeQueue(len(rows), 0, now, get)
	if idx != -1 || wait != 30*time.Second {
		t.Fatalf("SelectForParkedRuntimeQueue = (%d, %v), want (-1, 30s)", idx, wait)
	}
	r := newSuperviseTraceRecorder("parked_held_wait", "parked", map[string]any{
		"parkedMode": "select", "parkedPickKind": "held_wait",
	})
	r.step([]string{"SelectParkedIndex"}, map[string]any{
		"parkedIndex": -1, "parkedWaitStep": 1, "parkedDone": true,
	})
	return r
}

func superviseTraceParkedAltWithdrawn(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	rows := []superviseParkedRow{
		{},
		{withdrawn: true},
	}
	get := func(i int) (bool, bool, time.Time) {
		return rows[i].withdrawn, rows[i].queued, rows[i].lookAfter
	}
	idx, wait := SelectForParkedRuntimeQueue(len(rows), 0, now, get)
	if idx != 1 || wait != 0 {
		t.Fatalf("SelectForParkedRuntimeQueue = (%d, %v), want (1, 0)", idx, wait)
	}
	r := newSuperviseTraceRecorder("parked_alt_withdrawn", "parked", map[string]any{
		"parkedMode": "select", "parkedPickKind": "alt_withdrawn",
	})
	r.step([]string{"SelectParkedIndex"}, map[string]any{
		"parkedIndex": 1, "parkedWaitStep": 0, "parkedDone": true,
	})
	return r
}

func superviseTraceParkedRecheckCap(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	wait := ParkedDeliveryQueuedRecheckWait(30*time.Second, 30*time.Second)
	if wait != 30*time.Second {
		t.Fatalf("ParkedDeliveryQueuedRecheckWait = %v, want 30s", wait)
	}
	r := newSuperviseTraceRecorder("parked_recheck_cap", "parked", map[string]any{
		"parkedMode": "recheck", "lookGap": 1, "maxWait": 1,
	})
	r.step([]string{"ComputeRecheckWait"}, map[string]any{
		"recheckWait": 1, "parkedDone": true,
	})
	return r
}

// ---------------------------------------------------------------------------
// Select scenarios (PickRelayIndex in relay_policy.go)
// ---------------------------------------------------------------------------

func superviseTraceSelectAnswerOverReport(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	candidates := []RelayCandidate{
		NewRelayCandidate(0, false, false, false, RankReport, time.Time{}),
		NewRelayCandidate(0, false, false, false, RankAnswer, time.Time{}),
	}
	idx, wait := PickRelayIndex(candidates, now, 5*time.Minute, true)
	if idx != 1 || wait != 0 {
		t.Fatalf("PickRelayIndex = (%d, %v), want (1, 0)", idx, wait)
	}
	r := newSuperviseTraceRecorder("select_answer_over_report", "select", map[string]any{
		"selectMode": "answer_over_report",
	})
	r.step([]string{"PickRelay"}, map[string]any{
		"selectDone": true, "selectIdx": 1, "selectWait": 0,
	})
	return r
}

func superviseTraceSelectHeldWait(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	candidates := []RelayCandidate{
		NewRelayCandidate(30*time.Second, false, false, false, RankOther, time.Time{}),
		NewRelayCandidate(60*time.Second, false, false, false, RankOther, time.Time{}),
	}
	idx, wait := PickRelayIndex(candidates, now, 5*time.Minute, true)
	if idx != -1 || wait != 30*time.Second {
		t.Fatalf("PickRelayIndex = (%d, %v), want (-1, 30s)", idx, wait)
	}
	r := newSuperviseTraceRecorder("select_held_wait", "select", map[string]any{
		"selectMode": "held_wait",
	})
	r.step([]string{"PickRelay"}, map[string]any{
		"selectDone": true, "selectIdx": -1, "selectWait": 1,
	})
	return r
}

func superviseTraceSelectAgedOldest(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	candidates := []RelayCandidate{
		NewRelayCandidate(0, false, false, false, RankReport, now),
		NewRelayCandidate(0, false, false, false, RankOther, now.Add(-10*time.Minute)),
	}
	idx, wait := PickRelayIndex(candidates, now, 5*time.Minute, true)
	if idx != 1 || wait != 0 {
		t.Fatalf("PickRelayIndex = (%d, %v), want (1, 0)", idx, wait)
	}
	r := newSuperviseTraceRecorder("select_aged_oldest", "select", map[string]any{
		"selectMode": "aged_oldest_first",
	})
	r.step([]string{"PickRelay"}, map[string]any{
		"selectDone": true, "selectIdx": 1, "selectWait": 0,
	})
	return r
}

func superviseTraceSelectOwnerOverAnswer(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	candidates := []RelayCandidate{
		NewRelayCandidate(0, false, true, false, RankReport, time.Time{}),
		NewRelayCandidate(0, false, false, false, RankAnswer, time.Time{}),
	}
	idx, wait := PickRelayIndex(candidates, now, 5*time.Minute, true)
	if idx != 0 || wait != 0 {
		t.Fatalf("PickRelayIndex = (%d, %v), want (0, 0)", idx, wait)
	}
	r := newSuperviseTraceRecorder("select_owner_over_answer", "select", map[string]any{
		"selectMode": "owner_over_answer",
	})
	r.step([]string{"PickRelay"}, map[string]any{
		"selectDone": true, "selectIdx": 0, "selectWait": 0,
	})
	return r
}

func superviseTraceSelectStuckAfterHeld(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	candidates := []RelayCandidate{
		NewRelayCandidate(0, true, false, false, RankOther, time.Time{}),
		NewRelayCandidate(30*time.Second, false, false, false, RankOther, time.Time{}),
	}
	idx, wait := PickRelayIndex(candidates, now, 5*time.Minute, true)
	if idx != 0 || wait != 0 {
		t.Fatalf("PickRelayIndex = (%d, %v), want (0, 0)", idx, wait)
	}
	r := newSuperviseTraceRecorder("select_stuck_after_held", "select", map[string]any{
		"selectMode": "stuck_after_held",
	})
	r.step([]string{"PickRelay"}, map[string]any{
		"selectDone": true, "selectIdx": 0, "selectWait": 0,
	})
	return r
}

// ---------------------------------------------------------------------------
// Delivered scenarios (delivered.go)
// ---------------------------------------------------------------------------

func superviseTraceDeliveredBoth(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	var tracker DeliveredTracker
	key1 := SignalKey("sig", "k1")
	key2 := SignalKey("sig", "k2")
	r := newSuperviseTraceRecorder("delivered_both", "delivered", nil)
	tracker.Record("conv-target", []string{key1}, now)
	r.step([]string{"RecordDeliveredK1"}, map[string]any{
		"deliveredState": "k1", "deliveredLiveK1": true, "deliveredFresh": true,
	})
	tracker.Record("conv-target", []string{key2}, now)
	r.step([]string{"RecordDeliveredK2"}, map[string]any{
		"deliveredState": "both", "deliveredLiveK2": true, "deliveredFresh": true,
	})
	if !tracker.Has("conv-target", key1) || !tracker.Has("conv-target", key2) {
		t.Fatal("delivered keys were not both retained")
	}
	tracker.Record("conv-target", []string{key1}, now)
	r.emit(nil)
	if snap := tracker.Snapshot("conv-target"); len(snap) != 2 {
		t.Fatalf("duplicate Record grew snapshot to %d, want 2", len(snap))
	}
	return r
}

func superviseTraceDeliveredPruned(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	var tracker DeliveredTracker
	key1 := SignalKey("sig", "k1")
	key2 := SignalKey("sig", "k2")
	r := newSuperviseTraceRecorder("delivered_pruned", "delivered", nil)
	tracker.Record("conv-target", []string{key1}, now)
	r.step([]string{"RecordDeliveredK1"}, map[string]any{
		"deliveredState": "k1", "deliveredLiveK1": true, "deliveredFresh": true,
	})
	aged := now.Add(25 * time.Hour)
	r.step([]string{"AgeDeliveredPastRetention"}, map[string]any{
		"deliveredAged": true, "deliveredFresh": false,
	})
	tracker.Record("conv-target", []string{key2}, aged)
	r.step([]string{"RecordDeliveredK2"}, map[string]any{
		"deliveredState": "k2", "deliveredAged": false,
		"deliveredPruned": true, "deliveredLiveK1": false,
		"deliveredLiveK2": true, "deliveredFresh": true,
	})
	if tracker.Has("conv-target", key1) || !tracker.Has("conv-target", key2) {
		t.Fatal("aged record did not prune the old key and retain the new one")
	}
	return r
}

func superviseTraceDeliveredPostPruneSecondKey(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	var tracker DeliveredTracker
	key1 := SignalKey("sig", "k1")
	key2 := SignalKey("sig", "k2")
	r := newSuperviseTraceRecorder("delivered_post_prune_second_key", "delivered", nil)
	tracker.Record("conv-target", []string{key1}, now)
	r.step([]string{"RecordDeliveredK1"}, map[string]any{
		"deliveredState": "k1", "deliveredLiveK1": true, "deliveredFresh": true,
	})
	aged := now.Add(25 * time.Hour)
	r.step([]string{"AgeDeliveredPastRetention"}, map[string]any{
		"deliveredAged": true, "deliveredFresh": false,
	})
	tracker.Record("conv-target", []string{key2}, aged)
	r.step([]string{"RecordDeliveredK2"}, map[string]any{
		"deliveredState": "k2", "deliveredAged": false,
		"deliveredPruned": true, "deliveredLiveK1": false,
		"deliveredLiveK2": true, "deliveredFresh": true,
	})
	fresh := aged.Add(time.Minute)
	tracker.Record("conv-target", []string{key1}, fresh)
	r.step([]string{"RecordDeliveredK1"}, map[string]any{
		"deliveredState": "both", "deliveredAged": false,
		"deliveredPruned": true, "deliveredLiveK1": true,
		"deliveredLiveK2": true, "deliveredFresh": true,
	})
	if !tracker.Has("conv-target", key1) || !tracker.Has("conv-target", key2) {
		t.Fatal("fresh second key after prune was not unioned with the retained key")
	}
	if snap := tracker.Snapshot("conv-target"); len(snap) != 2 {
		t.Fatalf("post-prune snapshot len = %d, want 2", len(snap))
	}
	return r
}

// ---------------------------------------------------------------------------
// Timeout scenarios (AdvanceRelayLook, UnconfirmedRestDue, WakePhase)
// ---------------------------------------------------------------------------

func superviseTraceTimeoutLookReleased(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	deliveryQueued := true
	looks := 0
	lookAfter := time.Time{}
	lookGap := 30 * time.Second
	maxWait := 2 * time.Minute
	since := now
	r := newSuperviseTraceRecorder("timeout_look_released", "timeout", nil)

	calls := []struct {
		at           time.Time
		wantWait     time.Duration
		wantReleased bool
	}{
		{now, lookGap, false},
		{now.Add(30 * time.Second), lookGap, false},
		{now.Add(60 * time.Second), lookGap, false},
		{now.Add(90 * time.Second), lookGap, false},
		{now.Add(maxWait), lookGap, true},
	}
	for i, c := range calls {
		elapsed := DeliveryQueuedElapsed(since, c.at, maxWait)
		wait, releasedElapsed, released := AdvanceRelayLook(
			&deliveryQueued, &looks, &lookAfter,
			now, time.Time{}, now, now, c.at,
			lookGap, maxWait, 3,
		)
		if released != c.wantReleased || wait != c.wantWait {
			t.Fatalf("call %d AdvanceRelayLook = (%v, released=%v), want (%v, %v)",
				i, wait, released, c.wantWait, c.wantReleased)
		}
		if released {
			if deliveryQueued || releasedElapsed != maxWait || looks != 1 {
				t.Fatalf("call %d released state = (queued=%v, elapsed=%v, looks=%d)",
					i, deliveryQueued, releasedElapsed, looks)
			}
			step := int(releasedElapsed / lookGap)
			if step != 4 {
				t.Fatalf("released elapsed step = %d, want 4", step)
			}
			r.step([]string{"LookTick", "AdvanceLookExpired"}, map[string]any{
				"lookPhase": "released", "lookElapsed": step,
			})
			continue
		}
		if !deliveryQueued || looks != 0 {
			t.Fatalf("call %d pending state = (queued=%v, looks=%d)", i, deliveryQueued, looks)
		}
		step := int(elapsed / lookGap)
		if step != i {
			t.Fatalf("call %d elapsed step = %d, want %d", i, step, i)
		}
		if i == 0 {
			r.step([]string{"AdvanceLookQueued"}, map[string]any{
				"lookPhase": "queued", "lookElapsed": step,
			})
		} else {
			r.step([]string{"LookTick"}, map[string]any{"lookElapsed": step})
		}
	}
	return r
}

func superviseUnconfirmedSession(status string) proto.Session {
	return proto.Session{
		SessionID: "conv",
		Status:    status,
		Queued:    []string{"owner msg"},
		Hierarchy: &proto.SessionHierarchy{QueuedUnconfirmed: []int{0}},
	}
}

func superviseTraceTimeoutRestTold(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	after := 30 * time.Minute
	var tracker SetupTracker
	sess := superviseUnconfirmedSession(proto.StatusIdle)
	r := newSuperviseTraceRecorder("timeout_rest_told", "timeout", nil)

	if due := tracker.UnconfirmedRestDue([]proto.Session{sess}, now, after); len(due) != 0 {
		t.Fatalf("due at start = %d, want 0", len(due))
	}
	r.step([]string{"RestStart"}, map[string]any{"restState": "resting", "restTicks": 0})
	if due := tracker.UnconfirmedRestDue([]proto.Session{sess}, now.Add(10*time.Minute), after); len(due) != 0 {
		t.Fatalf("due at 10m = %d, want 0", len(due))
	}
	r.step([]string{"RestTick"}, map[string]any{"restTicks": 1})
	if due := tracker.UnconfirmedRestDue([]proto.Session{sess}, now.Add(20*time.Minute), after); len(due) != 0 {
		t.Fatalf("due at 20m = %d, want 0", len(due))
	}
	r.step([]string{"RestTick"}, map[string]any{"restTicks": 2})
	due := tracker.UnconfirmedRestDue([]proto.Session{sess}, now.Add(30*time.Minute), after)
	if len(due) != 1 {
		t.Fatalf("due at threshold = %d, want 1", len(due))
	}
	r.step([]string{"RestDue"}, map[string]any{
		"restState": "told", "restEverTold": true, "restDueWhenReady": true,
	})
	if again := tracker.UnconfirmedRestDue([]proto.Session{sess}, now.Add(40*time.Minute), after); len(again) != 0 {
		t.Fatalf("second due = %d, want 0", len(again))
	}
	return r
}

func superviseTraceTimeoutRestResetTold(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	after := 30 * time.Minute
	var tracker SetupTracker
	idle := superviseUnconfirmedSession(proto.StatusIdle)
	r := newSuperviseTraceRecorder("timeout_rest_reset_told", "timeout", nil)
	tracker.UnconfirmedRestDue([]proto.Session{idle}, now, after)
	r.step([]string{"RestStart"}, map[string]any{"restState": "resting", "restTicks": 0})
	tracker.UnconfirmedRestDue([]proto.Session{idle}, now.Add(10*time.Minute), after)
	r.step([]string{"RestTick"}, map[string]any{"restTicks": 1})
	tracker.UnconfirmedRestDue([]proto.Session{idle}, now.Add(20*time.Minute), after)
	r.step([]string{"RestTick"}, map[string]any{"restTicks": 2})
	if due := tracker.UnconfirmedRestDue([]proto.Session{idle}, now.Add(30*time.Minute), after); len(due) != 1 {
		t.Fatalf("due at threshold = %d, want 1", len(due))
	}
	r.step([]string{"RestDue"}, map[string]any{
		"restState": "told", "restEverTold": true, "restDueWhenReady": true,
	})
	working := superviseUnconfirmedSession(proto.StatusWorking)
	if due := tracker.UnconfirmedRestDue([]proto.Session{working}, now.Add(35*time.Minute), after); len(due) != 0 {
		t.Fatalf("due while working = %d, want 0", len(due))
	}
	r.step([]string{"RestWorkResetTold"}, map[string]any{"restTicks": 0})
	if due := tracker.UnconfirmedRestDue([]proto.Session{idle}, now.Add(80*time.Minute), after); len(due) != 0 {
		t.Fatalf("told rest retold after work reset: %d", len(due))
	}
	return r
}

func superviseTraceTimeoutWakeDelivered(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	r := newSuperviseTraceRecorder("timeout_wake_delivered", "timeout", nil)
	queued := WakeQueued()
	text, err := queued.MarshalText()
	if err != nil || string(text) != "queued" {
		t.Fatalf("WakeQueued marshal = %q, %v", text, err)
	}
	r.step([]string{"WakeQueue"}, map[string]any{"wakePhase": "queued"})
	confirming := WakeConfirming()
	text, err = confirming.MarshalText()
	if err != nil || string(text) != "pending_confirmation" {
		t.Fatalf("WakeConfirming marshal = %q, %v", text, err)
	}
	r.step([]string{"WakeConfirm"}, map[string]any{"wakePhase": "pending_confirmation"})
	delivered := WakeDelivered()
	text, err = delivered.MarshalText()
	if err != nil || string(text) != "delivered" {
		t.Fatalf("WakeDelivered marshal = %q, %v", text, err)
	}
	r.step([]string{"WakeDeliver"}, map[string]any{
		"wakePhase": "delivered", "wakeEverDelivered": true,
	})
	return r
}

func superviseTraceTimeoutWakeUnknown(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	r := newSuperviseTraceRecorder("timeout_wake_unknown", "timeout", nil)
	var phase WakePhase
	if err := phase.UnmarshalText([]byte("unexpected-token")); err != nil {
		t.Fatalf("UnmarshalText error: %v", err)
	}
	text, err := phase.MarshalText()
	if err != nil || string(text) != "pending_confirmation" {
		t.Fatalf("unknown wake phase decoded to %q, %v", text, err)
	}
	r.step([]string{"WakeUnknownDecode"}, map[string]any{"wakePhase": "pending_confirmation"})
	return r
}

// ---------------------------------------------------------------------------
// Offline scenarios (OfflineTracker in relay_offline.go)
// ---------------------------------------------------------------------------

func superviseTraceOfflineBackoffCapped(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	base := 30 * time.Second
	maxCap := 90 * time.Second
	logInterval := 10 * time.Minute
	var tracker OfflineTracker
	r := newSuperviseTraceRecorder("offline_backoff_capped", "offline", nil)

	delay, shouldLog, suppressed := tracker.Record("conv", base, maxCap, logInterval, now)
	if delay != 30*time.Second || !shouldLog || suppressed != 0 {
		t.Fatalf("record 1 = (%v, %v, %d)", delay, shouldLog, suppressed)
	}
	r.step([]string{"OfflineRecordLogged"}, map[string]any{
		"offlineFails": 1, "offlineBackoffStep": 1, "offlineRemaining": 1,
		"offlineLogState": "logged", "offlineLogCount": 1,
		"offlineSuppressed": 0, "offlineClock": 0,
	})
	at := now
	for i, want := range []struct {
		delay time.Duration
		fails int
		step  int
	}{
		{60 * time.Second, 2, 2},
		{90 * time.Second, 3, 3},
		{90 * time.Second, 4, 3},
	} {
		at = at.Add(logInterval)
		r.step([]string{"OfflineClockElapse"}, map[string]any{
			"offlineClock": 1, "offlineLogCount": 0,
		})
		delay, shouldLog, suppressed = tracker.Record("conv", base, maxCap, logInterval, at)
		if delay != want.delay || !shouldLog || suppressed != 0 {
			t.Fatalf("record %d = (%v, %v, %d), want (%v, true, 0)", i+2, delay, shouldLog, suppressed, want.delay)
		}
		r.step([]string{"OfflineRecordLogged"}, map[string]any{
			"offlineFails": want.fails, "offlineBackoffStep": want.step,
			"offlineRemaining": want.step, "offlineLogState": "logged",
			"offlineLogCount": 1, "offlineSuppressed": 0, "offlineClock": 0,
		})
	}
	if tracker.Fails("conv") != 4 || tracker.Remaining("conv", at) != 90*time.Second {
		t.Fatalf("fails=%d remaining=%v", tracker.Fails("conv"), tracker.Remaining("conv", at))
	}
	return r
}

func superviseTraceOfflineSuppressed(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	base := 30 * time.Second
	maxCap := 90 * time.Second
	logInterval := 10 * time.Minute
	var tracker OfflineTracker
	r := newSuperviseTraceRecorder("offline_suppressed", "offline", nil)
	delay, shouldLog, suppressed := tracker.Record("conv", base, maxCap, logInterval, now)
	if delay != 30*time.Second || !shouldLog || suppressed != 0 {
		t.Fatalf("record 1 = (%v, %v, %d)", delay, shouldLog, suppressed)
	}
	r.step([]string{"OfflineRecordLogged"}, map[string]any{
		"offlineFails": 1, "offlineBackoffStep": 1, "offlineRemaining": 1,
		"offlineLogState": "logged", "offlineLogCount": 1,
		"offlineSuppressed": 0, "offlineClock": 0,
	})
	delay, shouldLog, suppressed = tracker.Record("conv", base, maxCap, logInterval, now)
	if delay != 60*time.Second || shouldLog || suppressed != 0 {
		t.Fatalf("record 2 = (%v, %v, %d)", delay, shouldLog, suppressed)
	}
	r.step([]string{"OfflineRecordSuppressed"}, map[string]any{
		"offlineFails": 2, "offlineBackoffStep": 2, "offlineRemaining": 2,
		"offlineLogState": "suppressed", "offlineLogCount": 1,
		"offlineSuppressed": 1, "offlineClock": 0,
	})
	delay, shouldLog, suppressed = tracker.Record("conv", base, maxCap, logInterval, now)
	if delay != 90*time.Second || shouldLog || suppressed != 0 {
		t.Fatalf("record 3 = (%v, %v, %d)", delay, shouldLog, suppressed)
	}
	r.step([]string{"OfflineRecordSuppressed"}, map[string]any{
		"offlineFails": 3, "offlineBackoffStep": 3, "offlineRemaining": 3,
		"offlineLogState": "suppressed", "offlineLogCount": 1,
		"offlineSuppressed": 2, "offlineClock": 0,
	})
	r.step([]string{"OfflineClockElapse"}, map[string]any{
		"offlineClock": 1, "offlineLogCount": 0,
	})
	delay, shouldLog, suppressed = tracker.Record("conv", base, maxCap, logInterval, now.Add(logInterval))
	if delay != 90*time.Second || !shouldLog || suppressed != 2 {
		t.Fatalf("record 4 = (%v, %v, %d), want (90s, true, 2)", delay, shouldLog, suppressed)
	}
	r.step([]string{"OfflineRecordLogged"}, map[string]any{
		"offlineFails": 4, "offlineBackoffStep": 3, "offlineRemaining": 3,
		"offlineLogState": "logged", "offlineLogCount": 1,
		"offlineSuppressed": 0, "offlineClock": 0,
	})
	return r
}

func superviseTraceOfflineCleared(t *testing.T) *superviseTraceRecorder {
	t.Helper()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	base := 30 * time.Second
	maxCap := 90 * time.Second
	logInterval := 10 * time.Minute
	var tracker OfflineTracker
	r := newSuperviseTraceRecorder("offline_cleared", "offline", nil)
	tracker.Record("conv", base, maxCap, logInterval, now)
	r.step([]string{"OfflineRecordLogged"}, map[string]any{
		"offlineFails": 1, "offlineBackoffStep": 1, "offlineRemaining": 1,
		"offlineLogState": "logged", "offlineLogCount": 1,
		"offlineSuppressed": 0, "offlineClock": 0,
	})
	r.step([]string{"OfflineClockElapse"}, map[string]any{
		"offlineClock": 1, "offlineLogCount": 0,
	})
	if !tracker.Clear("conv") {
		t.Fatal("Clear did not remove the tracked conversation")
	}
	r.step([]string{"OfflineClear"}, map[string]any{
		"offlineFails": 0, "offlineBackoffStep": 0, "offlineRemaining": 0,
		"offlineLogState": "never", "offlineLogCount": 0,
		"offlineSuppressed": 0, "offlineClock": 0, "offlineCleared": true,
	})
	if tracker.Fails("conv") != 0 || tracker.Remaining("conv", now) != 0 || tracker.Len() != 0 {
		t.Fatalf("cleared tracker fails=%d remaining=%v len=%d",
			tracker.Fails("conv"), tracker.Remaining("conv", now), tracker.Len())
	}
	return r
}

// TestSuperviseHoldTraceExport drives deterministic scenarios through the
// real production functions and exports the bounded model state as JSONL when
// PERSONA_SUPERVISEQUEUE_TRACE_DIR is set.
func TestSuperviseHoldTraceExport(t *testing.T) {
	recorders := superviseTraceScenarios(t)
	if len(recorders) < 12 {
		t.Fatalf("expected at least 12 trace scenarios, got %d", len(recorders))
	}
	outDir := os.Getenv(superviseTraceEnv)
	seen := make(map[string]bool, len(recorders))
	for _, rec := range recorders {
		if rec == nil {
			t.Fatal("scenario returned a nil recorder")
		}
		if len(rec.rows) == 0 {
			t.Fatalf("scenario %q produced no trace rows", rec.scenario)
		}
		if seen[rec.scenario] {
			t.Fatalf("duplicate scenario name %q", rec.scenario)
		}
		seen[rec.scenario] = true
		for i, row := range rec.rows {
			if row.Seq != i {
				t.Fatalf("%s row %d has seq %d", rec.scenario, i, row.Seq)
			}
			if row.State["component"] != rec.component {
				t.Fatalf("%s row %d component = %v, want %s", rec.scenario, i, row.State["component"], rec.component)
			}
		}
		if outDir == "" {
			continue
		}
		var buf []byte
		for _, row := range rec.rows {
			line, err := json.Marshal(row)
			if err != nil {
				t.Fatalf("marshal %s: %v", rec.scenario, err)
			}
			buf = append(buf, line...)
			buf = append(buf, '\n')
		}
		if err := os.WriteFile(filepath.Join(outDir, rec.scenario+".jsonl"), buf, 0o644); err != nil {
			t.Fatalf("write %s trace: %v", rec.scenario, err)
		}
	}
}
