// Package federation combines task reads from the Hub's pinned Manager connections.
//
//persona:layer application
package federation

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"sync"

	"github.com/nwverse/persona/server/internal/apierr"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/i18n"
)

type Reader func(context.Context) (assistantwire.TaskManagerID, assistantwire.HTTPResponse)

type answer struct {
	manager assistantwire.TaskManagerID
	assistantwire.HTTPResponse
}

func collect(ctx context.Context, readers []Reader) []answer {
	answers := make([]answer, len(readers))
	var calls sync.WaitGroup
	for index, read := range readers {
		calls.Go(func() {
			answers[index].manager, answers[index].HTTPResponse = read(ctx)
		})
	}
	calls.Wait()
	return answers
}

// List merges the managers' task pages without validators of its own (Validators.List keeps them).
func List(w http.ResponseWriter, request *http.Request, page assistantwire.TaskPage, readers []Reader) {
	mergeList(w, request, page, collect(request.Context(), readers), nil)
}

// mergeList merges answers into one page; served, when set, learns the merged ETag and the answers it was built from.
func mergeList(w http.ResponseWriter, request *http.Request, page assistantwire.TaskPage, answers []answer, served func(string, []answer)) {
	result := assistantwire.WaitingCardList{TaskList: assistantwire.TaskList{Tasks: []assistantwire.TaskSummary{}}}
	more := false
	singleSnap := ""
	for _, reply := range answers {
		if reply.Status >= http.StatusMultipleChoices && reply.Status != http.StatusNotModified {
			maps.Copy(w.Header(), reply.Header)
			w.WriteHeader(reply.Status)
			_, _ = w.Write(reply.Body)
			return
		}
		var list assistantwire.WaitingCardList
		if reply.Status != http.StatusOK || json.Unmarshal(reply.Body, &list) != nil || list.Tasks == nil {
			apierr.Write(w, http.StatusBadGateway, errors.New("the manager returned an invalid task page"))
			return
		}
		if page.Planning() {
			if list.NextCursor != "" && len(list.Tasks) == 0 || slices.ContainsFunc(list.Tasks, func(row assistantwire.TaskSummary) bool {
				return row.Planning == nil
			}) {
				apierr.Write(w, http.StatusBadGateway, errors.New("the manager returned an incomplete planning page"))
				return
			}
			if list.NextCursor != "" {
				last := list.Tasks[len(list.Tasks)-1]
				last.Manager = reply.manager
				page = page.Through(last)
			}
		}
		result.Tasks = appendTasks(result.Tasks, reply.manager, list.Tasks)
		for _, card := range list.Cards { // an older manager sends none: its tasks' details are read one by one
			card.Manager = reply.manager
			result.Cards = append(result.Cards, card)
		}
		result.Counts.Open += list.Counts.Open
		result.Counts.Closed += list.Counts.Closed
		result.Counts.NeedsYou += list.Counts.NeedsYou
		if len(answers) == 1 && list.NextCursor != "" {
			singleSnap = assistantwire.CursorSnapshotToken(list.NextCursor)
		}
		more = more || list.NextCursor != ""
	}
	if singleSnap != "" {
		page = page.WithSnapshot(singleSnap)
	}
	var err error
	result.Tasks, result.NextCursor, err = page.ListPage(result.Tasks, more)
	if err != nil {
		if errors.Is(err, assistantwire.ErrTaskPlanningTooLarge) {
			apierr.Write(w, http.StatusRequestEntityTooLarge, err)
		} else {
			apierr.Write(w, http.StatusBadGateway, err)
		}
		return
	}
	result.Cards = assistantwire.CardsOf(result.Tasks, result.Cards)
	raw, err := json.Marshal(result)
	if err != nil {
		apierr.Write(w, http.StatusBadGateway, err)
		return
	}
	tag := assistantwire.TaskListETag(raw)
	if served != nil {
		served(tag, answers)
	}
	markHonored(w.Header(), page, answers)
	writeTagged(w, request, raw, tag, mergedRevision(answers, http.StatusOK))
}

// markHonored marks the merged answer with what every manager proved it honored. An older manager that ignores
// include=owner_rows returns the default set without the marker, and then the merged answer stays unmarked so the
// reader falls back.
func markHonored(header http.Header, page assistantwire.TaskPage, answers []answer) {
	ownerRows, closeGuard := page.OwnerRows() && len(answers) > 0, len(answers) > 0
	for _, reply := range answers {
		ownerRows = ownerRows && http.Header(reply.Header).Get(assistantwire.TaskOwnerRowsHeader) == "1"
		closeGuard = closeGuard && http.Header(reply.Header).Get(assistantwire.TaskCloseGuardHeader) == "1"
	}
	if ownerRows {
		header.Set(assistantwire.TaskOwnerRowsHeader, "1")
	}
	if closeGuard {
		header.Set(assistantwire.TaskCloseGuardHeader, "1")
	}
}

func appendTasks(rows []assistantwire.TaskSummary, manager assistantwire.TaskManagerID, tasks []assistantwire.TaskSummary) []assistantwire.TaskSummary {
	positions := make(map[assistantwire.TaskID]int, len(tasks))
	for _, task := range tasks {
		task.Manager = manager
		if index, exists := positions[task.ID]; exists {
			if task.UpdatedAt.After(rows[index].UpdatedAt) {
				rows[index] = task
			}
			continue
		}
		positions[task.ID] = len(rows)
		rows = append(rows, task)
	}
	return rows
}

// mergedRevision combines the managers' revisions when every answer has one and the status asked for.
func mergedRevision(answers []answer, status int) string {
	if len(answers) == 0 {
		return ""
	}
	type entry struct {
		manager string
		tag     string
	}
	entries := make([]entry, 0, len(answers))
	for _, reply := range answers {
		tag := http.Header(reply.Header).Get(assistantwire.TaskRevisionHeader)
		if reply.Status != status || tag == "" {
			return ""
		}
		entries = append(entries, entry{manager: reply.manager.String(), tag: tag})
	}
	slices.SortFunc(entries, func(a, b entry) int {
		return cmp.Or(cmp.Compare(a.manager, b.manager), cmp.Compare(a.tag, b.tag))
	})
	digest := sha256.New()
	for _, e := range entries {
		digest.Write([]byte(e.manager))
		digest.Write([]byte{0})
		digest.Write([]byte(e.tag))
		digest.Write([]byte{0})
	}
	return `W/"tr-task-v1-hub-` + hex.EncodeToString(digest.Sum(nil)[:16]) + `"`
}

func Revision(w http.ResponseWriter, request *http.Request, readers []Reader) {
	tag := mergedRevision(collect(request.Context(), readers), http.StatusOK)
	if tag == "" {
		apierr.WriteCode(w, http.StatusConflict, assistantwire.CodeTaskRevisionUnavailable, i18n.Err("assistant-task_reads.revision_unavailable"))
		return
	}
	raw, _ := json.Marshal(assistantwire.TaskRevision{Revision: tag})
	writeTagged(w, request, raw, tag, tag)
}

func writeTagged(w http.ResponseWriter, request *http.Request, raw []byte, tag, revision string) {
	headers := w.Header()
	headers.Set("Cache-Control", "private, no-cache")
	headers.Set("Content-Type", "application/json")
	headers.Set("ETag", tag)
	if revision != "" {
		headers.Set(assistantwire.TaskRevisionHeader, revision)
	}
	if assistantwire.WeakETagMatches(request.Header.Values("If-None-Match"), tag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	_, _ = w.Write(raw)
}
