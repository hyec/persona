package uiplacementscatalog

import (
	"slices"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
)

func findReleasedBucket(
	t *testing.T,
	buckets []assistantwire.UIPlacementResolvedBucket,
	scope assistantwire.UIPlacementScope,
	region assistantwire.UIPlacementRegionID,
) assistantwire.UIPlacementResolvedBucket {
	t.Helper()
	for _, b := range buckets {
		if b.Scope == scope && b.RegionID == region && b.Mount == "" {
			return b
		}
	}
	t.Fatalf("missing released bucket scope=%s region=%s", scope, region)
	return assistantwire.UIPlacementResolvedBucket{}
}

func entryIDs(entries []assistantwire.UIPlacementResolvedEntry) []assistantwire.UIPlacementID {
	out := make([]assistantwire.UIPlacementID, len(entries))
	for i, e := range entries {
		out[i] = e.ID
	}
	return out
}

func entryVisMap(entries []assistantwire.UIPlacementResolvedEntry) map[assistantwire.UIPlacementID]assistantwire.UIPlacementVisibility {
	out := make(map[assistantwire.UIPlacementID]assistantwire.UIPlacementVisibility, len(entries))
	for _, e := range entries {
		out[e.ID] = e.Visibility
	}
	return out
}

func TestReleasedAuditWebSixCorrections(t *testing.T) {
	web := ReleasedForHost(assistantwire.UIPlacementHostWeb)

	for _, scope := range []assistantwire.UIPlacementScope{"web:compact", "web:regular"} {
		// 1. core/files.preview-toolbar: publish-review pinned; preview-reload & preview-history hidden.
		preview := findReleasedBucket(t, web, scope, "core/files.preview-toolbar")
		vis := entryVisMap(preview.Entries)
		if vis["core/files.publish-review"] != pinned {
			t.Errorf("%s core/files.preview-toolbar publish-review = %s, want pinned", scope, vis["core/files.publish-review"])
		}
		if vis["core/files.preview-reload"] != hidden {
			t.Errorf("%s core/files.preview-toolbar preview-reload = %s, want hidden", scope, vis["core/files.preview-reload"])
		}
		if vis["core/files.preview-history"] != hidden {
			t.Errorf("%s core/files.preview-toolbar preview-history = %s, want hidden", scope, vis["core/files.preview-history"])
		}

		// 2. core/usage.popover: refresh, scale-toggle, view-toggle.
		usage := findReleasedBucket(t, web, scope, "core/usage.popover")
		wantUsagePrefix := []assistantwire.UIPlacementID{
			"core/usage.refresh", "core/usage.scale-toggle", "core/usage.view-toggle",
		}
		if !slices.Equal(entryIDs(usage.Entries)[:3], wantUsagePrefix) {
			t.Errorf("%s core/usage.popover prefix = %v, want %v", scope, entryIDs(usage.Entries)[:3], wantUsagePrefix)
		}

		// 3. core/inbox.list-toolbar: search before filters.
		inbox := findReleasedBucket(t, web, scope, "core/inbox.list-toolbar")
		ids := entryIDs(inbox.Entries)
		if slices.Index(ids, "core/inbox.search") >= slices.Index(ids, "core/inbox.filters") {
			t.Errorf("%s core/inbox.list-toolbar order = %v, want search before filters", scope, ids)
		}

		// 4. core/agents.directory-actions: terminal-history before new-agent.
		dir := findReleasedBucket(t, web, scope, "core/agents.directory-actions")
		dirIDs := entryIDs(dir.Entries)
		if slices.Index(dirIDs, "core/agents.directory-terminal-history") >= slices.Index(dirIDs, "core/agents.directory-new-agent") {
			t.Errorf("%s core/agents.directory-actions order = %v, want terminal-history before new-agent", scope, dirIDs)
		}

		// 5. core/agents.workspace-board-toolbar: select, rename, pin, reorder, move (covers card & column menus).
		board := findReleasedBucket(t, web, scope, "core/agents.workspace-board-toolbar")
		wantBoard := []assistantwire.UIPlacementID{
			"core/agents.board-select", "core/agents.board-rename", "core/agents.board-pin",
			"core/agents.board-reorder", "core/agents.board-move",
		}
		if !slices.Equal(entryIDs(board.Entries), wantBoard) {
			t.Errorf("%s core/agents.workspace-board-toolbar order = %v, want %v", scope, entryIDs(board.Entries), wantBoard)
		}

		// 6. core/agents.launch-bar count_rule = overflow; core/overview.header stays none.
		launch := findReleasedBucket(t, web, scope, "core/agents.launch-bar")
		if launch.CountRule != assistantwire.UIPlacementCountRuleOverflow {
			t.Errorf("%s core/agents.launch-bar count_rule = %s, want overflow", scope, launch.CountRule)
		}
		overview := findReleasedBucket(t, web, scope, "core/overview.header")
		if overview.CountRule != assistantwire.UIPlacementCountRuleNone {
			t.Errorf("%s core/overview.header count_rule = %s, want none", scope, overview.CountRule)
		}
	}
}

