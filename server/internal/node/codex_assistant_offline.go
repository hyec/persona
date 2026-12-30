package node

import (
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/identity"
	"github.com/nwverse/persona/server/internal/node/agentexec/codex/codexdesktop"
	"github.com/nwverse/persona/server/internal/node/agentexec/codex/codexhome"
	nodeassistant "github.com/nwverse/persona/server/internal/node/assistant"
	"github.com/nwverse/persona/server/internal/node/sessionexec/record"
)

const codexAssistantRetry = 5 * time.Second

var errAssistantDirectoryUnverified = errors.New("the current manager cannot verify the assistant directory")

type codexAssistantMiss struct {
	source  codexSource
	manager *string
	until   time.Time
}

func (n *Node) resolvedCodexAssistantDir(id, storedCwd string, pass *codexRound) string {
	if storedCwd != "" {
		if n.ownedCodexAssistantDir(storedCwd, n.assistantManagerID.Load(), pass.rolloutFacts().files()) != "" {
			return storedCwd
		}
		return ""
	}
	if n.state == nil || n.codices == nil || !validID(id) || n.sessionListingPending.Load() {
		return ""
	}
	current, ok := n.state.get(id)
	if !ok || !current.canRestoreCodexAssistant() {
		return ""
	}
	if current.Cwd != "" {
		return n.resolvedCodexAssistantDir(id, current.Cwd, pass)
	}
	manager := n.assistantManagerID.Load()
	if manager != nil && *manager == "" || manager == nil && n.sessionScope == nil {
		return ""
	}
	source, _ := n.codexSource(id)
	registry := n.codices
	registry.mu.Lock()
	miss, cached := registry.assistantMisses.get(id)
	registry.mu.Unlock()
	if cached && miss.source == source && miss.manager == manager && time.Now().Before(miss.until) {
		return ""
	}

	rollout := n.offlineCodexAssistantSource(id, source, pass.rolloutFacts())
	cwd := n.verifiedCodexAssistantDir(id, rollout, manager, pass)
	if cwd == "" {
		if !pass.rolloutFacts().homeUnavailable(rollout.home) && (rollout.home != "" || pass == nil || len(pass.rollouts.unavailableHomes) == 0) {
			registry.mu.Lock()
			registry.assistantMisses.put(id, codexAssistantMiss{source, manager, time.Now().Add(codexAssistantRetry)})
			registry.mu.Unlock()
		}
		return ""
	}
	if source.home == "" && n.registerCanonicalCodex(rollout.home, rollout.thread, rollout.path) != id {
		return ""
	}
	return n.state.reuseCodexDirectory(id, cwd, current.CreationID, current.Incarnation, current.TodoCreationID, manager, n.assistantManagerID.Load)
}

func (n *Node) checkAssistantDir(cwd string, manager *string) error {
	cwd = stripWinExtendedPath(cwd)
	if !filepath.IsAbs(cwd) || manager != nil && *manager == "" {
		return errAssistantDirectoryUnverified
	}
	real := sessionScopePathIn(cwd, nil)
	if !n.sessionScopeAllows(real) ||
		(identity.IsAssistantDir(cwd) || identity.IsAssistantDir(real)) && n.ownedCodexAssistantDir(cwd, manager, nil) == "" {
		return errAssistantDirectoryUnverified
	}
	return nil
}

func (n *Node) checkLiveAssistantDir(ref nodeassistant.Ref) error {
	idn, ok := n.Assistants().Read(ref)
	if !ok || !idn.Alive {
		return nil
	}
	manager := n.assistantManagerID.Load()
	if manager != nil && *manager == "" {
		return errAssistantDirectoryUnverified
	}
	if idn.Agent == "codex" || manager != nil && identity.IsAssistantDir(idn.Cwd) {
		return n.checkAssistantDir(idn.Cwd, manager)
	}
	return nil
}

func (n *Node) codexAssistantResumeDir(id string, st sessionState) (string, error) {
	cwd := st.Cwd
	if cwd == "" {
		cwd = n.resolvedCodexAssistantDir(id, st.Cwd, nil)
	}
	return cwd, n.checkAssistantDir(cwd, n.assistantManagerID.Load())
}

func (v sessionState) canRestoreCodexAssistant() bool {
	return record.NewCodexRestoreCheck(
		v.Pane, v.PersonaTab, v.OrcaTerminal != nil, v.OrcaBackendWorkspace, v.RuntimeAssistant,
		v.EngineRuntime, v.LaunchTranscript, v.RemoteAgent, v.ExternalResume, v.IsSubagent,
		v.SegmentRetired, v.SideOf, v.RoundForkOf, v.Launcher,
	).Allows()
}

func (n *Node) offlineCodexAssistantSource(id string, src codexSource, pass *rolloutRound) codexSource {
	if src.home != "" {
		src.path = rolloutPathIn(src.home, src.thread, pass)
		return src
	}
	if !strings.HasPrefix(id, "c0de-") {
		src.home = n.legacyCodexHome()
		src.thread = id
		src.path = rolloutPathIn(src.home, id, pass)
		return src
	}
	if path := n.oldCodexTranscriptIn(id, pass); path != "" {
		for _, home := range n.codexInventory().Homes {
			if codexhome.AssistantRolloutIn(home, path) {
				meta, _ := metaOfIn(home, path, pass)
				return codexSource{home: home, thread: meta.threadID, path: path}
			}
		}
	}
	return src
}

