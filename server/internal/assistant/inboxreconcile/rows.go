package inboxreconcile

import (
	"context"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
)

type rowWriter interface {
	PutInboxItem(context.Context, string, []byte, time.Time, *time.Time) error
}

type receiptWriter interface {
	SaveExternalInboxItems(context.Context, []db.InboxRow, []assistantwire.ExternalInboxEvent, time.Time) error
}

// inboxBatchStore is an inboxStore that writes many items in one round trip (the database's PutInboxItems).
type inboxBatchStore interface {
	PutInboxItems(ctx context.Context, rows []db.InboxRow) error
}

type conversationInboxStore interface {
	PutConversationInboxItems(ctx context.Context, machine, session string, rows []db.InboxRow) error
}

// PutRows writes rows in one go when the store can (a round's hundreds are one round trip, not hundreds); when
// that fails, or the store can't, each row is written on its own so one that fails does not keep the others out. It
// returns the ids that were not written anywhere.
func PutRows(ctx context.Context, st rowWriter, routing receiptWriter, source [2]string, post bool, logf func(string, ...any), rollback []db.InboxRow, rows []db.InboxRow, events map[string][]assistantwire.ExternalInboxEvent, now time.Time) map[string]bool {
	if post {
		if guarded, ok := st.(conversationInboxStore); ok {
			if err := guarded.PutConversationInboxItems(ctx, source[0], source[1], rows); err != nil {
				logf("inbox: save assistant post: %v", err)
				failed := make(map[string]bool, len(rows))
				for _, row := range rows {
					failed[row.ID] = true
				}
				return failed // never retry a rejected post through the unguarded writer
			}
			return nil
		}
	}
	if rollback != nil {
		// A manual merge is a single transaction. Never downgrade a rejected batch
		// to independent writes. Single-row test/legacy stores need compensation.
		if bs, ok := st.(inboxBatchStore); ok {
			if err := bs.PutInboxItems(ctx, rows); err != nil {
				logf("inbox: save merge: %v", err)
				return rejected(rows)
			}
			return nil
		}
		for i, r := range rows {
			if err := st.PutInboxItem(ctx, r.ID, r.Data, r.UpdatedAt, r.DoneAt); err != nil {
				logf("inbox: merge %s: %v", r.ID, err)
				for _, prev := range rollback[:i] {
					if err := st.PutInboxItem(context.WithoutCancel(ctx), prev.ID, prev.Data, prev.UpdatedAt, prev.DoneAt); err != nil {
						logf("inbox: restore %s: %v", prev.ID, err)
					}
				}
				return rejected(rows)
			}
		}
		return nil
	}
	if len(events) != 0 {
		if routing != nil {
			var all []assistantwire.ExternalInboxEvent
			for _, row := range rows {
				all = append(all, events[row.ID]...)
			}
			if err := routing.SaveExternalInboxItems(ctx, rows, all, now); err == nil {
				return nil
			} else {
				logf("inbox: persist external routing receipts: %v (one by one)", err)
			}
			failed := map[string]bool{}
			for _, row := range rows {
				if err := routing.SaveExternalInboxItems(ctx, []db.InboxRow{row}, events[row.ID], now); err != nil {
					logf("inbox: save %s with source receipts: %v", row.ID, err)
					failed[row.ID] = true
				}
			}
			return failed
		}
	}
	if bs, ok := st.(inboxBatchStore); ok && len(rows) > 1 {
		err := bs.PutInboxItems(ctx, rows)
		if err == nil {
			return nil
		}
		logf("inbox: save %d items at once: %v (one by one)", len(rows), err)
	}
	var failed map[string]bool
	for _, r := range rows {
		if err := st.PutInboxItem(ctx, r.ID, r.Data, r.UpdatedAt, r.DoneAt); err != nil {
			logf("inbox: save %s: %v", r.ID, err)
			if failed == nil {
				failed = map[string]bool{}
			}
			failed[r.ID] = true
		}
	}
	return failed
}

func rejected(rows []db.InboxRow) map[string]bool {
	failed := map[string]bool{}
	for _, r := range rows {
		failed[r.ID] = true
	}
	return failed
}
