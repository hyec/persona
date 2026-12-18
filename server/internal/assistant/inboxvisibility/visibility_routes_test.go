package inboxvisibility

import (
	"context"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/i18n"
)

func TestPartitionVisibleTargetsAndExtensionRuleVisible(t *testing.T) {
	kept, hidden, err := PartitionVisibleTargets([]string{"v1", "h1", "h1", "v2"}, func(s string) string { return s },
		func(id string) (bool, error) { return id != "h1", nil })
	if err != nil || len(kept) != 2 || kept[0] != "v1" || kept[1] != "v2" || len(hidden) != 1 || hidden[0] != "h1" {
		t.Fatalf("PartitionVisibleTargets = (%v, %v, %v)", kept, hidden, err)
	}

	visCfg := &assistantwire.InboxVisibilityConfig{Sources: []string{"lark"}}
	ctx := WithBulkVisibility(context.Background(), visCfg, map[string]bool{"lark": true})
	gotCfg, gotAllowed, ok := BulkVisibility(ctx)
	if !ok || gotCfg != visCfg || !gotAllowed["lark"] {
		t.Fatalf("BulkVisibility = (%v, %v, %v)", gotCfg, gotAllowed, ok)
	}

	type skip struct{ id string }
	skips := []skip{{id: "missing-2"}, {id: "stale-3"}, {id: "hidden-1"}, {id: "hidden-4"}}
	OrderSkips(skips, func(s skip) string { return s.id }, map[string]int{
		"hidden-1": 0, "missing-2": 1, "stale-3": 2, "hidden-4": 3,
	})
	wantOrder := []string{"hidden-1", "missing-2", "stale-3", "hidden-4"}
	for i, w := range wantOrder {
		if skips[i].id != w {
			t.Fatalf("OrderSkips[%d] = %q, want %q (all=%v)", i, skips[i].id, w, skips)
		}
	}

	boundCfg := &assistantwire.InboxVisibilityConfig{
		Sources:     []string{"lark", "extconn"},
		Chats:       []string{"chat-hidden"},
		DirectChats: true,
	}
	allowed := map[string]bool{"lark": true, "mail": true}
	isPubGroup := func(src, id string) bool { return src == "lark" && id == "chat-public" }
	if ExtensionRuleVisible("lark", "sender", "ou_1", boundCfg, allowed, isPubGroup) {
		t.Fatal("cross-chat sender rule must be hidden while visibility boundary applies")
	}
	if ExtensionRuleVisible("lark", "repo", "org/repo", boundCfg, allowed, isPubGroup) {
		t.Fatal("cross-chat repo rule must be hidden while visibility boundary applies")
	}
	if ExtensionRuleVisible("lark", "chat", "chat-hidden", boundCfg, allowed, isPubGroup) {
		t.Fatal("explicitly hidden chat rule must be hidden")
	}
	if ExtensionRuleVisible("lark", "chat", "dm-unknown", boundCfg, allowed, isPubGroup) {
		t.Fatal("unknown chat under DirectChats=true must fail closed")
	}
	if ExtensionRuleVisible("extconn", "chat", "extchat", boundCfg, allowed, isPubGroup) {
		t.Fatal("undeclared connector rule must be hidden")
	}
	if !ExtensionRuleVisible("lark", "chat", "chat-public", boundCfg, allowed, isPubGroup) {
		t.Fatal("visible group chat rule should be visible")
	}
	if !ExtensionRuleVisible("mail", "sender", "a@example.com", boundCfg, allowed, isPubGroup) {
		t.Fatal("unbounded source sender rule should stay visible")
	}
	if !ExtensionRuleVisible("github", "repo", "org/repo", boundCfg, allowed, isPubGroup) {
		t.Fatal("unbounded empty source repo rule must not be over-filtered")
	}
	const key = "inbox-errors.extension_rule_forbidden"
	en := i18n.Localize(errExtensionRuleForbidden, i18n.En)
	zh := i18n.Localize(errExtensionRuleForbidden, i18n.ZhHans)
	ja := i18n.Localize(errExtensionRuleForbidden, i18n.Ja)
	if en == "" || en != i18n.T(i18n.En, key) || zh == "" || zh != i18n.T(i18n.ZhHans, key) || zh == en || ja == "" || ja != i18n.T(i18n.Ja, key) || ja == en {
		t.Fatalf("rule_forbidden translations invalid: en=%q zh=%q ja=%q", en, zh, ja)
	}
}

