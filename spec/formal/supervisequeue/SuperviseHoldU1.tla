------------------------------ MODULE SuperviseHoldU1 ------------------------------
(* Bounded TLA+ model of the core supervisequeue hold / release / drain /
   parked / queue-order / delivery / timeout state machine in
   server/internal/assistant/supervisequeue:

     hold.go        Hold.Defer / Release / Pending / Due / Notable / InTurn
     relay_policy.go HoldForSessionAt gate, PickRelayIndex selection
     hold_timer.go  HoldTimers / HoldCallbacks schedule, fire, stale, close
     queue_order.go InsertQueued / OrderQueued stable priority ordering
     drain_turns.go DrainTurns Begin / Settling / Observe / End / Remaining
     held_back.go   HeldBack Add / Take conservation
     parked_queue.go IdleParkedRuntimeQueue, SelectForParkedRuntimeQueue,
                    ParkedDeliveryQueuedRecheckWait
     delivered.go   DeliveredTracker Record / prune monotonicity
     relay_policy.go AdvanceRelayLook delivery-queued timeout
     unconfirmed_rest.go UnconfirmedRestDue rest threshold and tell-once
     stuck_wake.go  WakePhase closed vocabulary and terminal delivery
     relay_offline.go OfflineTracker backoff, rate-limited log, Clear
     relay_setup.go SetupDelay doubling capped backoff

   The model selects one of ten disjoint components in Init so the reachable
   state space is the sum of the component machines rather than their product.
   Strict = TRUE models the current Go guards; Strict = FALSE is the ablation
   that lets a gated session dispatch and must be caught by TLC.

   The state space is bounded: clocks, counts, queue length (0..3) and the
   offline failure count (0..4) have fixed finite domains, and the always
   enabled Idle action keeps every terminal state live. *)

EXTENDS Integers, Sequences, TLC

CONSTANT Strict

VARIABLES
  component,          (* "hold" | "gate" | "timer" | "queue" | "drain" |
                         "parked" | "select" | "delivered" | "timeout" |
                         "offline" *)
  (* hold: hold.go *)
  clock, holdPhase, holdCount, holdUntil, holdTo, recipient, listed,
  releaseRecipientFree, expiredWhenDue,
  (* gate: relay_policy.go HoldForSessionAt *)
  stalled, usageHold, blocked, supervision, continuation, gated, evaluated,
  dispatched, dispatchedWhileGated,
  (* timer: hold_timer.go *)
  timerPhase, timerReplaced, timerStaleFired, timerDrains, drainInFlight,
  everClosed, staleDrained,
  (* queue: queue_order.go *)
  queueSeq, pinHead, pinnedHeadId, queueReorders,
  (* drain: drain_turns.go and held_back.go *)
  drainPhase, drainRetry, settling, drainStarted, drainWaitSettled,
  drainRegressed, drainSettlingExpired,
  heldBackState, heldBackIssued, heldBackReturned,
  (* parked: parked_queue.go *)
  parkedMode, parkedPickKind, parkedIndex, parkedWaitStep, parkedDone,
  sessionStatus, starting, queueSendNow, waitingQueued, parkedSession,
  lookGap, maxWait, recheckWait,
  (* select: relay_policy.go PickRelayIndex *)
  selectMode, selectDone, selectIdx, selectWait,
  (* delivered: delivered.go *)
  deliveredState, deliveredAged, deliveredPruned, deliveredLiveK1,
  deliveredLiveK2, deliveredFresh,
  (* timeout: AdvanceRelayLook, UnconfirmedRestDue, WakePhase *)
  lookPhase, lookElapsed, restState, restTicks, restEverTold,
  restDueWhenReady, wakePhase, wakeEverDelivered,
  (* offline: relay_offline.go and SetupDelay *)
  offlineFails, offlineBackoffStep, offlineRemaining, offlineLogState,
  offlineLogCount, offlineSuppressed, offlineClock, offlineCleared

vars == <<component, clock, holdPhase, holdCount, holdUntil, holdTo,
          recipient, listed, releaseRecipientFree, expiredWhenDue,
          stalled, usageHold, blocked, supervision, continuation, gated,
          evaluated, dispatched, dispatchedWhileGated,
          timerPhase, timerReplaced, timerStaleFired, timerDrains,
          drainInFlight, everClosed, staleDrained,
          queueSeq, pinHead, pinnedHeadId, queueReorders,
          drainPhase, drainRetry, settling, drainStarted, drainWaitSettled,
          drainRegressed, drainSettlingExpired,
          heldBackState, heldBackIssued, heldBackReturned,
          parkedMode, parkedPickKind, parkedIndex, parkedWaitStep, parkedDone,
          sessionStatus, starting, queueSendNow, waitingQueued, parkedSession,
          lookGap, maxWait, recheckWait,
          selectMode, selectDone, selectIdx, selectWait,
          deliveredState, deliveredAged, deliveredPruned, deliveredLiveK1,
          deliveredLiveK2, deliveredFresh,
          lookPhase, lookElapsed, restState, restTicks, restEverTold,
          restDueWhenReady, wakePhase, wakeEverDelivered,
          offlineFails, offlineBackoffStep, offlineRemaining, offlineLogState,
          offlineLogCount, offlineSuppressed, offlineClock, offlineCleared>>

Components ==
  {"hold", "gate", "timer", "queue", "drain", "parked", "select",
   "delivered", "timeout", "offline"}

QueueItemDomain == {10, 11, 12, 20, 21, 22, 30, 31, 32, 40, 41, 42}

SelectModes ==
  {"answer_over_report", "report_before_other", "urgent_over_report",
   "urgent_disabled_report_first", "owner_over_answer",
   "aged_oldest_first", "stuck_after_held", "held_wait",
   "urgent_conv_first"}

ParkedPickKinds ==
  {"picked_withdrawn", "picked_due", "held_wait", "alt_withdrawn",
   "alt_due"}

(* ---------------------------------------------------------------------------
   Pure specification helpers mirroring the production functions
   --------------------------------------------------------------------------- *)

Min(a, b) == IF a <= b THEN a ELSE b

IdOf(x) == x \div 10

TierOf(x) == x % 10

HoldBackoff(n) == IF n >= 3 THEN 3 ELSE n + 1

DeferUntil(c, n) == Min(5, c + HoldBackoff(n))

SoonerUntil(c) == Min(5, c + 1)

RECURSIVE InsertSorted(_, _)
InsertSorted(q, item) ==
  IF Len(q) = 0
  THEN <<item>>
  ELSE IF TierOf(item) < TierOf(q[1]) THEN <<item>> \o q
  ELSE <<q[1]>> \o InsertSorted(SubSeq(q, 2, Len(q)), item)

QueueAfterInsert(q, item, pin) ==
  IF pin /\ Len(q) > 0
  THEN <<q[1]>> \o InsertSorted(SubSeq(q, 2, Len(q)), item)
  ELSE InsertSorted(q, item)

RECURSIVE SortStable(_)
SortStable(q) ==
  IF Len(q) <= 1
  THEN q
  ELSE InsertSorted(SortStable(SubSeq(q, 1, Len(q) - 1)), q[Len(q)])

ReplaceItemTier(q, j, t) ==
  [k \in 1..Len(q) |-> IF k = j THEN IdOf(q[k]) * 10 + t ELSE q[k]]

OrderSuffix(q, pin) ==
  IF pin /\ Len(q) > 0
  THEN <<q[1]>> \o SortStable(SubSeq(q, 2, Len(q)))
  ELSE SortStable(q)

QueueSortStart == IF pinHead /\ Len(queueSeq) > 0 THEN 2 ELSE 1

QueueSortedFrom(q, start) ==
  IF Len(q) <= 1
  THEN TRUE
  ELSE \A i \in start..(Len(q) - 1) : TierOf(q[i]) <= TierOf(q[i + 1])

QueueFifoFrom(q, start) ==
  \A i \in 1..Len(q), j \in 1..Len(q) :
    (i < j /\ TierOf(q[i]) = TierOf(q[j])) => IdOf(q[i]) < IdOf(q[j])

RecheckSpec(g, m) ==
  LET w == IF g > 2 THEN g ELSE 2
  IN IF m > 0 /\ m < w THEN (IF g > m THEN g ELSE m) ELSE w

ParkedExpectedIndex(k) ==
  CASE k = "picked_withdrawn" -> 0
    [] k = "picked_due" -> 0
    [] k = "alt_withdrawn" -> 1
    [] k = "alt_due" -> 1
    [] k = "held_wait" -> -1
    [] OTHER -> -1

ParkedExpectedWait(k) == IF k = "held_wait" THEN 1 ELSE 0

SelectIdxOf(m) ==
  CASE m = "answer_over_report" -> 1
    [] m = "report_before_other" -> 0
    [] m = "urgent_over_report" -> 1
    [] m = "urgent_disabled_report_first" -> 0
    [] m = "owner_over_answer" -> 0
    [] m = "aged_oldest_first" -> 1
    [] m = "stuck_after_held" -> 0
    [] m = "held_wait" -> -1
    [] m = "urgent_conv_first" -> 1
    [] OTHER -> -1

