package federation_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/hub/federation"
)

// fakeTaskManager answers a task page the way a manager does: its ETag is a hash of the exact body, and a request
// carrying that ETag gets 304 with no body.
type fakeTaskManager struct {
	id                    assistantwire.TaskManagerID
	tasks                 []assistantwire.TaskSummary
	ignoresValidators     bool
	body                  []byte // the encoded page, as a manager's kept snapshot; change drops it
	reads, full, notAsked atomic.Int32
	sent                  atomic.Int64
}

func newFakeTaskManager(id assistantwire.TaskManagerID, n int) *fakeTaskManager {
	base := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	m := &fakeTaskManager{id: id}
	for i := range n {
		m.tasks = append(m.tasks, assistantwire.TaskSummary{
			ID: assistantwire.TaskID(fmt.Sprintf("%s-task-%05d", id, i)), Manager: id, Title: assistantwire.TaskTitle(fmt.Sprintf("fix the login crash %d", i)),
			Phase: assistantwire.CoreTaskPhaseDone, UpdatedAt: base.Add(-time.Duration(i) * time.Minute),
		})
	}
	return m
}

func (m *fakeTaskManager) reader() federation.Reader {
	return func(ctx context.Context) (assistantwire.TaskManagerID, assistantwire.HTTPResponse) {
		m.reads.Add(1)
		asked := http.Header{"If-None-Match": {`W/"the app's merged tag"`}}
		federation.Ask(ctx, asked, m.id)
		if asked.Get("If-None-Match") == "" {
			m.notAsked.Add(1)
		}
		if m.body == nil {
			m.body, _ = json.Marshal(assistantwire.WaitingCardList{TaskList: assistantwire.TaskList{
				Tasks: m.tasks, Counts: assistantwire.TaskListCounts{Closed: len(m.tasks)},
			}})
		}
		body := m.body
		tag := assistantwire.TaskListETag(body)
		header := http.Header{
			"Etag":                             {tag},
			assistantwire.TaskRevisionHeader:   {`W/"rev-` + tag + `"`},
			assistantwire.TaskCloseGuardHeader: {"1"},
		}
		if !m.ignoresValidators && assistantwire.WeakETagMatches(asked.Values("If-None-Match"), tag) {
			return m.id, assistantwire.HTTPResponse{Status: http.StatusNotModified, Header: header}
		}
		m.full.Add(1)
		m.sent.Add(int64(len(body)))
		return m.id, assistantwire.HTTPResponse{Status: http.StatusOK, Header: header, Body: body}
	}
}

func (m *fakeTaskManager) change(edit func([]assistantwire.TaskSummary)) {
	edit(m.tasks)
	m.body = nil
}

func readTaskList(t testing.TB, v *federation.Validators, query, tag string, managers ...*fakeTaskManager) *httptest.ResponseRecorder {
	t.Helper()
	values, err := url.ParseQuery(query)
	if err != nil {
		t.Fatal(err)
	}
	page, err := assistantwire.ReadTaskPage(values)
	if err != nil {
		t.Fatal(err)
	}
	readers := make([]federation.Reader, len(managers))
	for i, m := range managers {
		readers[i] = m.reader()
	}
	request := httptest.NewRequest(http.MethodGet, "/api/v1/tasks?"+query, nil)
	if tag != "" {
		request.Header.Set("If-None-Match", tag)
	}
	recorder := httptest.NewRecorder()
	if v == nil {
		federation.List(recorder, request, page, readers)
	} else {
		v.List(recorder, request, page, readers)
	}
	return recorder
}

func (m *fakeTaskManager) counts() (reads, full, notAsked int32) {
	return m.reads.Swap(0), m.full.Swap(0), m.notAsked.Swap(0)
}

func TestValidatorsAskManagersWithTheirOwnTags(t *testing.T) {
	var v federation.Validators
	a, b := newFakeTaskManager("mgr-a", 3), newFakeTaskManager("mgr-b", 2)

	first := readTaskList(t, &v, "limit=50", "", a, b)
	tag := first.Header().Get("ETag")
	if first.Code != http.StatusOK || tag == "" {
		t.Fatalf("first read = %d, ETag %q", first.Code, tag)
	}
	for _, m := range []*fakeTaskManager{a, b} {
		if reads, full, notAsked := m.counts(); reads != 1 || full != 1 || notAsked != 1 {
			t.Fatalf("%s on the first read: reads=%d full=%d unconditional=%d, want 1 1 1", m.id, reads, full, notAsked)
		}
	}

	again := readTaskList(t, &v, "limit=50", tag, a, b)
	if again.Code != http.StatusNotModified || again.Body.Len() != 0 || again.Header().Get("ETag") != tag {
		t.Fatalf("unchanged conditional read = %d, ETag %q, %d bytes; want 304 with %q", again.Code, again.Header().Get("ETag"), again.Body.Len(), tag)
	}
	if again.Header().Get(assistantwire.TaskRevisionHeader) != first.Header().Get(assistantwire.TaskRevisionHeader) ||
		again.Header().Get(assistantwire.TaskCloseGuardHeader) != "1" {
		t.Fatalf("304 headers = %v, want the full answer's revision and close guard", again.Header())
	}
	for _, m := range []*fakeTaskManager{a, b} {
		if reads, full, notAsked := m.counts(); reads != 1 || full != 0 || notAsked != 0 {
			t.Fatalf("%s on an unchanged read: reads=%d full=%d unconditional=%d, want 1 0 0", m.id, reads, full, notAsked)
		}
	}

	// One manager changed: the other's body is read again, unconditionally, and the merged list is new.
	b.change(func(tasks []assistantwire.TaskSummary) { tasks[0].Title = "fix the login crash, take two" })
	changed := readTaskList(t, &v, "limit=50", tag, a, b)
	if changed.Code != http.StatusOK || changed.Header().Get("ETag") == tag {
		t.Fatalf("read after a change = %d, ETag %q; want 200 with a new tag", changed.Code, changed.Header().Get("ETag"))
	}
	var merged assistantwire.TaskList
	if err := json.Unmarshal(changed.Body.Bytes(), &merged); err != nil || len(merged.Tasks) != 5 {
		t.Fatalf("merged list after a change: %d tasks, %v", len(merged.Tasks), err)
	}
	if reads, full, notAsked := a.counts(); reads != 2 || full != 1 || notAsked != 1 {
		t.Fatalf("unchanged manager after another changed: reads=%d full=%d unconditional=%d, want 2 1 1", reads, full, notAsked)
	}
	if reads, full, notAsked := b.counts(); reads != 1 || full != 1 || notAsked != 0 {
		t.Fatalf("changed manager: reads=%d full=%d unconditional=%d, want 1 1 0", reads, full, notAsked)
	}
	if fresh := readTaskList(t, &v, "limit=50", changed.Header().Get("ETag"), a, b); fresh.Code != http.StatusNotModified {
		t.Fatalf("conditional read of the new list = %d, want 304", fresh.Code)
	}
}