func TestReleasedAuditNativeCorrections(t *testing.T) {
	// Android audited orders.
	android := ReleasedForHost(assistantwire.UIPlacementHostAndroid)
	for _, scope := range []assistantwire.UIPlacementScope{"android:compact", "android:regular"} {
		preview := findReleasedBucket(t, android, scope, "core/files.preview-toolbar")
		if want := []assistantwire.UIPlacementID{"core/files.view-mode", "core/files.preview-share", "core/files.preview-reload"}; !slices.Equal(entryIDs(preview.Entries), want) {
			t.Errorf("%s files.preview-toolbar = %v, want %v", scope, entryIDs(preview.Entries), want)
		}
		link := findReleasedBucket(t, android, scope, "core/web-and-document-preview.toolbar")
		if want := []assistantwire.UIPlacementID{
			"core/web-and-document-preview.copy-link", "core/web-and-document-preview.open-app",
			"core/web-and-document-preview.open-tab", "core/web-and-document-preview.share",
		}; !slices.Equal(entryIDs(link.Entries), want) {
			t.Errorf("%s web-and-document-preview.toolbar = %v, want %v", scope, entryIDs(link.Entries), want)
		}
	}

	// Harmony audited orders.
	harmony := ReleasedForHost(assistantwire.UIPlacementHostHarmony)
	for _, scope := range []assistantwire.UIPlacementScope{"harmony:compact", "harmony:regular"} {
		taskDetail := findReleasedBucket(t, harmony, scope, "core/tasks.detail-toolbar")
		if ids := entryIDs(taskDetail.Entries); ids[0] != "core/tasks.handoff" || ids[len(ids)-1] != "core/tasks.delete" {
			t.Errorf("%s tasks.detail-toolbar = %v, want handoff first and delete last", scope, ids)
		}
		inboxDetail := findReleasedBucket(t, harmony, scope, "core/inbox.detail-toolbar")
		if want := []assistantwire.UIPlacementID{
			"core/inbox.detail-status", "core/inbox.hand-off", "core/inbox.create-todo", "core/inbox.reply-quote",
		}; !slices.Equal(entryIDs(inboxDetail.Entries), want) {
			t.Errorf("%s inbox.detail-toolbar = %v, want %v", scope, entryIDs(inboxDetail.Entries), want)
		}
	}

	// Apple iOS audited visibility + order.
	ios := ReleasedForHost(assistantwire.UIPlacementHostIos)
	for _, scope := range []assistantwire.UIPlacementScope{"ios:compact", "ios:regular"} {
		dir := findReleasedBucket(t, ios, scope, "core/agents.directory-actions")
		if vis := entryVisMap(dir.Entries)["core/agents.directory-search"]; vis != pinned {
			t.Errorf("%s core/agents.directory-search = %s, want pinned (ChatsView.swift:525,1089)", scope, vis)
		}
		wt := findReleasedBucket(t, ios, scope, "core/agents.worktree-actions")
		wtIDs := entryIDs(wt.Entries)
		if slices.Index(wtIDs, "core/agents.worktree-copy-path") >= slices.Index(wtIDs, "core/agents.worktree-copy-name") {
			t.Errorf("%s worktree-actions = %v, want copy-path before copy-name", scope, wtIDs)
		}
	}
}
