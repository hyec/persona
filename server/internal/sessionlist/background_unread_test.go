package sessionlist

import (
	"net/url"
	"testing"
)

func TestBackgroundUnreadBindsCursorAndDeltas(t *testing.T) {
	var index Index
	for _, raw := range []string{"background_unread=maybe", "background_unread=0&background_unread=1"} {
		v, _ := url.ParseQuery(raw)
		if _, err := Parse(v); err == nil || !Enabled(v) {
			t.Fatalf("accepted %s", raw)
		}
	}
	a := Item{ID: "a", State: "unread", Full: "a"}
	b := Item{ID: "b", State: "unread", Full: "b"}
	c := Item{ID: "c", State: "unread", Full: "c", Fold: &Fold{BackgroundUnread: true}}
	index.Replace("machine", []Item{a, b, c})
	o := Options{Limit: 1, BackgroundUnread: "0"}
	first, err := index.Query(o)
	if err != nil || first.Total != 2 || first.NextCursor == "" {
		t.Fatalf("first %+v: %v", first, err)
	}
	if _, err = index.Query(Options{Cursor: first.NextCursor, BackgroundUnread: "1"}); err == nil {
		t.Fatal("cursor crossed filters")
	}
	o.Since, o.Limit = first.Revision, 10
	a.Fold, c.Fold = c.Fold, nil
	index.Replace("machine", []Item{a, b, c})
	page, err := index.Query(o)
	if err != nil || len(page.Added) != 1 || page.Added[0] != "c" || len(page.Remove) != 1 || page.Remove[0] != "a" {
		t.Fatalf("delta %+v: %v", page, err)
	}
}