SelectWaitOf(m) == IF m = "held_wait" THEN 1 ELSE 0

OfflineBackoffStep(f) == IF f >= 3 THEN 3 ELSE f

(* ---------------------------------------------------------------------------
   Component neutral states
   --------------------------------------------------------------------------- *)

HoldNeutral ==
  /\ clock = 0
  /\ holdPhase = "none"
  /\ holdCount = 0
  /\ holdUntil = 0
  /\ holdTo = "none"
  /\ recipient = "idle"
  /\ listed = FALSE
  /\ releaseRecipientFree = FALSE
  /\ expiredWhenDue = FALSE

GateNeutral ==
  /\ stalled = FALSE
  /\ usageHold = FALSE
  /\ blocked = FALSE
  /\ supervision = FALSE
  /\ continuation = FALSE
  /\ gated = FALSE
  /\ evaluated = FALSE
  /\ dispatched = FALSE
  /\ dispatchedWhileGated = FALSE

TimerNeutral ==
  /\ timerPhase = "idle"
  /\ timerReplaced = FALSE
  /\ timerStaleFired = FALSE
  /\ timerDrains = 0
  /\ drainInFlight = FALSE
  /\ everClosed = FALSE
  /\ staleDrained = FALSE

QueueNeutral ==
  /\ queueSeq = <<>>
  /\ pinHead = FALSE
  /\ pinnedHeadId = 0
  /\ queueReorders = 0

DrainNeutral ==
  /\ drainPhase = "idle"
  /\ drainRetry = "none"
  /\ settling = FALSE
  /\ drainStarted = FALSE
  /\ drainWaitSettled = FALSE
  /\ drainRegressed = FALSE
  /\ drainSettlingExpired = FALSE
  /\ heldBackState = "empty"
  /\ heldBackIssued = 0
  /\ heldBackReturned = 0

ParkedNeutral ==
  /\ parkedMode = "none"
  /\ parkedPickKind = "none"
  /\ parkedIndex = -1
  /\ parkedWaitStep = 0
  /\ parkedDone = FALSE
  /\ sessionStatus = "working"
  /\ starting = FALSE
  /\ queueSendNow = FALSE
  /\ waitingQueued = FALSE
  /\ parkedSession = FALSE
  /\ lookGap = 0
  /\ maxWait = 0
  /\ recheckWait = 0

SelectNeutral ==
  /\ selectMode = "answer_over_report"
  /\ selectDone = FALSE
  /\ selectIdx = -1
  /\ selectWait = 0

DeliveredNeutral ==
  /\ deliveredState = "none"
  /\ deliveredAged = FALSE
  /\ deliveredPruned = FALSE
  /\ deliveredLiveK1 = FALSE
  /\ deliveredLiveK2 = FALSE
  /\ deliveredFresh = FALSE

TimeoutNeutral ==
  /\ lookPhase = "none"
  /\ lookElapsed = 0
  /\ restState = "none"
  /\ restTicks = 0
  /\ restEverTold = FALSE
  /\ restDueWhenReady = FALSE
  /\ wakePhase = "none"
  /\ wakeEverDelivered = FALSE

OfflineNeutral ==
  /\ offlineFails = 0
  /\ offlineBackoffStep = 0
  /\ offlineRemaining = 0
  /\ offlineLogState = "never"
  /\ offlineLogCount = 0
  /\ offlineSuppressed = 0
  /\ offlineClock = 0
  /\ offlineCleared = FALSE

(* ---------------------------------------------------------------------------
   Initial states (one disjoint component per initial state)
   --------------------------------------------------------------------------- *)

HoldInit ==
  /\ clock = 0
  /\ holdPhase = "none"
  /\ holdCount = 0
  /\ holdUntil = 0
  /\ holdTo = "none"
  /\ recipient \in {"working", "starting", "idle", "offline"}
  /\ listed \in BOOLEAN
  /\ releaseRecipientFree = FALSE
  /\ expiredWhenDue = FALSE

QueueInit ==
  /\ queueSeq = <<>>
  /\ pinHead \in BOOLEAN
  /\ pinnedHeadId = 0
  /\ queueReorders = 0

ParkedInit ==
  \/ /\ parkedMode = "classify"
     /\ sessionStatus \in {"idle", "done", "working"}
     /\ starting \in BOOLEAN
     /\ queueSendNow \in BOOLEAN
     /\ waitingQueued \in BOOLEAN
     /\ parkedSession = FALSE
     /\ lookGap = 0
     /\ maxWait = 0
     /\ recheckWait = 0
     /\ parkedPickKind = "none"
     /\ parkedIndex = -1
     /\ parkedWaitStep = 0
     /\ parkedDone = FALSE
  \/ /\ parkedMode = "recheck"
     /\ lookGap \in 0..3
     /\ maxWait \in 0..5
     /\ recheckWait = 0
     /\ sessionStatus = "working"
     /\ starting = FALSE
     /\ queueSendNow = FALSE
     /\ waitingQueued = FALSE
     /\ parkedSession = FALSE
     /\ parkedPickKind = "none"
     /\ parkedIndex = -1
     /\ parkedWaitStep = 0
     /\ parkedDone = FALSE
  \/ /\ parkedMode = "select"
     /\ parkedPickKind \in ParkedPickKinds
     /\ parkedIndex = -1
     /\ parkedWaitStep = 0
     /\ parkedDone = FALSE
     /\ sessionStatus = "working"
     /\ starting = FALSE
     /\ queueSendNow = FALSE
     /\ waitingQueued = FALSE
     /\ parkedSession = FALSE
     /\ lookGap = 0
     /\ maxWait = 0
     /\ recheckWait = 0

SelectInit ==
  /\ selectMode \in SelectModes
  /\ selectDone = FALSE
  /\ selectIdx = -1
  /\ selectWait = 0

Init ==
  \/ /\ component = "hold"
     /\ HoldInit
     /\ GateNeutral /\ TimerNeutral /\ QueueNeutral /\ DrainNeutral
     /\ ParkedNeutral /\ SelectNeutral /\ DeliveredNeutral
     /\ TimeoutNeutral /\ OfflineNeutral
  \/ /\ component = "gate"
     /\ HoldNeutral /\ GateNeutral /\ TimerNeutral /\ QueueNeutral
     /\ DrainNeutral /\ ParkedNeutral /\ SelectNeutral
     /\ DeliveredNeutral /\ TimeoutNeutral /\ OfflineNeutral
  \/ /\ component = "timer"
     /\ HoldNeutral /\ GateNeutral /\ TimerNeutral /\ QueueNeutral
     /\ DrainNeutral /\ ParkedNeutral /\ SelectNeutral
     /\ DeliveredNeutral /\ TimeoutNeutral /\ OfflineNeutral
  \/ /\ component = "queue"
     /\ HoldNeutral /\ GateNeutral /\ TimerNeutral /\ QueueInit
     /\ DrainNeutral /\ ParkedNeutral /\ SelectNeutral
     /\ DeliveredNeutral /\ TimeoutNeutral /\ OfflineNeutral
  \/ /\ component = "drain"
     /\ HoldNeutral /\ GateNeutral /\ TimerNeutral /\ QueueNeutral
     /\ DrainNeutral /\ ParkedNeutral /\ SelectNeutral
     /\ DeliveredNeutral /\ TimeoutNeutral /\ OfflineNeutral
  \/ /\ component = "parked"
     /\ HoldNeutral /\ GateNeutral /\ TimerNeutral /\ QueueNeutral
     /\ DrainNeutral /\ ParkedInit /\ SelectNeutral
     /\ DeliveredNeutral /\ TimeoutNeutral /\ OfflineNeutral
  \/ /\ component = "select"
     /\ HoldNeutral /\ GateNeutral /\ TimerNeutral /\ QueueNeutral
     /\ DrainNeutral /\ ParkedNeutral /\ SelectInit
     /\ DeliveredNeutral /\ TimeoutNeutral /\ OfflineNeutral
  \/ /\ component = "delivered"
     /\ HoldNeutral /\ GateNeutral /\ TimerNeutral /\ QueueNeutral
     /\ DrainNeutral /\ ParkedNeutral /\ SelectNeutral
     /\ DeliveredNeutral /\ TimeoutNeutral /\ OfflineNeutral
  \/ /\ component = "timeout"
     /\ HoldNeutral /\ GateNeutral /\ TimerNeutral /\ QueueNeutral
     /\ DrainNeutral /\ ParkedNeutral /\ SelectNeutral
     /\ DeliveredNeutral /\ TimeoutNeutral /\ OfflineNeutral
  \/ /\ component = "offline"
     /\ HoldNeutral /\ GateNeutral /\ TimerNeutral /\ QueueNeutral
     /\ DrainNeutral /\ ParkedNeutral /\ SelectNeutral
     /\ DeliveredNeutral /\ TimeoutNeutral /\ OfflineNeutral

