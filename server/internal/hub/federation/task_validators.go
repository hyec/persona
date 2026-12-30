package federation

import (
	"context"
	"net/http"
	"strings"
	"sync"

	"github.com/nwverse/persona/server/internal/assistantwire"
)

// keptValidators bounds how many merged task lists Validators remembers. An entry is a few short strings per manager.
const keptValidators = 256

// Validators remembers which manager answers each merged task list was built from, so that a conditional read of
// that list can ask every manager whether its own answer changed (If-None-Match with the manager's ETag). Without it
// each manager rebuilt and sent its whole page, and the Hub decoded, merged and encoded every page again, only to find
// that the hash the app already had still matched. A manager's ETag is a hash of its exact answer and the merge is a
// pure function of the page and those answers, so when every manager answers 304 the merged list is unchanged too.
// The zero value is ready to use.
type Validators struct {
	mu      sync.Mutex
	entries map[validatorKey][]askedManager
	order   []validatorKey // oldest first
}

type validatorKey struct{ tag, query string }

// askedManager is one manager's part of a merged list: who answered, and the ETag of the answer.
type askedManager struct {
	manager assistantwire.TaskManagerID
	tag     string
}

type askedKey struct{}

// Ask prepares one manager's share of a merged read. The app's own validator names the merged list, not this
// manager's answer, so it never reaches the manager; the manager's own ETag goes instead when List knows it.
func Ask(ctx context.Context, header http.Header, manager assistantwire.TaskManagerID) {
	header.Del("If-None-Match")
	if asked, ok := ctx.Value(askedKey{}).([]askedManager); ok {
		for _, a := range asked {
			if a.manager == manager {
				header.Set("If-None-Match", a.tag)
			}
		}
	}
}

// List is the package's List for a Hub that keeps Validators: a conditional read the managers confirm unchanged gets
// 304 at once, and a full answer is remembered for the next conditional read of the same list.
func (v *Validators) List(w http.ResponseWriter, request *http.Request, page assistantwire.TaskPage, readers []Reader) {
	query := request.URL.RawQuery
	tag, asked := v.lookup(request.Header.Values("If-None-Match"), query)
	if asked == nil {
		mergeList(w, request, page, collect(request.Context(), readers), func(merged string, answers []answer) { v.remember(merged, query, answers) })
		return
	}
	answers := collect(context.WithValue(request.Context(), askedKey{}, asked), readers)
	if unchanged(asked, answers) {
		markHonored(w.Header(), page, answers)
		writeTagged(w, request, nil, tag, mergedRevision(answers, http.StatusNotModified))
		return
	}
	for index := range answers {
		if answers[index].Status == http.StatusNotModified { // its body is needed now that another manager's changed
			answers[index].manager, answers[index].HTTPResponse = readers[index](request.Context())
		}
	}
	mergeList(w, request, page, answers, func(merged string, answers []answer) { v.remember(merged, query, answers) })
}

// lookup finds the managers' answers behind the first of the app's validators that the Hub served for query.
func (v *Validators) lookup(tags []string, query string) (string, []askedManager) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, value := range tags {
		for tag := range strings.SplitSeq(value, ",") {
			tag = strings.TrimSpace(tag)
			if asked, ok := v.entries[validatorKey{opaqueTag(tag), query}]; ok {
				return tag, asked
			}
		}
	}
	return "", nil
}

// remember records which manager answers the merged list tagged merged was built from. Only answers that are all
// complete pages with an ETag can be asked about again.
func (v *Validators) remember(merged, query string, answers []answer) {
	asked := make([]askedManager, 0, len(answers))
	for _, reply := range answers {
		tag := http.Header(reply.Header).Get("ETag")
		if reply.Status != http.StatusOK || tag == "" {
			return
		}
		asked = append(asked, askedManager{reply.manager, tag})
	}
	key := validatorKey{opaqueTag(merged), query}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.entries == nil {
		v.entries = make(map[validatorKey][]askedManager, keptValidators)
	}
	if _, ok := v.entries[key]; !ok {
		if len(v.order) == keptValidators {
			delete(v.entries, v.order[0])
			v.order = v.order[1:]
		}
		v.order = append(v.order, key)
	}
	v.entries[key] = asked
}

// unchanged reports whether the same managers, in the same order, all said that their answers are the ones asked about.
func unchanged(asked []askedManager, answers []answer) bool {
	if len(asked) != len(answers) {
		return false
	}
	for index, reply := range answers {
		if reply.manager != asked[index].manager || reply.Status != http.StatusNotModified {
			return false
		}
	}
	return true
}

// opaqueTag is an ETag without its weakness marker, which a weak comparison ignores.
func opaqueTag(tag string) string { return strings.TrimPrefix(tag, "W/") }