func TestCollectVisibleDoneAndTimesSignalTruncation(t *testing.T) {
	origMax := VisibleDoneMaxPages
	VisibleDoneMaxPages = 3
	t.Cleanup(func() { VisibleDoneMaxPages = origMax })

	baseTime := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	type row struct {
		id      string
		at      time.Time
		visible bool
	}
	var pages int
	fetchFull := func(before time.Time, beforeID string, fetchLimit int) ([]row, time.Time, string, int, error) {
		pages++
		out := make([]row, fetchLimit)
		for i := range out {
			ts := baseTime.Add(-time.Duration(pages*1000+i) * time.Second)
			out[i] = row{id: "row", at: ts, visible: pages == 1 && i == 0}
		}
		last := out[len(out)-1]
		return out, last.at, last.id, len(out), nil
	}
	kept, _, _, hasNext, truncated, err := CollectVisibleDone(5, time.Time{}, "", fetchFull,
		func(r *row) bool { return r.visible },
		func(r *row) (time.Time, string) { return r.at, r.id })
	if err != nil || len(kept) != 1 || hasNext || !truncated || pages != 3 {
		t.Fatalf("CollectVisibleDone truncated = (len=%d, hasNext=%v, truncated=%v, pages=%d, err=%v), want (1, false, true, 3, nil)",
			len(kept), hasNext, truncated, pages, err)
	}

	pages = 0
	times, daysTrunc, err := CollectVisibleDoneTimes(fetchFull,
		func(r *row) bool { return r.visible },
		func(r *row) *time.Time { return &r.at })
	if err != nil || len(times) != 1 || !daysTrunc || pages != 3 {
		t.Fatalf("CollectVisibleDoneTimes truncated = (len=%d, truncated=%v, pages=%d, err=%v), want (1, true, 3, nil)",
			len(times), daysTrunc, pages, err)
	}

	fetchShort := func(before time.Time, beforeID string, fetchLimit int) ([]row, time.Time, string, int, error) {
		r := row{id: "only", at: baseTime, visible: true}
		return []row{r}, r.at, r.id, 1, nil
	}
	kept2, _, _, hasNext2, truncated2, err := CollectVisibleDone(5, time.Time{}, "", fetchShort,
		func(r *row) bool { return r.visible },
		func(r *row) (time.Time, string) { return r.at, r.id })
	if err != nil || len(kept2) != 1 || hasNext2 || truncated2 {
		t.Fatalf("CollectVisibleDone short = (len=%d, hasNext=%v, truncated=%v, err=%v), want (1, false, false, nil)",
			len(kept2), hasNext2, truncated2, err)
	}
}

func TestVisibleGroupChatsLinearLookup(t *testing.T) {
	type item struct {
		src, chat string
		excluded  bool
	}
	items := map[string]item{
		"a": {src: "lark", chat: " pub-group ", excluded: false},
		"b": {src: "lark", chat: "mixed-1", excluded: false},
		"c": {src: "lark", chat: "mixed-1", excluded: true},
		"d": {src: "lark", chat: "dm-only", excluded: true},
	}
	vis := VisibleGroupChats(items,
		func(it item) (string, string, bool) { return it.src, it.chat, true },
		func(it item) bool { return it.excluded })
	if !vis("lark", "pub-group") {
		t.Fatal("visible group chat should be allowed")
	}
	if vis("lark", "mixed-1") || vis("lark", "dm-only") || vis("lark", "unknown") {
		t.Fatal("excluded, mixed, and unknown chats must be rejected")
	}
}