(* ---------------------------------------------------------------------------
   Frame operators: every variable not listed by the active action is held.
   --------------------------------------------------------------------------- *)

FrameHold ==
  /\ clock' = clock /\ holdPhase' = holdPhase /\ holdCount' = holdCount
  /\ holdUntil' = holdUntil /\ holdTo' = holdTo /\ recipient' = recipient
  /\ listed' = listed /\ releaseRecipientFree' = releaseRecipientFree
  /\ expiredWhenDue' = expiredWhenDue

FrameGate ==
  /\ stalled' = stalled /\ usageHold' = usageHold /\ blocked' = blocked
  /\ supervision' = supervision /\ continuation' = continuation
  /\ gated' = gated /\ evaluated' = evaluated /\ dispatched' = dispatched
  /\ dispatchedWhileGated' = dispatchedWhileGated

FrameTimer ==
  /\ timerPhase' = timerPhase /\ timerReplaced' = timerReplaced
  /\ timerStaleFired' = timerStaleFired /\ timerDrains' = timerDrains
  /\ drainInFlight' = drainInFlight /\ everClosed' = everClosed
  /\ staleDrained' = staleDrained

FrameQueue ==
  /\ queueSeq' = queueSeq /\ pinHead' = pinHead
  /\ pinnedHeadId' = pinnedHeadId /\ queueReorders' = queueReorders

FrameDrain ==
  /\ drainPhase' = drainPhase /\ drainRetry' = drainRetry
  /\ settling' = settling /\ drainStarted' = drainStarted
  /\ drainWaitSettled' = drainWaitSettled
  /\ drainRegressed' = drainRegressed
  /\ drainSettlingExpired' = drainSettlingExpired
  /\ heldBackState' = heldBackState /\ heldBackIssued' = heldBackIssued
  /\ heldBackReturned' = heldBackReturned

FrameParked ==
  /\ parkedMode' = parkedMode /\ parkedPickKind' = parkedPickKind
  /\ parkedIndex' = parkedIndex /\ parkedWaitStep' = parkedWaitStep
  /\ parkedDone' = parkedDone
  /\ sessionStatus' = sessionStatus /\ starting' = starting
  /\ queueSendNow' = queueSendNow /\ waitingQueued' = waitingQueued
  /\ parkedSession' = parkedSession /\ lookGap' = lookGap
  /\ maxWait' = maxWait /\ recheckWait' = recheckWait

FrameSelect ==
  /\ selectMode' = selectMode /\ selectDone' = selectDone
  /\ selectIdx' = selectIdx /\ selectWait' = selectWait

FrameDelivered ==
  /\ deliveredState' = deliveredState /\ deliveredAged' = deliveredAged
  /\ deliveredPruned' = deliveredPruned
  /\ deliveredLiveK1' = deliveredLiveK1
  /\ deliveredLiveK2' = deliveredLiveK2
  /\ deliveredFresh' = deliveredFresh

FrameTimeout ==
  /\ lookPhase' = lookPhase /\ lookElapsed' = lookElapsed
  /\ restState' = restState /\ restTicks' = restTicks
  /\ restEverTold' = restEverTold
  /\ restDueWhenReady' = restDueWhenReady
  /\ wakePhase' = wakePhase /\ wakeEverDelivered' = wakeEverDelivered

FrameOffline ==
  /\ offlineFails' = offlineFails
  /\ offlineBackoffStep' = offlineBackoffStep
  /\ offlineRemaining' = offlineRemaining
  /\ offlineLogState' = offlineLogState
  /\ offlineLogCount' = offlineLogCount
  /\ offlineSuppressed' = offlineSuppressed
  /\ offlineClock' = offlineClock
  /\ offlineCleared' = offlineCleared

FramesExceptHold ==
  /\ component' = component
  /\ FrameGate /\ FrameTimer /\ FrameQueue /\ FrameDrain /\ FrameParked
  /\ FrameSelect /\ FrameDelivered /\ FrameTimeout /\ FrameOffline

FramesExceptGate ==
  /\ component' = component
  /\ FrameHold /\ FrameTimer /\ FrameQueue /\ FrameDrain /\ FrameParked
  /\ FrameSelect /\ FrameDelivered /\ FrameTimeout /\ FrameOffline

FramesExceptTimer ==
  /\ component' = component
  /\ FrameHold /\ FrameGate /\ FrameQueue /\ FrameDrain /\ FrameParked
  /\ FrameSelect /\ FrameDelivered /\ FrameTimeout /\ FrameOffline

FramesExceptQueue ==
  /\ component' = component
  /\ FrameHold /\ FrameGate /\ FrameTimer /\ FrameDrain /\ FrameParked
  /\ FrameSelect /\ FrameDelivered /\ FrameTimeout /\ FrameOffline

FramesExceptDrain ==
  /\ component' = component
  /\ FrameHold /\ FrameGate /\ FrameTimer /\ FrameQueue /\ FrameParked
  /\ FrameSelect /\ FrameDelivered /\ FrameTimeout /\ FrameOffline

FramesExceptParked ==
  /\ component' = component
  /\ FrameHold /\ FrameGate /\ FrameTimer /\ FrameQueue /\ FrameDrain
  /\ FrameSelect /\ FrameDelivered /\ FrameTimeout /\ FrameOffline

FramesExceptSelect ==
  /\ component' = component
  /\ FrameHold /\ FrameGate /\ FrameTimer /\ FrameQueue /\ FrameDrain
  /\ FrameParked /\ FrameDelivered /\ FrameTimeout /\ FrameOffline

FramesExceptDelivered ==
  /\ component' = component
  /\ FrameHold /\ FrameGate /\ FrameTimer /\ FrameQueue /\ FrameDrain
  /\ FrameParked /\ FrameSelect /\ FrameTimeout /\ FrameOffline

FramesExceptTimeout ==
  /\ component' = component
  /\ FrameHold /\ FrameGate /\ FrameTimer /\ FrameQueue /\ FrameDrain
  /\ FrameParked /\ FrameSelect /\ FrameDelivered /\ FrameOffline

FramesExceptOffline ==
  /\ component' = component
  /\ FrameHold /\ FrameGate /\ FrameTimer /\ FrameQueue /\ FrameDrain
  /\ FrameParked /\ FrameSelect /\ FrameDelivered /\ FrameTimeout

(* ---------------------------------------------------------------------------
   Hold component (hold.go)
   --------------------------------------------------------------------------- *)

HoldDefer ==
  /\ component = "hold"
  /\ holdPhase \in {"none", "expired", "released"}
  /\ holdPhase' = "active"
  /\ holdCount' = Min(4, holdCount + 1) \* defer advances put-back count
  /\ holdUntil' = DeferUntil(clock, holdCount)
  /\ holdTo' = IF listed /\ recipient \in {"working", "starting"} THEN "conv" ELSE "none"
  /\ UNCHANGED <<clock, recipient, listed, releaseRecipientFree, expiredWhenDue>>
  /\ FramesExceptHold

HoldDeferSooner ==
  /\ component = "hold"
  /\ holdPhase \in {"none", "expired", "released"}
  /\ holdPhase' = "active"
  /\ holdCount' = Min(4, holdCount + 1) \* sooner retry advances put-back count
  /\ holdUntil' = SoonerUntil(clock)
  /\ holdTo' = IF listed /\ recipient \in {"working", "starting"} THEN "conv" ELSE "none"
  /\ UNCHANGED <<clock, recipient, listed, releaseRecipientFree, expiredWhenDue>>
  /\ FramesExceptHold

HoldTick ==
  /\ component = "hold"
  /\ clock < 5
  /\ clock' = clock + 1
  /\ UNCHANGED <<holdPhase, holdCount, holdUntil, holdTo, recipient, listed,
                 releaseRecipientFree, expiredWhenDue>>
  /\ FramesExceptHold

RecipientFree ==
  /\ component = "hold"
  /\ recipient \in {"working", "starting"}
  /\ recipient' = "idle"
  /\ UNCHANGED <<clock, holdPhase, holdCount, holdUntil, holdTo, listed,
                 releaseRecipientFree, expiredWhenDue>>
  /\ FramesExceptHold

HoldRelease ==
  /\ component = "hold"
  /\ holdPhase = "active"
  /\ holdTo = "conv"
  /\ listed
  /\ recipient \notin {"working", "starting"} \* release only when recipient is out of its turn
  /\ holdPhase' = "released"
  /\ holdUntil' = 0
  /\ holdTo' = "none"
  /\ releaseRecipientFree' = (recipient \notin {"working", "starting"})
  /\ UNCHANGED <<clock, holdCount, recipient, listed, expiredWhenDue>>
  /\ FramesExceptHold

HoldExpire ==
  /\ component = "hold"
  /\ holdPhase = "active"
  /\ clock >= holdUntil \* expiry waits for the due time
  /\ holdPhase' = "expired"
  /\ holdUntil' = 0
  /\ holdTo' = "none"
  /\ expiredWhenDue' = (clock >= holdUntil)
  /\ UNCHANGED <<clock, holdCount, recipient, listed, releaseRecipientFree>>
  /\ FramesExceptHold