func TestValidatorsFallBackToFullReads(t *testing.T) {
	var v federation.Validators
	a, b := newFakeTaskManager("mgr-a", 3), newFakeTaskManager("mgr-b", 2)
	tag := readTaskList(t, &v, "limit=50", "", a, b).Header().Get("ETag")
	a.counts()
	b.counts()

	// Another query, or a tag the Hub never served, asks every manager without a validator.
	for _, c := range []struct{ query, tag string }{{"limit=20", tag}, {"limit=50", `W/"tasks-v1-unknown"`}} {
		readTaskList(t, &v, c.query, c.tag, a, b)
		for _, m := range []*fakeTaskManager{a, b} {
			if _, full, notAsked := m.counts(); full != 1 || notAsked != 1 {
				t.Fatalf("%s for %+v: full=%d unconditional=%d, want 1 1", m.id, c, full, notAsked)
			}
		}
	}

	// A manager that left: the remaining one's answer is not the merged list.
	if alone := readTaskList(t, &v, "limit=50", tag, a); alone.Code != http.StatusOK || alone.Header().Get("ETag") == tag {
		t.Fatalf("read after a manager left = %d, ETag %q; want 200 with another tag", alone.Code, alone.Header().Get("ETag"))
	}

	// A manager that ignores validators answers in full, and the merged hash still decides.
	old := newFakeTaskManager("mgr-old", 2)
	old.ignoresValidators = true
	tag = readTaskList(t, &v, "limit=50", "", a, old).Header().Get("ETag")
	if again := readTaskList(t, &v, "limit=50", tag, a, old); again.Code != http.StatusNotModified {
		t.Fatalf("conditional read with an older manager = %d, want 304", again.Code)
	}

	// Without Validators, List keeps asking without validators.
	a.counts()
	readTaskList(t, nil, "limit=50", tag, a)
	if _, full, notAsked := a.counts(); full != 1 || notAsked != 1 {
		t.Fatalf("plain List: full=%d unconditional=%d, want 1 1", full, notAsked)
	}
}

func TestValidatorsStayBounded(t *testing.T) {
	var v federation.Validators
	a := newFakeTaskManager("mgr-a", 1)
	first := readTaskList(t, &v, "limit=1", "", a).Header().Get("ETag")
	for i := range 300 {
		readTaskList(t, &v, fmt.Sprintf("limit=%d&q=crash%d", i%199+2, i), "", a)
	}
	a.counts()
	readTaskList(t, &v, "limit=1", first, a)
	if _, full, notAsked := a.counts(); full != 1 || notAsked != 1 {
		t.Fatalf("an evicted list: full=%d unconditional=%d, want a full unconditional read", full, notAsked)
	}
}

// BenchmarkTaskListConditional is the Hub's side of a conditional GET /api/v1/tasks whose list did not change, with
// 1,000 tasks a manager. full: every manager sends its whole page and the Hub decodes, merges and encodes it again (as
// before Validators). conditional: every manager confirms its own ETag with 304. relayed-B/op is what the managers
// sent the Hub over the bus; a manager's own cost of building a page instead of answering 304 comes on top.
func BenchmarkTaskListConditional(b *testing.B) {
	for _, managers := range []int{1, 2} {
		for _, mode := range []string{"full", "conditional"} {
			b.Run(fmt.Sprintf("%s/managers=%d", mode, managers), func(b *testing.B) {
				var fakes []*fakeTaskManager
				for i := range managers {
					fakes = append(fakes, newFakeTaskManager(assistantwire.TaskManagerID(fmt.Sprintf("mgr-%d", i)), 1000))
				}
				v := &federation.Validators{}
				if mode == "full" {
					v = nil
				}
				tag := readTaskList(b, v, "limit=200", "", fakes...).Header().Get("ETag")
				for _, m := range fakes {
					m.sent.Store(0)
				}
				b.ReportAllocs()
				for b.Loop() {
					if got := readTaskList(b, v, "limit=200", tag, fakes...); got.Code != http.StatusNotModified {
						b.Fatalf("got %d, want 304", got.Code)
					}
				}
				var sent int64
				for _, m := range fakes {
					sent += m.sent.Load()
				}
				b.ReportMetric(float64(sent)/float64(b.N), "relayed-B/op")
			})
		}
	}
}