func (n *Node) codexAssistantResumeSource(id string, pass *rolloutRound) (codexSource, bool) {
	if n.codices == nil || !validID(id) || n.codexBlocked(id) {
		return codexSource{}, false
	}
	src, known := n.codexSource(id)
	if known {
		if path, err := resolveCodexRolloutPath(src.path, pass.files()); err == nil {
			src.path = path
		} else {
			src.path = rolloutPathIn(src.home, src.thread, pass)
		}
	} else {
		src = n.offlineCodexAssistantSource(id, src, pass)
	}
	if src.home == "" || !rolloutUUID(src.thread) || !n.codices.matchesSourceID(id, src) ||
		!codexhome.AssistantRolloutIn(src.home, src.path) || !n.scopedTranscript(src.path) {
		return codexSource{}, false
	}
	if info, err := pass.files().stat(src.path); err != nil || !info.Mode().IsRegular() ||
		rolloutThreadIDIn(src.home, src.path, pass) != src.thread {
		return codexSource{}, false
	}
	if n.registerCanonicalCodex(src.home, src.thread, src.path) != id {
		return codexSource{}, false
	}
	return src, true
}

func (n *Node) verifiedCodexAssistantDir(id string, src codexSource, manager *string, pass *codexRound) string {
	if src.path == "" || !n.codices.matchesSourceID(id, src) || n.codexBlocked(id) ||
		filepath.Base(filepath.Dir(src.path)) == "archived_sessions" ||
		!sessionScopeWithin(filepath.Join(src.home, "sessions"), src.path) || !n.scopedTranscript(src.path) {
		return ""
	}
	if info, err := pass.rolloutFacts().files().stat(src.path); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	meta, ok := readRolloutMeta(src.path)
	if !ok || !meta.valid || meta.threadID != src.thread || meta.sub {
		return ""
	}
	// Backfilling a stored directory uses the current link target.
	cwd := n.ownedCodexAssistantDir(meta.cwd, manager, nil)
	if cwd == "" {
		return ""
	}
	origin := codexdesktop.ReadOriginNow(src.path)
	if origin.Originator() != codexAssistantClient || origin.CLI() || origin.Source() == "cli" || origin.Source() == "tui" ||
		origin.Exec() || origin.Guardian() || origin.Sub() || origin.AgentCreated() || desktopOriginThread(origin, src, pass) {
		return ""
	}
	if n.codexAssistantOwnedElsewhere(id, src) {
		return ""
	}
	return cwd
}

func (n *Node) ownedCodexAssistantDir(cwd string, manager *string, pass *listFS) string {
	cwd = stripWinExtendedPath(cwd)
	if !filepath.IsAbs(cwd) || manager != nil && *manager == "" {
		return ""
	}
	cwd = filepath.Clean(cwd)
	real := sessionScopePathIn(cwd, pass)
	managerID := ""
	if manager != nil {
		managerID = *manager
	}
	if n.sessionScope != nil {
		if !sessionScopeWithinIn(n.sessionScope.dir, real, pass) {
			return ""
		}
		if identity.IsAssistantDir(real) && (managerID == "" || identity.IsAssistantDirOf(real, managerID)) {
			return real
		}
		if cwd == filepath.Clean(n.sessionScope.dir) && identity.IsAssistantDir(cwd) &&
			(managerID == "" || identity.IsAssistantDirOf(cwd, managerID)) {
			return cwd
		}
		return ""
	}
	root := filepath.Dir(real)
	if filepath.Base(root) == identity.TracksDirName(managerID) {
		root = filepath.Dir(root)
	}
	if identity.IsAssistantDirOf(cwd, managerID) && identity.IsAssistantDirOf(real, managerID) {
		dataDir := n.dir
		if dataDir == "" {
			dataDir = identity.DataDir(n.home)
		}
		if root == sessionScopePathIn(dataDir, pass) {
			return cwd
		}
	}
	return ""
}

func (n *Node) codexAssistantOwnedElsewhere(id string, src codexSource) bool {
	n.mu.Lock()
	_, agent := n.panes.View().AgentOK(id)
	proc := n.processes.Has(id)
	cachedPath := n.localTranscripts.Paths().Path(id)
	n.mu.Unlock()
	if agent || proc || n.paneOf(id) != "" || n.externalStarts.has(id) ||
		isClaudeTranscript(cachedPath, id) || n.isRoundFork(id) {
		return true
	}
	if _, _, known := n.runtimes.belongs(id); known || n.runtimes.codexThreads()[src.thread].session != "" {
		return true
	}
	n.codices.mu.Lock()
	held := n.codices.liveRollouts[id] != ""
	n.codices.mu.Unlock()
	if _, _, err := n.codexSourceOwner(src); held || !errors.Is(err, errCodexNoOwner) {
		return true
	}
	return n.codexWriterLockHeldIn(src, nil) || n.codexHeldNow(src.path) || len(n.globProjects("*", id+".jsonl")) > 0
}