(* ---------------------------------------------------------------------------
   Gate component (HoldForSessionAt in relay_policy.go)
   --------------------------------------------------------------------------- *)

EvaluateHoldGate ==
  \E s, u, b, sup, cont \in BOOLEAN :
    /\ component = "gate"
    /\ stalled' = s
    /\ usageHold' = u
    /\ blocked' = b
    /\ supervision' = sup
    /\ continuation' = cont
    /\ gated' = ((sup /\ (s \/ u)) \/ (cont /\ b)) \* HoldForSessionAt formula
    /\ evaluated' = TRUE
    /\ UNCHANGED <<dispatched, dispatchedWhileGated>>
    /\ FramesExceptGate

AttemptDispatch ==
  /\ component = "gate"
  /\ evaluated
  /\ (~gated \/ ~Strict) \* strict guard: never dispatch while gated
  /\ dispatched' = TRUE
  /\ dispatchedWhileGated' = gated
  /\ UNCHANGED <<stalled, usageHold, blocked, supervision, continuation,
                 gated, evaluated>>
  /\ FramesExceptGate

(* ---------------------------------------------------------------------------
   Timer component (hold_timer.go)
   --------------------------------------------------------------------------- *)

TimerSchedule ==
  /\ component = "timer"
  /\ timerPhase \in {"idle", "scheduled"}
  /\ timerPhase' = "scheduled"
  /\ UNCHANGED <<timerReplaced, timerStaleFired, timerDrains, drainInFlight,
                 everClosed, staleDrained>>
  /\ FramesExceptTimer

TimerReschedule ==
  /\ component = "timer"
  /\ timerPhase = "scheduled"
  /\ timerReplaced' = TRUE
  /\ UNCHANGED <<timerPhase, timerStaleFired, timerDrains, drainInFlight,
                 everClosed, staleDrained>>
  /\ FramesExceptTimer

TimerStopLocked ==
  /\ component = "timer"
  /\ timerPhase = "scheduled"
  /\ timerPhase' = "idle"
  /\ UNCHANGED <<timerReplaced, timerStaleFired, timerDrains, drainInFlight,
                 everClosed, staleDrained>>
  /\ FramesExceptTimer

TimerFire ==
  /\ component = "timer"
  /\ timerPhase = "scheduled"
  /\ timerPhase' = "running"
  /\ drainInFlight' = TRUE
  /\ UNCHANGED <<timerReplaced, timerStaleFired, timerDrains, everClosed,
                 staleDrained>>
  /\ FramesExceptTimer

TimerDrain ==
  /\ component = "timer"
  /\ drainInFlight
  /\ timerDrains' = Min(2, timerDrains + 1)
  /\ drainInFlight' = FALSE
  /\ timerPhase' = IF timerPhase = "closed" THEN "closed" ELSE "done"
  /\ UNCHANGED <<timerReplaced, timerStaleFired, everClosed, staleDrained>>
  /\ FramesExceptTimer

TimerClose ==
  /\ component = "timer"
  /\ timerPhase /= "closed"
  /\ timerPhase' = "closed"
  /\ everClosed' = TRUE
  /\ UNCHANGED <<timerReplaced, timerStaleFired, timerDrains, drainInFlight,
                 staleDrained>>
  /\ FramesExceptTimer

TimerStaleCallback ==
  /\ component = "timer"
  /\ (timerPhase = "closed" \/ timerReplaced)
  /\ timerStaleFired' = TRUE
  /\ timerDrains' = timerDrains \* stale callback never drains
  /\ staleDrained' = (timerDrains' > timerDrains)
  /\ UNCHANGED <<timerPhase, timerReplaced, drainInFlight, everClosed>>
  /\ FramesExceptTimer

(* ---------------------------------------------------------------------------
   Queue component (queue_order.go)
   --------------------------------------------------------------------------- *)

QueueInsert ==
  \E t \in 0..2 :
    LET item == (Len(queueSeq) + 1) * 10 + t
    IN /\ component = "queue"
       /\ Len(queueSeq) < 4
       /\ queueSeq' = QueueAfterInsert(queueSeq, item, pinHead)
       /\ pinnedHeadId' = IF pinHead /\ Len(queueSeq) = 0 THEN IdOf(item) ELSE pinnedHeadId
       /\ UNCHANGED <<pinHead, queueReorders>>
       /\ FramesExceptQueue

QueueReorder ==
  \E j \in 1..Len(queueSeq), t \in 0..2 :
    /\ component = "queue"
    /\ Len(queueSeq) > 0
    /\ queueSeq' = OrderSuffix(ReplaceItemTier(queueSeq, j, t), pinHead)
    /\ queueReorders' = 1
    /\ UNCHANGED <<pinHead, pinnedHeadId>>
    /\ FramesExceptQueue

(* ---------------------------------------------------------------------------
   Drain component (drain_turns.go and held_back.go)
   --------------------------------------------------------------------------- *)

DrainBegin ==
  /\ component = "drain"
  /\ drainPhase = "idle"
  /\ drainPhase' = "accepted"
  /\ drainRetry' = "none"
  /\ drainStarted' = FALSE
  /\ drainWaitSettled' = FALSE
  /\ drainRegressed' = FALSE
  /\ drainSettlingExpired' = FALSE
  /\ UNCHANGED <<settling, heldBackState, heldBackIssued, heldBackReturned>>
  /\ FramesExceptDrain

DrainSettling ==
  /\ component = "drain"
  /\ drainRetry = "none"
  /\ ~settling
  /\ settling' = TRUE
  /\ drainSettlingExpired' = FALSE
  /\ UNCHANGED <<drainPhase, drainRetry, drainStarted, drainWaitSettled,
                 drainRegressed, heldBackState, heldBackIssued,
                 heldBackReturned>>
  /\ FramesExceptDrain

DrainSettlingExpire ==
  /\ component = "drain"
  /\ settling
  /\ settling' = FALSE \* Observe at the settling limit clears the active entry
  /\ drainSettlingExpired' = TRUE
  /\ UNCHANGED <<drainPhase, drainRetry, drainStarted, drainWaitSettled,
                 drainRegressed, heldBackState, heldBackIssued,
                 heldBackReturned>>
  /\ FramesExceptDrain

DrainObserveWorking ==
  /\ component = "drain"
  /\ drainPhase = "accepted"
  /\ drainRetry = "none" \* working observation only before any wait
  /\ drainPhase' = "working"
  /\ drainStarted' = TRUE
  /\ UNCHANGED <<drainRetry, settling, drainWaitSettled, drainRegressed,
                 drainSettlingExpired, heldBackState, heldBackIssued,
                 heldBackReturned>>
  /\ FramesExceptDrain

DrainObserveWaitingWorking ==
  /\ component = "drain"
  /\ drainPhase = "accepted"
  /\ drainRetry = "waiting"
  /\ drainPhase' = "idle"
  /\ drainRetry' = "none"
  /\ drainStarted' = FALSE \* waiting regression clears the tracked turn
  /\ drainWaitSettled' = FALSE
  /\ drainRegressed' = TRUE
  /\ UNCHANGED <<settling, drainSettlingExpired, heldBackState,
                 heldBackIssued, heldBackReturned>>
  /\ FramesExceptDrain

DrainObserveFinished ==
  /\ component = "drain"
  /\ drainPhase = "working" \* only a started turn can finish
  /\ drainPhase' = "finished"
  /\ UNCHANGED <<drainRetry, settling, drainStarted, drainWaitSettled,
                 drainRegressed, drainSettlingExpired, heldBackState,
                 heldBackIssued, heldBackReturned>>
  /\ FramesExceptDrain

DrainEnd ==
  /\ component = "drain"
  /\ drainPhase \in {"working", "finished"}
  /\ drainPhase' = "idle"
  /\ drainRetry' = "none"
  /\ drainStarted' = FALSE
  /\ drainWaitSettled' = FALSE
  /\ UNCHANGED <<settling, drainRegressed, drainSettlingExpired,
                 heldBackState, heldBackIssued, heldBackReturned>>
  /\ FramesExceptDrain

DrainEndWithoutWait ==
  /\ component = "drain"
  /\ drainPhase = "accepted"
  /\ drainRetry = "none"
  /\ ~settling
  /\ drainPhase' = "idle"
  /\ drainStarted' = FALSE
  /\ drainWaitSettled' = FALSE
  /\ UNCHANGED <<drainRetry, settling, drainRegressed,
                 drainSettlingExpired, heldBackState, heldBackIssued,
                 heldBackReturned>>
  /\ FramesExceptDrain

DrainEndWaiting ==
  /\ component = "drain"
  /\ drainPhase = "accepted"
  /\ drainRetry = "none"
  /\ settling
  /\ drainRetry' = "waiting"
  /\ drainWaitSettled' = TRUE
  /\ settling' = FALSE \* End wait branch clears the active settling entry
  /\ UNCHANGED <<drainPhase, drainStarted, drainRegressed,
                 drainSettlingExpired, heldBackState, heldBackIssued,
                 heldBackReturned>>
  /\ FramesExceptDrain

