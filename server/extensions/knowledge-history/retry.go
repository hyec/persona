package kbhistory

import (
	"slices"
	"strings"
	"time"

	"github.com/nwverse/persona/sdk/go/history"
)

const (
	historyStallLimit = 6
	historyRetryLimit = 256
)

// scheduleRetry accounts for one deferred answer at the same checkpoint. A first or missing
// estimate proves nothing. After a source restart the estimate can jump far above the old low,
// so compare only adjacent observations. A decrease releases the chat for its next paced turn.
// Every answer consumes one of 256 attempts, even a decrease. Thus a sawtooth cannot run forever.
// Only a committed page or release from hard deferral starts a fresh budget.
func scheduleRetry(st *history.HistoryState, remaining int64, now time.Time) bool {
	st.Retries++
	st.RetryAt = time.Time{}
	if remaining > 0 && remaining < st.RetryLast {
		st.Stalls = 0
	} else {
		st.Stalls++
	}
	st.RetryLast = remaining
	if st.Stalls >= historyStallLimit || st.Retries >= historyRetryLimit {
		return false
	}
	if st.Stalls > 0 {
		delay := min(5*time.Minute<<(st.Stalls-1), time.Hour)
		st.RetryAt = now.Add(delay).UTC()
	}
	return true
}

func clearRetry(st *history.HistoryState) {
	st.Retries, st.RetryLast, st.Stalls, st.RetryAt = 0, 0, 0, time.Time{}
}

// nextHistoryWork scans one rotation, returning the earliest deadline only if nobody is ready.
// Deadlines are loaded from the chat checkpoints, never from the best-effort status mirror.
// A chat last says runs last (kb.history run_last) is picked only when no other chat is ready, so the
// rest are read first; while other chats only wait out a retry, a ready last chat runs rather than idling.
func nextHistoryWork(work []historyWork, start int, now time.Time, last func(historyWork) bool) (int, time.Duration) {
	var earliest time.Time
	lateReady := -1
	for offset := range work {
		i := (start + offset) % len(work)
		at := work[i].retryAt
		if !at.After(now) {
			if last != nil && last(work[i]) {
				if lateReady < 0 {
					lateReady = i
				}
				continue
			}
			return i, 0
		}
		if earliest.IsZero() || at.Before(earliest) {
			earliest = at
		}
	}
	if lateReady >= 0 {
		return lateReady, 0
	}
	return start, earliest.Sub(now)
}

// normalizeRunLast is kb.history run_last as the driver keeps it: trimmed, without empty or repeated entries.
func normalizeRunLast(list []string) []string {
	var out []string
	for _, id := range list {
		if id = strings.TrimSpace(id); id != "" && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// runsLast says whether a normalized run_last list names w's chat: its whole id, or the id after exactly one
// source prefix segment ("<prefix>-<id>", the prefix without a dash). A longer id that merely ends in "-<id>"
// (another account's "<prefix>-<account>-<id>", or a different id) does not match.
func runsLast(list []string, w historyWork) bool {
	for _, id := range list {
		if w.chat.ID == id {
			return true
		}
		if prefix, rest, ok := strings.Cut(w.chat.ID, "-"); ok && prefix != "" && rest == id {
			return true
		}
	}
	return false
}

// lastFilter is the run_last predicate of the source's current configuration, nil when it lists nothing.
func (d *historyDriver) lastFilter() func(historyWork) bool {
	list := d.runLast
	if len(list) == 0 {
		return nil
	}
	return func(w historyWork) bool { return runsLast(list, w) }
}

// otherReady says whether a chat run_last does not name is ready now: a run_last chat's turn yields to it.
func otherReady(work []historyWork, now time.Time, last func(historyWork) bool) bool {
	return last != nil && slices.ContainsFunc(work, func(w historyWork) bool { return !last(w) && !w.retryAt.After(now) })
}

// Ordinary gaps retain the entire checkpoint, including buffered context. The
// first resumed page must pass answered before the filter can emit any messages.
// Only an explicit exclusion invalidates the checkpoint. An empty, non-nil filter
// bypasses cached anchors and forces a fresh backward read under the selection.
func releaseDeferred(st *history.HistoryState) {
	if st.DeferredReason == "visibility_excluded" {
		st.Cursor, st.Positions, st.Filter = "", nil, &history.AnchorFilterState{}
	}
	st.State, st.LastError = history.HistoryRunning, ""
	st.DeferredReason, st.DeferredFill = "", ""
	clearRetry(st)
}
