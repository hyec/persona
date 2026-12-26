package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/repositorystore"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/modapi"
	"github.com/nwverse/persona/server/internal/proto"
)

// plannedRunHub lists the conversation the plans here belong to.
type plannedRunHub struct{ inboxHub }

func (plannedRunHub) DeviceCall(_ context.Context, call assistant.DeviceCall) (json.RawMessage, error) {
	if call.Method != assistantwire.DeviceSessionsList {
		return json.RawMessage(`{}`), nil
	}
	return json.Marshal(map[string]any{"sessions": []proto.Session{{SessionID: "conv1", Title: "Chat", Assistant: true, State: proto.StateIdle}}})
}

// plansUnreadable is a store whose plans cannot be read just now.
type plansUnreadable struct{ *repositorystore.Store }

func (plansUnreadable) TaskPlan(context.Context, string) (*db.TaskPlanRow, error) {
	return nil, errors.New("synthetic: plans cannot be read")
}

func (plansUnreadable) TaskPlansByID(context.Context, []string) ([]db.TaskPlanRow, error) {
	return nil, errors.New("synthetic: plans cannot be read")
}

// A task's page says who its plan names until an Agent works on the task. The launch is the one the manager resolved; an
// extension's token is not told.
func TestTaskDetailNamesWhoItsPlanStarts(t *testing.T) {
	database, store := openTerminalTestDB(t)
	ctx := t.Context()
	must := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	must("settings", store.PutSetting(ctx, "assistant", map[string]any{"tasks_kernel": true, "machine_id": "server"}))
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	done := at.Add(time.Minute)
	resolved := map[string]any{
		"machine_id": "example-computer",
		"runtime":    "claude",
		"model":      "example-model",
		"preset":     "dev",
		"effort":     "medium",
		"sources":    map[string]any{"model": "preset", "effort": "preset"},
	}
	resolvedDefaults := map[string]any{
		"machine_id": "example-computer",
		"runtime":    "codex",
		"model":      "launcher-own-model",
		"effort":     "medium",
		"sources":    map[string]any{"model": "launcher_default", "effort": "launcher_default"},
	}
	resolvedSpaced := map[string]any{
		"machine_id": "  example-computer  ",
		"runtime":    " codex ",
		"model":      " example-model ",
		"preset":     "  review  ",
		"effort":     "  high  ",
	}
	add := func(id, planState string, launch map[string]any, row db.TodoRow) {
		t.Helper()
		row.ID, row.Title, row.Origin, row.PlanID, row.ItemType, row.CreatedAt, row.UpdatedAt = id, "Prepare "+id, "conv1", "plan_"+id, db.ItemTypeTask, at, at
		must("create "+id, database.CreateTodo(ctx, row))
		task := map[string]any{"title": row.Title, "prompt": "Synthetic", "machine": "example-computer", "cwd": "/work", "launcher": "work", "todo_id": id}
		if launch != nil {
			task["resolved"] = launch
		}
		tasks, err := json.Marshal([]any{task})
		must("tasks of "+id, err)
		must("plan of "+id, database.CreateTaskPlan(ctx, db.TaskPlanRow{ID: row.PlanID, Conversation: "conv1", Tasks: tasks, State: planState, CreatedAt: at, UpdatedAt: at}))
	}
	add("not_started", "started", resolved, db.TodoRow{})
	add("start_failed", "started", resolved, db.TodoRow{StartError: "worker did not start", DoneAt: &done})
	add("never_ran", "started", resolved, db.TodoRow{})
	add("defaults_omitted", "started", resolvedDefaults, db.TodoRow{})
	add("spaced_fields", "started", resolvedSpaced, db.TodoRow{})
	add("worked_on", "started", resolved, db.TodoRow{})
	add("finished", "started", resolved, db.TodoRow{DoneAt: &done})
	add("plan_open", "open", resolved, db.TodoRow{})           // waits for the owner's Start
	add("plan_dismissed", "dismissed", resolved, db.TodoRow{}) // the owner chose not to start it
	add("not_resolved", "started", nil, db.TodoRow{})
	// Waiting task queued in a started plan without Todo.PlanID set, and a standalone task without any plan.
	must("create queued_waiting", database.CreateTodo(ctx, db.TodoRow{
		ID: "queued_waiting", Title: "Prepare queued_waiting", Origin: "conv1", ItemType: db.ItemTypeTask, CreatedAt: at, UpdatedAt: at,
	}))
	queuedTasks, err := json.Marshal([]any{map[string]any{
		"title": "Prepare queued_waiting", "prompt": "Synthetic", "machine": "example-computer", "cwd": "/work",
		"launcher": "work", "todo_id": "queued_waiting", "queue": map[string]any{"reason": "dependency"}, "resolved": resolved,
	}})
	must("tasks of queued_waiting", err)
	must("plan of queued_waiting", database.CreateTaskPlan(ctx, db.TaskPlanRow{
		ID: "plan_queued_waiting", Conversation: "conv1", Tasks: queuedTasks, State: "started", CreatedAt: at, UpdatedAt: at,
	}))
	must("create no_plan", database.CreateTodo(ctx, db.TodoRow{
		ID: "no_plan", Title: "Standalone task", Origin: "conv1", ItemType: db.ItemTypeTask, CreatedAt: at, UpdatedAt: at,
	}))
	link := func(id, session, startError string) {
		t.Helper()
		_, err := database.LinkTodoAgent(ctx, id, "example-computer", session, "Run", "/work", "claude", startError, at)
		must("link "+id, err)
	}
	link("worked_on", "s1", "")
	link("never_ran", "s2", "worker did not start")

	serve := func(st assistant.Store) *assistant.Service {
		return newService(assistant.Options{ID: "assistant", Hub: plannedRunHub{}, Store: func() assistant.Store { return st }, Modules: []modapi.Module{}})
	}
	get := func(svc *assistant.Service, role, id string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/tasks/"+id, nil)
		r.Header.Set(assistant.RoleHeader, role)
		w := httptest.NewRecorder()
		svc.ServeHTTP(w, r)
		return w
	}
	readRaw := func(svc *assistant.Service, role, id string) (*assistantwire.TaskPlannedRun, map[string]any) {
		t.Helper()
		w := get(svc, role, id)
		if w.Code != http.StatusOK {
			t.Fatalf("%s reads %s: %d %s", role, id, w.Code, w.Body)
		}
		var out struct {
			Task struct {
				PlannedRun *assistantwire.TaskPlannedRun `json:"planned_run"`
			} `json:"task"`
		}
		must("decode "+id, json.Unmarshal(w.Body.Bytes(), &out))
		var raw struct {
			Task struct {
				PlannedRun map[string]any `json:"planned_run"`
			} `json:"task"`
		}
		must("decode raw "+id, json.Unmarshal(w.Body.Bytes(), &raw))
		return out.Task.PlannedRun, raw.Task.PlannedRun
	}
	read := func(svc *assistant.Service, role, id string) *assistantwire.TaskPlannedRun {
		t.Helper()
		pr, _ := readRaw(svc, role, id)
		return pr
	}
	svc := serve(store)
	planned := func(role, id string) *assistantwire.TaskPlannedRun { t.Helper(); return read(svc, role, id) }
	want := assistantwire.TaskPlannedRun{MachineID: "example-computer", Runtime: "claude", Model: "example-model", Preset: "dev", Effort: "medium"}
	for _, id := range []string{"not_started", "start_failed", "never_ran", "queued_waiting"} {
		if got := planned("full", id); got == nil || *got != want {
			t.Errorf("%s: planned run = %+v, want %+v", id, got, want)
		}
	}
	if got, rawMap := readRaw(svc, "full", "defaults_omitted"); got == nil || *got != (assistantwire.TaskPlannedRun{MachineID: "example-computer", Runtime: "codex"}) {
		t.Errorf("defaults_omitted: planned run = %+v, want machine/runtime only", got)
	} else {
		for _, omitted := range []string{"model", "preset", "effort"} {
			if _, exists := rawMap[omitted]; exists {
				t.Errorf("defaults_omitted: raw planned_run unexpectedly kept %q: %v", omitted, rawMap)
			}
		}
	}
	wantSpaced := assistantwire.TaskPlannedRun{MachineID: "example-computer", Runtime: "codex", Model: "example-model", Preset: "review", Effort: "high"}
	if got := planned("full", "spaced_fields"); got == nil || *got != wantSpaced {
		t.Errorf("spaced_fields: planned run = %+v, want %+v", got, wantSpaced)
	}
	for _, id := range []string{"worked_on", "finished", "plan_open", "plan_dismissed", "not_resolved", "no_plan"} {
		if got := planned("full", id); got != nil {
			t.Errorf("%s: planned run = %+v, want none", id, got)
		}
	}
	if got := planned("extension", "not_started"); got != nil {
		t.Errorf("an extension reads the planned run: %+v", got)
	}
	// While a plan cannot be read, a task that waits for its start cannot say what it waits for: its page answers 503, as the
	// lists do when what is queued cannot be read (todo/projection/integration). The page of one that does not wait still
	// opens; it only does not say who.
	unread := serve(plansUnreadable{store})
	if w := get(unread, "full", "not_started"); w.Code != http.StatusServiceUnavailable {
		t.Errorf("a task that waits for its start, its plan unread: %d %s, want 503", w.Code, w.Body)
	}
	if got := read(unread, "full", "start_failed"); got != nil {
		t.Errorf("planned run without its plan = %+v, want none", got)
	}
}