DrainWaitExpired ==
  /\ component = "drain"
  /\ drainRetry = "waiting"
  /\ drainRetry' = "expired"
  /\ drainPhase' = "idle"
  /\ drainStarted' = FALSE
  /\ drainWaitSettled' = FALSE
  /\ UNCHANGED <<settling, drainRegressed, drainSettlingExpired,
                 heldBackState, heldBackIssued, heldBackReturned>>
  /\ FramesExceptDrain

HeldBackAdd ==
  /\ component = "drain"
  /\ heldBackState = "empty"
  /\ heldBackIssued = 0
  /\ heldBackState' = "staged"
  /\ heldBackIssued' = 1
  /\ UNCHANGED <<drainPhase, drainRetry, settling, drainStarted,
                 drainWaitSettled, drainRegressed, drainSettlingExpired,
                 heldBackReturned>>
  /\ FramesExceptDrain

HeldBackTake ==
  /\ component = "drain"
  /\ heldBackState = "staged"
  /\ heldBackState' = "empty"
  /\ heldBackReturned' = heldBackIssued \* take returns every held item
  /\ UNCHANGED <<drainPhase, drainRetry, settling, drainStarted,
                 drainWaitSettled, drainRegressed, drainSettlingExpired,
                 heldBackIssued>>
  /\ FramesExceptDrain

(* ---------------------------------------------------------------------------
   Parked component (parked_queue.go)
   --------------------------------------------------------------------------- *)

ClassifyParkedSession ==
  /\ component = "parked"
  /\ parkedMode = "classify"
  /\ parkedDone' = TRUE
  /\ parkedSession' = ((sessionStatus \in {"idle", "done"}) /\ ~starting /\ waitingQueued /\ queueSendNow)
  /\ UNCHANGED <<parkedMode, parkedPickKind, parkedIndex, parkedWaitStep, sessionStatus,
                 starting, queueSendNow, waitingQueued, lookGap, maxWait,
                 recheckWait>>
  /\ FramesExceptParked

ComputeRecheckWait ==
  /\ component = "parked"
  /\ parkedMode = "recheck"
  /\ parkedDone' = TRUE
  /\ recheckWait' = RecheckSpec(lookGap, maxWait)
  /\ UNCHANGED <<parkedMode, parkedPickKind, parkedIndex, parkedWaitStep, sessionStatus,
                 starting, queueSendNow, waitingQueued, parkedSession,
                 lookGap, maxWait>>
  /\ FramesExceptParked

SelectParkedIndex ==
  /\ component = "parked"
  /\ parkedMode = "select"
  /\ parkedDone' = TRUE
  /\ parkedIndex' = CASE parkedPickKind = "picked_withdrawn" -> 0
                      [] parkedPickKind = "picked_due" -> 0
                      [] parkedPickKind = "alt_withdrawn" -> 1
                      [] parkedPickKind = "alt_due" -> 1
                      [] parkedPickKind = "held_wait" -> -1
                      [] OTHER -> -1
  /\ parkedWaitStep' = IF parkedPickKind = "held_wait" THEN 1 ELSE 0
  /\ UNCHANGED <<parkedMode, parkedPickKind, sessionStatus, starting, queueSendNow,
                 waitingQueued, parkedSession, lookGap, maxWait, recheckWait>>
  /\ FramesExceptParked

(* ---------------------------------------------------------------------------
   Select component (PickRelayIndex in relay_policy.go)
   --------------------------------------------------------------------------- *)

PickRelay ==
  /\ component = "select"
  /\ ~selectDone
  /\ selectDone' = TRUE
  /\ selectIdx' = SelectIdxOf(selectMode)
  /\ selectWait' = SelectWaitOf(selectMode)
  /\ UNCHANGED <<selectMode>>
  /\ FramesExceptSelect

(* ---------------------------------------------------------------------------
   Delivered component (DeliveredTracker in delivered.go)
   --------------------------------------------------------------------------- *)

RecordDeliveredK1 ==
  /\ component = "delivered"
  /\ deliveredState' = IF deliveredAged THEN "k1" ELSE IF deliveredState \in {"k2", "both"} THEN "both" ELSE "k1"
  /\ deliveredLiveK1' = TRUE
  /\ deliveredLiveK2' = IF deliveredAged THEN FALSE ELSE deliveredLiveK2
  /\ deliveredPruned' = (deliveredPruned \/ (deliveredAged /\ deliveredState /= "none"))
  /\ deliveredAged' = FALSE \* fresh k1 record restarts retention window
  /\ deliveredFresh' = TRUE
  /\ FramesExceptDelivered

RecordDeliveredK2 ==
  /\ component = "delivered"
  /\ deliveredState' = IF deliveredAged THEN "k2" ELSE IF deliveredState \in {"k1", "both"} THEN "both" ELSE "k2"
  /\ deliveredLiveK2' = TRUE
  /\ deliveredLiveK1' = IF deliveredAged THEN FALSE ELSE deliveredLiveK1
  /\ deliveredPruned' = (deliveredPruned \/ (deliveredAged /\ deliveredState /= "none"))
  /\ deliveredAged' = FALSE \* fresh k2 record restarts retention window
  /\ deliveredFresh' = TRUE
  /\ FramesExceptDelivered

AgeDeliveredPastRetention ==
  /\ component = "delivered"
  /\ ~deliveredAged
  /\ deliveredAged' = TRUE
  /\ deliveredFresh' = FALSE
  /\ UNCHANGED <<deliveredState, deliveredPruned, deliveredLiveK1,
                 deliveredLiveK2>>
  /\ FramesExceptDelivered

(* ---------------------------------------------------------------------------
   Timeout component (AdvanceRelayLook, UnconfirmedRestDue, WakePhase)
   --------------------------------------------------------------------------- *)

AdvanceLookQueued ==
  /\ component = "timeout"
  /\ lookPhase = "none"
  /\ lookPhase' = "queued"
  /\ lookElapsed' = 0
  /\ UNCHANGED <<restState, restTicks, restEverTold, restDueWhenReady,
                 wakePhase, wakeEverDelivered>>
  /\ FramesExceptTimeout

LookTick ==
  /\ component = "timeout"
  /\ lookPhase = "queued"
  /\ lookElapsed < 4 \* one 30s step; maxWait = 2m is four steps
  /\ lookElapsed' = lookElapsed + 1
  /\ UNCHANGED <<lookPhase, restState, restTicks, restEverTold,
                 restDueWhenReady, wakePhase, wakeEverDelivered>>
  /\ FramesExceptTimeout

AdvanceLookExpired ==
  /\ component = "timeout"
  /\ lookPhase = "queued"
  /\ lookElapsed >= 4 \* delivery queued wait expires only at the maxWait cap
  /\ lookPhase' = "released"
  /\ UNCHANGED <<lookElapsed, restState, restTicks, restEverTold,
                 restDueWhenReady, wakePhase, wakeEverDelivered>>
  /\ FramesExceptTimeout

RestStart ==
  /\ component = "timeout"
  /\ restState = "none"
  /\ restState' = "resting"
  /\ restTicks' = 0
  /\ UNCHANGED <<lookPhase, lookElapsed, restEverTold, restDueWhenReady,
                 wakePhase, wakeEverDelivered>>
  /\ FramesExceptTimeout

RestTick ==
  /\ component = "timeout"
  /\ restState = "resting"
  /\ restTicks < 3
  /\ restTicks' = restTicks + 1
  /\ UNCHANGED <<lookPhase, lookElapsed, restState, restEverTold,
                 restDueWhenReady, wakePhase, wakeEverDelivered>>
  /\ FramesExceptTimeout

RestDue ==
  /\ component = "timeout"
  /\ restState = "resting"
  /\ restTicks >= 2 \* rest must reach the threshold before telling
  /\ restState' = "told"
  /\ restEverTold' = TRUE
  /\ restDueWhenReady' = (restTicks >= 2)
  /\ UNCHANGED <<lookPhase, lookElapsed, restTicks, wakePhase,
                 wakeEverDelivered>>
  /\ FramesExceptTimeout

RestWorkReset ==
  /\ component = "timeout"
  /\ restState = "resting"
  /\ restTicks > 0
  /\ restTicks' = 0
  /\ UNCHANGED <<lookPhase, lookElapsed, restState, restEverTold,
                 restDueWhenReady, wakePhase, wakeEverDelivered>>
  /\ FramesExceptTimeout

RestWorkResetTold ==
  /\ component = "timeout"
  /\ restState = "told"
  /\ restTicks > 0
  /\ restTicks' = 0
  /\ restState' = "told" \* a told rest is never untold by new work
  /\ UNCHANGED <<lookPhase, lookElapsed, restEverTold, restDueWhenReady,
                 wakePhase, wakeEverDelivered>>
  /\ FramesExceptTimeout

