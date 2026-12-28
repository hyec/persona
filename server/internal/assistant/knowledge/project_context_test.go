package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/kb"
	"github.com/nwverse/persona/server/internal/kbwire"
)

type workspaceSource struct {
	rows []kbwire.WorkspacePublication
	err  error
}

func (s workspaceSource) WorkspacePublications(context.Context) ([]kbwire.WorkspacePublication, error) {
	return s.rows, s.err
}

func publication(id string) kbwire.WorkspacePublication {
	b := kbwire.WorkspaceBinding{WorkspaceID: kbwire.WorkspaceID(id), ProjectID: "park", BindingRevision: 3}
	return kbwire.WorkspacePublication{Binding: b, Published: b, Authorized: true, Brief: "Brief " + id,
		Decisions: []kbwire.WorkspaceDecision{{Text: "Take the trail", Status: "confirmed"}, {Text: "private proposal", Status: "proposed"}, {Text: "private previous", Status: "superseded"}},
		Artifacts: []kbwire.WorkspaceArtifact{{Summary: "Map", Public: true}, {Summary: "private draft"}}}
}

func TestWorkspaceProjectionFiltersAndOrders(t *testing.T) {
	first, last := publication("east"), publication("west")
	rows := []kbwire.WorkspacePublication{last, first}
	for id, mutate := range map[string]func(*kbwire.WorkspacePublication){
		"unapproved": func(p *kbwire.WorkspacePublication) { p.Authorized = false },
		"rebound":    func(p *kbwire.WorkspacePublication) { p.Binding.ProjectID = "lake" },
		"wrong":      func(p *kbwire.WorkspacePublication) { p.Published.ProjectID = "lake" },
		"other":      func(p *kbwire.WorkspacePublication) { p.Binding.ProjectID = "lake"; p.Published = p.Binding },
		"stale":      func(p *kbwire.WorkspacePublication) { p.Published.BindingRevision-- },
		"missing":    func(p *kbwire.WorkspacePublication) { p.Binding.BindingRevision = 0; p.Published = p.Binding },
		"swapped":    func(p *kbwire.WorkspacePublication) { p.Published.WorkspaceID = "elsewhere" },
		"empty":      func(p *kbwire.WorkspacePublication) { p.Brief = " " },
	} {
		row := publication(id)
		mutate(&row)
		rows = append(rows, row)
	}
	rows = append(rows, publication("duplicate"), publication("duplicate"))
	src := workspaceSource{rows: rows}
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			got := projectContext(t.Context(), src, "park")
			if len(got) != 2 || got[0].WorkspaceID != "east" || got[1].WorkspaceID != "west" ||
				!slices.Equal(got[0].Decisions, []string{"Take the trail"}) || !slices.Equal(got[1].Artifacts, []string{"Map"}) {
				t.Errorf("unexpected projection: %+v", got)
				return
			}
			got[0].Decisions[0] = "changed"
		})
	}
	wg.Wait()
	if rows[0].Binding != last.Binding || rows[1].Decisions[0].Text != "Take the trail" {
		t.Fatal("provider snapshot mutated")
	}
}

