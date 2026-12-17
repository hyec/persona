package agyswarm

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

const (
	// workingRostersMax bounds the rosters kept, far above the Swarms one computer lists.
	workingRostersMax = 512
	// rosterSettled: a roster written less than this ago may be written again within the same file time.
	rosterSettled    = time.Second
	workerNameMaxLen = 200
)

// Working is the Swarm workers in a turn, as background work of their coordinator (#34430). The coordinator ends its
// own turn while they work and is woken when one posts to it. The zero value is ready to use.
type Working struct {
	mu      sync.Mutex
	rosters map[string]workingRoster // by the path of members.json
}

// workingRoster is what one read of members.json said.
type workingRoster struct {
	file    os.FileInfo
	workers []workingWorker
}

// workingWorker is a worker in a turn. since is when the roster that first said so was written.
type workingWorker struct {
	name, conversation string
	since              time.Time
}

// Tasks are the workers of conversation's Swarm that work at now, as tasks in their names' order. agy writes
// members.json only when a member changes state, so a worker stays listed as working there when its agy was killed or
// its turn failed. Such a worker counts until it showed no sign of life for quiet: neither the roster that put it to
// work nor a write to its own conversation. A conversation with no Swarm costs one lstat, an unchanged roster is not
// read again.
func (w *Working) Tasks(root, conversation string, now time.Time, quiet time.Duration) []proto.BackgroundTask {
	if root == "" || !ValidConversationID(conversation) {
		return nil
	}
	var tasks []proto.BackgroundTask
	for _, worker := range w.roster(root, conversation, now) {
		if alive := now.Add(-quiet); worker.since.Before(alive) && !wroteSince(root, worker.conversation, alive) {
			continue
		}
		tasks = append(tasks, proto.BackgroundTask{
			ID:          proto.BackgroundTaskID(conversation + "/swarm/" + worker.name),
			Kind:        proto.BackgroundTaskKindAgent,
			Description: worker.name,
			StartedAt:   worker.since,
		})
	}
	return tasks
}

// roster is the working workers members.json lists, from the last read of it while the file is the same.
func (w *Working) roster(root, conversation string, now time.Time) []workingWorker {
	path := filepath.Join(root, "brain", conversation, filepath.FromSlash(swarmDirRel), swarmMembersFile)
	info, err := os.Lstat(path)
	w.mu.Lock()
	defer w.mu.Unlock()
	last, known := w.rosters[path]
	if err != nil {
		delete(w.rosters, path)
		return nil
	}
	if known && os.SameFile(info, last.file) && info.Size() == last.file.Size() &&
		info.ModTime().Equal(last.file.ModTime()) && now.Sub(info.ModTime()) > rosterSettled {
		return last.workers
	}
	raw, ok := readMembers(root, conversation)
	if !ok {
		delete(w.rosters, path)
		return nil
	}
	var roster rawSwarmRoster
	if json.Unmarshal(raw, &roster) != nil {
		return last.workers // agy is writing it: what it said before holds until it can be read
	}
	next := workingRoster{file: info}
	for _, name := range slices.Sorted(maps.Keys(roster.Members)) {
		member := roster.Members[name]
		if member.Role != "worker" || strings.TrimSpace(name) == "" ||
			MemberState(member.Phase, member.WakeMode, member.Killed) != proto.SwarmMemberStateWorking {
			continue
		}
		shown, _ := truncateUTF8(name, workerNameMaxLen)
		worker := workingWorker{name: shown, conversation: strings.TrimSpace(member.ConversationID), since: info.ModTime()}
		if i := slices.IndexFunc(last.workers, func(o workingWorker) bool {
			return o.name == worker.name && o.conversation == worker.conversation
		}); i >= 0 {
			worker.since = last.workers[i].since
		}
		next.workers = append(next.workers, worker)
	}
	if w.rosters == nil || !known && len(w.rosters) >= workingRostersMax {
		w.rosters = make(map[string]workingRoster)
	}
	w.rosters[path] = next
	return next.workers
}

// readMembers reads members.json inside the conversation's verified brain directory.
func readMembers(root, conversation string) ([]byte, bool) {
	brain, err := OpenBrainDir(root, conversation)
	if err != nil {
		return nil, false
	}
	defer brain.Close()
	swarmRoot, err := openSwarmRoot(brain)
	if err != nil {
		return nil, false
	}
	defer swarmRoot.Close()
	raw, exists, oversized := readRegularCapped(swarmRoot, swarmMembersFile, swarmMembersMaxBytes)
	return raw, exists && !oversized
}

// wroteSince: a worker's conversation was written at or after since. These are the files the Antigravity companion
// takes for a worker's progress too (integrations/antigravity/src/work-progress.ts writtenAt).
func wroteSince(root, conversation string, since time.Time) bool {
	if !ValidConversationID(conversation) {
		return false
	}
	logs := filepath.Join(root, "brain", conversation, systemGeneratedDir, "logs")
	database := filepath.Join(root, "conversations", conversation+".db")
	for _, path := range []string{database + "-wal", database,
		filepath.Join(logs, "transcript.jsonl"), filepath.Join(logs, "transcript_full.jsonl")} {
		if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() && !info.ModTime().Before(since) {
			return true
		}
	}
	return false
}