WakeQueue ==
  /\ component = "timeout"
  /\ wakePhase = "none" \* wake queue starts undelivered
  /\ wakePhase' = "queued"
  /\ UNCHANGED <<lookPhase, lookElapsed, restState, restTicks, restEverTold,
                 restDueWhenReady, wakeEverDelivered>>
  /\ FramesExceptTimeout

WakeConfirm ==
  /\ component = "timeout"
  /\ wakePhase = "queued"
  /\ wakePhase' = "pending_confirmation"
  /\ UNCHANGED <<lookPhase, lookElapsed, restState, restTicks, restEverTold,
                 restDueWhenReady, wakeEverDelivered>>
  /\ FramesExceptTimeout

WakeDeliver ==
  /\ component = "timeout"
  /\ wakePhase = "pending_confirmation"
  /\ wakePhase' = "delivered"
  /\ wakeEverDelivered' = TRUE
  /\ UNCHANGED <<lookPhase, lookElapsed, restState, restTicks, restEverTold,
                 restDueWhenReady>>
  /\ FramesExceptTimeout

WakeUnknownDecode ==
  /\ component = "timeout"
  /\ wakePhase = "none" \* unknown token decodes to confirming
  /\ wakePhase' = "pending_confirmation"
  /\ UNCHANGED <<lookPhase, lookElapsed, restState, restTicks, restEverTold,
                 restDueWhenReady, wakeEverDelivered>>
  /\ FramesExceptTimeout

(* ---------------------------------------------------------------------------
   Offline component (OfflineTracker in relay_offline.go)
   --------------------------------------------------------------------------- *)

OfflineRecordLogged ==
  LET next == Min(4, offlineFails + 1)
  IN /\ component = "offline"
     /\ offlineFails < 4
     /\ (offlineLogState = "never" \/ offlineClock = 1)
     /\ offlineFails' = next
     /\ offlineBackoffStep' = OfflineBackoffStep(next) \* logged record backoff
     /\ offlineRemaining' = OfflineBackoffStep(next)
     /\ offlineLogState' = "logged"
     /\ offlineLogCount' = 1
     /\ offlineSuppressed' = 0
     /\ offlineClock' = 0 \* logging starts a fresh log interval
     /\ UNCHANGED <<offlineCleared>>
     /\ FramesExceptOffline

OfflineRecordSuppressed ==
  LET next == Min(4, offlineFails + 1)
  IN /\ component = "offline"
     /\ offlineFails < 4
     /\ offlineLogState /= "never"
     /\ offlineClock = 0
     /\ offlineFails' = next
     /\ offlineBackoffStep' = OfflineBackoffStep(next) \* suppressed record backoff
     /\ offlineRemaining' = OfflineBackoffStep(next)
     /\ offlineLogState' = "suppressed"
     /\ offlineLogCount' = offlineLogCount \* rate limited: no log line
     /\ offlineSuppressed' = Min(2, offlineSuppressed + 1) \* suppressed count
     /\ UNCHANGED <<offlineClock, offlineCleared>>
     /\ FramesExceptOffline

OfflineClockElapse ==
  /\ component = "offline"
  /\ offlineLogState /= "never"
  /\ offlineClock = 0
  /\ offlineClock' = 1
  /\ offlineLogCount' = 0 \* interval ended; next log starts a new period
  /\ UNCHANGED <<offlineFails, offlineBackoffStep, offlineRemaining,
                 offlineLogState, offlineSuppressed, offlineCleared>>
  /\ FramesExceptOffline

OfflineRemainingElapse ==
  /\ component = "offline"
  /\ offlineRemaining > 0
  /\ offlineRemaining' = offlineRemaining - 1
  /\ UNCHANGED <<offlineFails, offlineBackoffStep, offlineLogState,
                 offlineLogCount, offlineSuppressed, offlineClock,
                 offlineCleared>>
  /\ FramesExceptOffline

OfflineClear ==
  /\ component = "offline"
  /\ offlineFails > 0
  /\ offlineFails' = 0
  /\ offlineBackoffStep' = 0
  /\ offlineRemaining' = 0
  /\ offlineLogState' = "never"
  /\ offlineLogCount' = 0 \* clear resets log count
  /\ offlineSuppressed' = 0
  /\ offlineClock' = 0 \* clear resets the log interval clock
  /\ offlineCleared' = TRUE
  /\ FramesExceptOffline

(* Always-enabled stuttering step keeps every terminal state live so the
   deadlock gate only fires on a genuinely stuck transition. *)
Idle == UNCHANGED vars

Next ==
  \/ HoldDefer
  \/ HoldDeferSooner
  \/ HoldTick
  \/ RecipientFree
  \/ HoldRelease
  \/ HoldExpire
  \/ EvaluateHoldGate
  \/ AttemptDispatch
  \/ TimerSchedule
  \/ TimerReschedule
  \/ TimerStopLocked
  \/ TimerFire
  \/ TimerDrain
  \/ TimerClose
  \/ TimerStaleCallback
  \/ QueueInsert
  \/ QueueReorder
  \/ DrainBegin
  \/ DrainSettling
  \/ DrainSettlingExpire
  \/ DrainObserveWorking
  \/ DrainObserveWaitingWorking
  \/ DrainObserveFinished
  \/ DrainEnd
  \/ DrainEndWithoutWait
  \/ DrainEndWaiting
  \/ DrainWaitExpired
  \/ HeldBackAdd
  \/ HeldBackTake
  \/ ClassifyParkedSession
  \/ ComputeRecheckWait
  \/ SelectParkedIndex
  \/ PickRelay
  \/ RecordDeliveredK1
  \/ RecordDeliveredK2
  \/ AgeDeliveredPastRetention
  \/ AdvanceLookQueued
  \/ LookTick
  \/ AdvanceLookExpired
  \/ RestStart
  \/ RestTick
  \/ RestDue
  \/ RestWorkReset
  \/ RestWorkResetTold
  \/ WakeQueue
  \/ WakeConfirm
  \/ WakeDeliver
  \/ WakeUnknownDecode
  \/ OfflineRecordLogged
  \/ OfflineRecordSuppressed
  \/ OfflineClockElapse
  \/ OfflineRemainingElapse
  \/ OfflineClear
  \/ Idle

NormalNext ==
  \/ HoldDefer
  \/ HoldTick
  \/ RecipientFree
  \/ HoldRelease
  \/ HoldExpire
  \/ EvaluateHoldGate
  \/ AttemptDispatch
  \/ TimerSchedule
  \/ TimerFire
  \/ TimerDrain
  \/ TimerStopLocked
  \/ QueueInsert
  \/ QueueReorder
  \/ DrainBegin
  \/ DrainSettling
  \/ DrainSettlingExpire
  \/ DrainObserveWorking
  \/ DrainObserveWaitingWorking
  \/ DrainObserveFinished
  \/ DrainEnd
  \/ DrainEndWithoutWait
  \/ DrainEndWaiting
  \/ DrainWaitExpired
  \/ HeldBackAdd
  \/ HeldBackTake
  \/ ClassifyParkedSession
  \/ ComputeRecheckWait
  \/ SelectParkedIndex
  \/ PickRelay
  \/ RecordDeliveredK1
  \/ RecordDeliveredK2
  \/ AgeDeliveredPastRetention
  \/ AdvanceLookQueued
  \/ LookTick
  \/ AdvanceLookExpired
  \/ RestStart
  \/ RestTick
  \/ RestDue
  \/ RestWorkReset
  \/ WakeQueue
  \/ WakeConfirm
  \/ WakeDeliver
  \/ WakeUnknownDecode
  \/ OfflineRecordLogged
  \/ OfflineClockElapse
  \/ OfflineRemainingElapse
  \/ OfflineClear
  \/ Idle

(* ---------------------------------------------------------------------------
   Safety invariants
   --------------------------------------------------------------------------- *)