func TestWorkspaceProjectDetail(t *testing.T) {
	s := newKBService(t, newFakeHub())
	e := kbEng(t, s)
	if _, err := e.ApplyUser(kb.KindProject, "park", kb.UserUpdate{Update: kb.Update{Log: "Park"}}); err != nil {
		t.Fatal(err)
	}
	read := func(role string) string {
		t.Helper()
		r := httptest.NewRequest("GET", "/api/v1/kb/projects/park", nil)
		r.Header.Set(assistantwire.RoleHeader, role)
		w := httptest.NewRecorder()
		serveHTTP(s, w, r)
		if w.Code != 200 {
			t.Fatalf("detail %d: %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	base := read("full")
	if strings.Contains(base, "workspace_context") {
		t.Fatal("absent provider emitted field")
	}
	src := workspaceSource{rows: []kbwire.WorkspacePublication{publication("west"), publication("east")}}
	s.BindExtensions(src)
	raw := read("full")
	var response struct {
		Detail kbwire.ProjectDetail `json:"detail"`
	}
	if err := json.Unmarshal([]byte(raw), &response); err != nil {
		t.Fatal(err)
	}
	if response.Detail.Detail == nil || response.Detail.ID != "park" {
		t.Fatal("missing historical project detail")
	}
	shared, err := json.Marshal(response.Detail.Detail)
	if err != nil || strings.Contains(string(shared), "workspace_context") {
		t.Fatalf("extension detail must omit workspace context: %v", err)
	}
	rows := response.Detail.WorkspaceContext
	if len(rows) != 2 || rows[0].WorkspaceID != "east" || rows[1].Brief != "Brief west" || rows[0].BindingRevision != 3 || strings.Contains(raw, "private") || strings.Contains(raw, "authorized") {
		t.Fatalf("detail: %s", raw)
	}
	for _, role := range []string{"answer", roleExtension} {
		if strings.Contains(read(role), "workspace_context") {
			t.Fatalf("visible to %s", role)
		}
	}
	src.rows[0].Authorized = false
	src.rows[1].Binding.BindingRevision++
	if got := read("full"); got != base {
		t.Fatalf("revocation changed historical payload: %s", got)
	}
}

func TestWorkspaceKBGetBudgetAndHistory(t *testing.T) {
	e := newChatDayTestEngine(t)
	if _, err := e.ApplyUser(kb.KindProject, "park", kb.UserUpdate{Update: kb.Update{Log: "Park"}}); err != nil {
		t.Fatal(err)
	}
	if err := e.Store.PutSummary(kb.KindProject, "park", strings.Repeat("Historical summary. ", 5000)); err != nil {
		t.Fatal(err)
	}
	read := func(src WorkspaceProvider, section string, n, offset int) string {
		t.Helper()
		out, err := RenderKBGetTool(t.Context(), src, e, kb.KindProject, "park", section, "", "", "", nil, 0, n, offset, false, nil, time.UTC, i18n.En, nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	west := publication("west")
	west.Brief += strings.Repeat("🌳", 3000)
	src := workspaceSource{rows: []kbwire.WorkspacePublication{west, publication("east")}}
	for _, n := range []int{0, 1024, 40000} {
		out := read(src, "", n, 0)
		if !strings.HasPrefix(out, "workspace_context:") || !utf8.ValidString(out) || len(out) > effectiveKBGetMaxBytes(n) || EstTokens(out) > GetMaxTokens ||
			strings.Count(out, "Confirmed: Take the trail") != 2 || strings.Count(out, "Artifact: Map") != 2 ||
			!strings.Contains(out, "Brief east") || !strings.Contains(out, "Brief west") || strings.Index(out, "Brief east") >= strings.Index(out, "Brief west") || strings.Contains(out, "private") {
			t.Fatalf("budget %d (%d bytes): %.600s", n, len(out), out)
		}
		if n == 0 && strings.Index(out, "summary.md:") <= strings.Index(out, "Brief west") {
			t.Fatal("historical summary should follow current state")
		}
		if read(src, "all", n, 0) != out {
			t.Fatal("all differs from default")
		}
	}
	if got := read(src, "summary", 0, 0); got != read(nil, "summary", 0, 0) || !strings.Contains(got, "Historical summary") {
		t.Fatal("summary changed")
	}
	if read(src, "", 1024, 350) != read(nil, "", 1024, 350) {
		t.Fatal("byte offset changed")
	}
	base := read(nil, "", 0, 0)
	for _, empty := range []workspaceSource{{}, {rows: src.rows, err: errors.New("unavailable")}, {rows: []kbwire.WorkspacePublication{{Brief: "private"}}}} {
		if got := read(empty, "", 0, 0); got != base {
			t.Fatal("empty provider changed output")
		}
	}
}