TypeOK ==
  /\ component \in Components
  /\ clock \in 0..5
  /\ holdPhase \in {"none", "active", "released", "expired"}
  /\ holdCount \in 0..4
  /\ holdUntil \in 0..5
  /\ holdTo \in {"none", "conv"}
  /\ recipient \in {"working", "starting", "idle", "offline"}
  /\ listed \in BOOLEAN
  /\ releaseRecipientFree \in BOOLEAN
  /\ expiredWhenDue \in BOOLEAN
  /\ stalled \in BOOLEAN
  /\ usageHold \in BOOLEAN
  /\ blocked \in BOOLEAN
  /\ supervision \in BOOLEAN
  /\ continuation \in BOOLEAN
  /\ gated \in BOOLEAN
  /\ evaluated \in BOOLEAN
  /\ dispatched \in BOOLEAN
  /\ dispatchedWhileGated \in BOOLEAN
  /\ timerPhase \in {"idle", "scheduled", "running", "done", "closed"}
  /\ timerReplaced \in BOOLEAN
  /\ timerStaleFired \in BOOLEAN
  /\ timerDrains \in 0..2
  /\ drainInFlight \in BOOLEAN
  /\ everClosed \in BOOLEAN
  /\ staleDrained \in BOOLEAN
  /\ Len(queueSeq) <= 4
  /\ \A i \in 1..Len(queueSeq) : queueSeq[i] \in QueueItemDomain
  /\ \A i \in 1..Len(queueSeq), j \in 1..Len(queueSeq) :
       (i < j) => IdOf(queueSeq[i]) /= IdOf(queueSeq[j])
  /\ pinHead \in BOOLEAN
  /\ pinnedHeadId \in 0..4
  /\ queueReorders \in 0..1
  /\ drainPhase \in {"idle", "accepted", "working", "finished"}
  /\ drainRetry \in {"none", "waiting", "expired"}
  /\ settling \in BOOLEAN
  /\ drainStarted \in BOOLEAN
  /\ drainWaitSettled \in BOOLEAN
  /\ drainRegressed \in BOOLEAN
  /\ drainSettlingExpired \in BOOLEAN
  /\ heldBackState \in {"empty", "staged"}
  /\ heldBackIssued \in 0..1
  /\ heldBackReturned \in 0..1
  /\ parkedMode \in {"none", "classify", "recheck", "select"}
  /\ parkedPickKind \in ({"none"} \cup ParkedPickKinds)
  /\ parkedIndex \in {-1, 0, 1}
  /\ parkedWaitStep \in 0..1
  /\ parkedDone \in BOOLEAN
  /\ sessionStatus \in {"idle", "done", "working"}
  /\ starting \in BOOLEAN
  /\ queueSendNow \in BOOLEAN
  /\ waitingQueued \in BOOLEAN
  /\ parkedSession \in BOOLEAN
  /\ lookGap \in 0..3
  /\ maxWait \in 0..5
  /\ recheckWait \in 0..3
  /\ selectMode \in SelectModes
  /\ selectDone \in BOOLEAN
  /\ selectIdx \in {-1, 0, 1}
  /\ selectWait \in 0..1
  /\ deliveredState \in {"none", "k1", "k2", "both"}
  /\ deliveredAged \in BOOLEAN
  /\ deliveredPruned \in BOOLEAN
  /\ deliveredLiveK1 \in BOOLEAN
  /\ deliveredLiveK2 \in BOOLEAN
  /\ deliveredFresh \in BOOLEAN
  /\ lookPhase \in {"none", "queued", "released"}
  /\ lookElapsed \in 0..4
  /\ restState \in {"none", "resting", "told"}
  /\ restTicks \in 0..3
  /\ restEverTold \in BOOLEAN
  /\ restDueWhenReady \in BOOLEAN
  /\ wakePhase \in {"none", "queued", "pending_confirmation", "delivered"}
  /\ wakeEverDelivered \in BOOLEAN
  /\ offlineFails \in 0..4
  /\ offlineBackoffStep \in 0..3
  /\ offlineRemaining \in 0..3
  /\ offlineLogState \in {"never", "logged", "suppressed"}
  /\ offlineLogCount \in 0..2
  /\ offlineSuppressed \in 0..2
  /\ offlineClock \in 0..1
  /\ offlineCleared \in BOOLEAN

HoldSafe ==
  (component /= "hold") \/
  /\ (holdPhase = "none" => (holdCount = 0 /\ holdUntil = 0 /\ holdTo = "none"))
  /\ (holdPhase = "active" => (holdCount >= 1 /\ holdUntil > 0))
  /\ (holdPhase \in {"released", "expired"} =>
        (holdCount >= 1 /\ holdUntil = 0 /\ holdTo = "none"))
  /\ (holdPhase = "released" => releaseRecipientFree)
  /\ (holdPhase = "expired" => expiredWhenDue)

GateSafe ==
  (component /= "gate") \/
  /\ (evaluated => (gated = ((supervision /\ (stalled \/ usageHold)) \/ (continuation /\ blocked))))
  /\ (dispatched => evaluated)
  /\ ~dispatchedWhileGated

TimerSafe ==
  (component /= "timer") \/
  /\ (everClosed => timerPhase = "closed")
  /\ ~staleDrained

QueueSafe ==
  (component /= "queue") \/
  /\ QueueSortedFrom(queueSeq, QueueSortStart)
  /\ (queueReorders = 0 => QueueFifoFrom(queueSeq, QueueSortStart))
  /\ (pinnedHeadId > 0 => IdOf(queueSeq[1]) = pinnedHeadId)

DrainSafe ==
  (component /= "drain") \/
  /\ (drainPhase = "finished" => drainStarted)
  /\ (drainStarted => drainPhase \in {"working", "finished"})
  /\ (drainRetry = "waiting" =>
        (drainPhase = "accepted" /\ drainWaitSettled /\ ~drainStarted /\ ~settling))
  /\ (drainWaitSettled => drainRetry = "waiting")
  /\ (drainRetry = "expired" =>
        (drainPhase = "idle" /\ ~drainStarted /\ ~drainWaitSettled))
  /\ (drainRegressed =>
        (drainPhase = "idle" /\ drainRetry = "none" /\ ~drainStarted /\ ~drainWaitSettled))
  /\ (drainSettlingExpired => ~settling)
  /\ (heldBackIssued = heldBackReturned +
        (IF heldBackState = "staged" THEN 1 ELSE 0))

ParkedSafe ==
  (component /= "parked") \/
  /\ ((parkedDone /\ parkedMode = "classify") =>
        (parkedSession = ((sessionStatus \in {"idle", "done"}) /\ ~starting /\ waitingQueued /\ queueSendNow)))
  /\ ((parkedDone /\ parkedMode = "recheck") => recheckWait = RecheckSpec(lookGap, maxWait))
  /\ ((parkedDone /\ parkedMode = "select") =>
        (parkedIndex = ParkedExpectedIndex(parkedPickKind) /\
         parkedWaitStep = ParkedExpectedWait(parkedPickKind)))

SelectSafe ==
  (component /= "select") \/
  (selectDone => (selectIdx = SelectIdxOf(selectMode) /\ selectWait = SelectWaitOf(selectMode)))

DeliveredSafe ==
  (component /= "delivered") \/
  /\ (deliveredState = "none" => (~deliveredLiveK1 /\ ~deliveredLiveK2))
  /\ (deliveredState = "k1" => (deliveredLiveK1 /\ ~deliveredLiveK2))
  /\ (deliveredState = "k2" => (~deliveredLiveK1 /\ deliveredLiveK2))
  /\ (deliveredState = "both" => (deliveredLiveK1 /\ deliveredLiveK2))
  /\ (deliveredFresh => ~deliveredAged)

TimeoutSafe ==
  (component /= "timeout") \/
  /\ (lookPhase = "released" => lookElapsed >= 4)
  /\ (restEverTold => restDueWhenReady)
  /\ (restEverTold => restState = "told")
  /\ (wakeEverDelivered => wakePhase = "delivered")

OfflineSafe ==
  (component /= "offline") \/
  /\ (offlineFails = 0 => (offlineBackoffStep = 0 /\ offlineRemaining = 0 /\
        offlineLogState = "never" /\ offlineLogCount = 0 /\ offlineSuppressed = 0 /\
        offlineClock = 0))
  /\ (offlineFails > 0 => offlineBackoffStep = OfflineBackoffStep(offlineFails))
  /\ offlineRemaining <= offlineBackoffStep
  /\ offlineLogCount <= 1
  /\ (offlineLogState = "never" => (offlineLogCount = 0 /\ offlineSuppressed = 0))
  /\ (offlineLogState = "logged" => offlineSuppressed = 0)
  /\ (offlineLogState = "suppressed" => offlineSuppressed >= 1)
  /\ (offlineClock = 0 /\ offlineLogState /= "never" => offlineLogCount = 1)
  /\ (offlineClock = 1 => offlineLogCount = 0)

AllSafe ==
  /\ TypeOK
  /\ HoldSafe
  /\ GateSafe
  /\ TimerSafe
  /\ QueueSafe
  /\ DrainSafe
  /\ ParkedSafe
  /\ SelectSafe
  /\ DeliveredSafe
  /\ TimeoutSafe
  /\ OfflineSafe

(* ---------------------------------------------------------------------------
   BFS-minimal reachability probes (negated targets)
   --------------------------------------------------------------------------- *)

ProbeHoldDeferred == ~(
  /\ component = "hold"
  /\ clock = 0
  /\ holdPhase = "active"
  /\ holdCount = 1
  /\ holdUntil = 1
  /\ holdTo = "none"
  /\ recipient = "idle"
  /\ listed = FALSE
  /\ releaseRecipientFree = FALSE
  /\ expiredWhenDue = FALSE)

ProbeHoldRelease == ~(
  /\ component = "hold"
  /\ clock = 0
  /\ holdPhase = "released"
  /\ holdCount = 1
  /\ holdUntil = 0
  /\ holdTo = "none"
  /\ releaseRecipientFree = TRUE
  /\ expiredWhenDue = FALSE)

ProbeHoldExpired == ~(
  /\ component = "hold"
  /\ clock = 1
  /\ holdPhase = "expired"
  /\ holdCount = 1
  /\ holdUntil = 0
  /\ holdTo = "none"
  /\ expiredWhenDue = TRUE)

ProbeHoldSoonerRetry == ~(
  /\ component = "hold"
  /\ clock = 0
  /\ holdPhase = "active"
  /\ holdCount = 2
  /\ holdUntil = 1
  /\ holdTo = "none"
  /\ expiredWhenDue = FALSE)

ProbeGateStalled == ~(
  /\ component = "gate"
  /\ stalled = TRUE
  /\ supervision = TRUE
  /\ usageHold = FALSE
  /\ blocked = FALSE
  /\ continuation = FALSE
  /\ gated = TRUE
  /\ evaluated = TRUE)

ProbeGateUsageLimit == ~(
  /\ component = "gate"
  /\ usageHold = TRUE
  /\ supervision = TRUE
  /\ stalled = FALSE
  /\ blocked = FALSE
  /\ continuation = FALSE
  /\ gated = TRUE
  /\ evaluated = TRUE)

ProbeGateBlockedContinuation == ~(
  /\ component = "gate"
  /\ blocked = TRUE
  /\ continuation = TRUE
  /\ supervision = FALSE
  /\ stalled = FALSE
  /\ usageHold = FALSE
  /\ gated = TRUE
  /\ evaluated = TRUE)

ProbeGateUngatedDispatch == ~(
  /\ component = "gate"
  /\ supervision = TRUE
  /\ stalled = FALSE
  /\ usageHold = FALSE
  /\ blocked = FALSE
  /\ continuation = FALSE
  /\ gated = FALSE
  /\ evaluated = TRUE
  /\ dispatched = TRUE
  /\ dispatchedWhileGated = FALSE)

ProbeTimerDrained == ~(
  /\ component = "timer"
  /\ timerPhase = "done"
  /\ timerDrains = 1
  /\ drainInFlight = FALSE
  /\ timerReplaced = FALSE
  /\ timerStaleFired = FALSE
  /\ everClosed = FALSE
  /\ staleDrained = FALSE)

ProbeTimerStaleIgnored == ~(
  /\ component = "timer"
  /\ timerPhase = "scheduled"
  /\ timerReplaced = TRUE
  /\ timerStaleFired = TRUE
  /\ timerDrains = 0
  /\ drainInFlight = FALSE
  /\ everClosed = FALSE
  /\ staleDrained = FALSE)

ProbeTimerClosed == ~(
  /\ component = "timer"
  /\ timerPhase = "closed"
  /\ everClosed = TRUE
  /\ timerDrains = 0
  /\ drainInFlight = FALSE)

ProbeQueueTierOrder == ~(
  /\ component = "queue"
  /\ queueSeq = <<20, 11>>
  /\ pinHead = FALSE
  /\ pinnedHeadId = 0
  /\ queueReorders = 0)

ProbeQueuePinnedHead == ~(
  /\ component = "queue"
  /\ queueSeq = <<11, 20>>
  /\ pinHead = TRUE
  /\ pinnedHeadId = 1
  /\ queueReorders = 0)

ProbeQueueReorder == ~(
  /\ component = "queue"
  /\ queueSeq = <<12, 22>>
  /\ pinHead = FALSE
  /\ pinnedHeadId = 0
  /\ queueReorders = 1)

ProbeDrainFinished == ~(
  /\ component = "drain"
  /\ drainPhase = "finished"
  /\ drainRetry = "none"
  /\ settling = FALSE
  /\ drainStarted = TRUE
  /\ drainWaitSettled = FALSE
  /\ drainRegressed = FALSE
  /\ drainSettlingExpired = FALSE)

ProbeDrainWaitExpired == ~(
  /\ component = "drain"
  /\ drainPhase = "idle"
  /\ drainRetry = "expired"
  /\ settling = FALSE
  /\ drainStarted = FALSE
  /\ drainWaitSettled = FALSE
  /\ drainRegressed = FALSE
  /\ drainSettlingExpired = FALSE)

ProbeDrainWaitingWorkingRegressed == ~(
  /\ component = "drain"
  /\ drainPhase = "idle"
  /\ drainRetry = "none"
  /\ settling = FALSE
  /\ drainStarted = FALSE
  /\ drainWaitSettled = FALSE
  /\ drainRegressed = TRUE
  /\ drainSettlingExpired = FALSE)

ProbeDrainSettlingExpired == ~(
  /\ component = "drain"
  /\ drainPhase = "accepted"
  /\ drainRetry = "none"
  /\ settling = FALSE
  /\ drainStarted = FALSE
  /\ drainWaitSettled = FALSE
  /\ drainRegressed = FALSE
  /\ drainSettlingExpired = TRUE)

ProbeHeldBackTaken == ~(
  /\ component = "drain"
  /\ heldBackState = "empty"
  /\ heldBackIssued = 1
  /\ heldBackReturned = 1
  /\ drainPhase = "idle"
  /\ drainRetry = "none")

ProbeParkedClassified == ~(
  /\ component = "parked"
  /\ parkedMode = "classify"
  /\ sessionStatus = "idle"
  /\ starting = FALSE
  /\ queueSendNow = TRUE
  /\ waitingQueued = TRUE
  /\ parkedSession = TRUE)

ProbeParkedHeldWait == ~(
  /\ component = "parked"
  /\ parkedMode = "select"
  /\ parkedPickKind = "held_wait"
  /\ parkedIndex = -1
  /\ parkedWaitStep = 1)

ProbeParkedRecheckCap == ~(
  /\ component = "parked"
  /\ parkedMode = "recheck"
  /\ lookGap = 1
  /\ maxWait = 1
  /\ recheckWait = 1)

ProbeSelectAnswerWins == ~(
  /\ component = "select"
  /\ selectMode = "answer_over_report"
  /\ selectDone = TRUE
  /\ selectIdx = 1
  /\ selectWait = 0)

ProbeSelectHeldWait == ~(
  /\ component = "select"
  /\ selectMode = "held_wait"
  /\ selectDone = TRUE
  /\ selectIdx = -1
  /\ selectWait = 1)

ProbeDeliveredBoth == ~(
  /\ component = "delivered"
  /\ deliveredState = "both"
  /\ deliveredLiveK1 = TRUE
  /\ deliveredLiveK2 = TRUE
  /\ deliveredAged = FALSE
  /\ deliveredPruned = FALSE
  /\ deliveredFresh = TRUE)

ProbeDeliveredPruned == ~(
  /\ component = "delivered"
  /\ deliveredState = "k2"
  /\ deliveredAged = FALSE
  /\ deliveredPruned = TRUE
  /\ deliveredLiveK1 = FALSE
  /\ deliveredLiveK2 = TRUE
  /\ deliveredFresh = TRUE)

ProbeDeliveredPostPruneSecondKey == ~(
  /\ component = "delivered"
  /\ deliveredState = "both"
  /\ deliveredAged = FALSE
  /\ deliveredPruned = TRUE
  /\ deliveredLiveK1 = TRUE
  /\ deliveredLiveK2 = TRUE
  /\ deliveredFresh = TRUE)

ProbeLookReleased == ~(
  /\ component = "timeout"
  /\ lookPhase = "released"
  /\ lookElapsed = 4
  /\ restState = "none"
  /\ wakePhase = "none")

ProbeRestTold == ~(
  /\ component = "timeout"
  /\ restState = "told"
  /\ restTicks = 2
  /\ restEverTold = TRUE
  /\ restDueWhenReady = TRUE
  /\ lookPhase = "none"
  /\ wakePhase = "none")

ProbeWakeDelivered == ~(
  /\ component = "timeout"
  /\ wakePhase = "delivered"
  /\ wakeEverDelivered = TRUE
  /\ lookPhase = "none"
  /\ restState = "none")

ProbeOfflineBackoffCapped == ~(
  /\ component = "offline"
  /\ offlineFails = 4
  /\ offlineBackoffStep = 3
  /\ offlineRemaining = 3
  /\ offlineLogState = "logged"
  /\ offlineLogCount = 1
  /\ offlineSuppressed = 0
  /\ offlineClock = 0)

ProbeOfflineSuppressed == ~(
  /\ component = "offline"
  /\ offlineFails = 2
  /\ offlineBackoffStep = 2
  /\ offlineRemaining = 2
  /\ offlineLogState = "suppressed"
  /\ offlineLogCount = 1
  /\ offlineSuppressed = 1
  /\ offlineClock = 0)

ProbeOfflineCleared == ~(
  /\ component = "offline"
  /\ offlineFails = 0
  /\ offlineBackoffStep = 0
  /\ offlineRemaining = 0
  /\ offlineLogState = "never"
  /\ offlineLogCount = 0
  /\ offlineSuppressed = 0
  /\ offlineClock = 0
  /\ offlineCleared = TRUE)

=============================================================================
