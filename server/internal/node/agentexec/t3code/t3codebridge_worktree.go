package t3code

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/localpath"
	"github.com/nwverse/persona/server/internal/rpc"
)

// Git linked worktrees (docs/integrations/engines.md "T3 Code"). Persona's concurrent tasks often run in an external
// Git linked worktree created beside, not under, a registered T3 project's workspace root (for example
// `~/workspace/task-<id>` attached to a repo at `~/workspace/app`). A path-prefix match against `t3_project_list`
// misses such a directory even though T3 Code's `t3_thread_launch` accepts
// `workspaceStrategy: {type: "existing_worktree", worktreePath}` for any worktree Git lists for that project.
//
// Resolution stays zero-overhead for direct project folders:
//   - First match `cwd` directly against T3 projects by path prefix (deepest root wins), and retry with symlinks
//     resolved only on a miss.
//   - If still unmatched, inspect whether `cwd` is inside a Git linked worktree (`--show-toplevel`, `--git-dir`,
//     `--git-common-dir`, without `--path-format=absolute` so Git < 2.31 works), derive the main checkout root from
//     the common `.git` directory, and match that root against T3 projects.
//   - When matched through a linked worktree, record its top-level checkout path as `worktreePath` so the launch binds
//     that existing worktree via `t3_thread_launch` instead of running in the project root.
//
// Because `t3_thread_list` does not carry `worktreePath`, the bridge reads each thread's `worktreePath` read-only from
// T3 Code's state database (`orchestration_v2_projection_threads`), cached by the thread list's ids and update times,
// and keeps the path Persona launched a thread in until T3 Code lists and records it.

// t3codeWorktreeGitTimeout bounds read-only `git rev-parse` calls during workspace resolution.
const t3codeWorktreeGitTimeout = 5 * time.Second

// t3codeWorktreeQuery lists every non-deleted thread that has a non-empty worktreePath in T3 Code's state database.
const t3codeWorktreeQuery = `SELECT thread_id AS threadId, ` +
	`COALESCE(json_extract(payload_json, '$.worktreePath'), '') AS worktreePath ` +
	`FROM orchestration_v2_projection_threads ` +
	`WHERE deleted_at IS NULL AND thread_id IS NOT NULL ` +
	`AND CASE WHEN json_valid(payload_json) THEN json_type(payload_json, '$.worktreePath') = 'text' ELSE 0 END`

// t3codeWorktreeRead caches the last read of thread worktree paths from T3 Code's state database, used by refresh only.
type t3codeWorktreeRead struct {
	key    string
	paths  map[string]string
	failed string
}

// t3codeRememberedWorktree is the worktree path Persona launched a thread in, kept until T3 Code lists the thread and
// its state database reports it (or the thread disappears from a complete list).
type t3codeRememberedWorktree struct {
	path   string
	listed bool
}

// resolveWorkspace resolves cwd to its T3 project. Direct project paths return worktreePath == "" without invoking Git.
// A directory outside every project root that sits inside a Git linked worktree whose main checkout is held by a T3
// project returns that project and the linked worktree's top-level path. Non-Git folders and repos outside every T3
// project return ok == false.
func (b *t3codeBridge) resolveWorkspace(ctx context.Context, cwd string) (project t3codeProject, worktreePath string, ok bool) {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return t3codeProject{}, "", false
	}
	cleaned := filepath.Clean(cwd)
	b.mu.Lock()
	projects := make([]t3codeProject, 0, len(b.projects))
	for _, p := range b.projects {
		projects = append(projects, p)
	}
	b.mu.Unlock()
	// Direct path-prefix match first (zero git subprocess overhead); retry with symlinks resolved on miss.
	if p, ok := matchT3CodeProject(projects, cleaned, false); ok {
		return p, "", true
	}
	if p, ok := matchT3CodeProject(projects, cleaned, true); ok {
		return p, "", true
	}
	wtRoot, mainRoot, isLinked := t3codeLinkedWorktree(ctx, cleaned)
	if !isLinked {
		return t3codeProject{}, "", false
	}
	if p, ok := matchT3CodeProject(projects, mainRoot, false); ok {
		return p, wtRoot, true
	}
	if p, ok := matchT3CodeProject(projects, mainRoot, true); ok {
		return p, wtRoot, true
	}
	return t3codeProject{}, "", false
}

// matchT3CodeProject finds the T3 project whose workspace root is the deepest ancestor of target (or target itself).
// Containment is delegated to localpath.Within (cleaned, separator-safe, extended-path stripped, and case-insensitive
// on Windows). When resolveLinks is true, both target and each project root are normalized through
// localpath.EvalPathLinks.
func matchT3CodeProject(projects []t3codeProject, target string, resolveLinks bool) (t3codeProject, bool) {
	target = strings.TrimSpace(target)
	if target == "" {
		return t3codeProject{}, false
	}
	candidate := filepath.Clean(localpath.StripWinExtendedPath(target))
	if resolveLinks {
		resolved, err := localpath.EvalPathLinks(candidate)
		if err != nil {
			return t3codeProject{}, false
		}
		candidate = filepath.Clean(localpath.StripWinExtendedPath(resolved))
	}
	var best t3codeProject
	bestLen := -1
	for _, p := range projects {
		if p.ID == "" {
			continue
		}
		root := strings.TrimSpace(p.WorkspaceRoot)
		if root == "" {
			continue
		}
		root = filepath.Clean(localpath.StripWinExtendedPath(root))
		if resolveLinks {
			if resolved, err := localpath.EvalPathLinks(root); err == nil {
				root = filepath.Clean(localpath.StripWinExtendedPath(resolved))
			}
		}
		if !localpath.Within(candidate, root) {
			continue
		}
		if len(root) > bestLen || (len(root) == bestLen && (best.ID == "" || p.ID < best.ID)) {
			best, bestLen = p, len(root)
		}
	}
	return best, best.ID != ""
}

// t3codeLinkedWorktree inspects dir with Git to report whether it sits inside a Git linked worktree. When it does, it
// returns the linked worktree's top-level directory and the main checkout's root directory (parent of the common `.git`
// directory). Regular repositories, bare repositories, non-Git directories, and errors return ok == false.
func t3codeLinkedWorktree(ctx context.Context, dir string) (worktreeRoot, mainRoot string, ok bool) {
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return "", "", false
	}
	gctx, cancel := context.WithTimeout(ctx, t3codeWorktreeGitTimeout)
	defer cancel()
	// Avoid --path-format=absolute: Git < 2.31 echoes the flag literally instead of resolving paths.
	cmd := exec.CommandContext(gctx, "git", "-C", dir, "rev-parse", "--show-toplevel", "--git-dir", "--git-common-dir")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return "", "", false
	}
	lines := strings.Split(strings.TrimRight(stdout.String(), "\r\n"), "\n")
	if len(lines) != 3 {
		return "", "", false
	}
	top := t3codeResolveGitPath(dir, lines[0])
	gitDir := t3codeResolveGitPath(dir, lines[1])
	commonDir := t3codeResolveGitPath(dir, lines[2])
	if top == "" || gitDir == "" || commonDir == "" {
		return "", "", false
	}
	// A linked worktree has its own per-worktree gitdir (<common>/worktrees/<name>), distinct from commonDir.
	if localpath.SameDir(gitDir, commonDir) {
		return "", "", false
	}
	// Standard non-bare repositories keep their common git dir at `<mainRoot>/.git`.
	if filepath.Base(commonDir) != ".git" {
		return "", "", false
	}
	mainRoot = filepath.Dir(commonDir)
	if mainRoot == "" || mainRoot == commonDir || localpath.SameDir(top, mainRoot) {
		return "", "", false
	}
	return top, mainRoot, true
}

// t3codeResolveGitPath turns a path emitted by `git rev-parse` (which may use forward slashes and be relative to base)
// into a cleaned absolute OS path with existing symlinks resolved when possible.
func t3codeResolveGitPath(base, raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	p = filepath.FromSlash(p)
	if !filepath.IsAbs(p) {
		p = filepath.Join(base, p)
	}
	p = filepath.Clean(p)
	if resolved, err := localpath.EvalPathLinks(p); err == nil {
		return filepath.Clean(resolved)
	}
	return p
}

// errT3CodeWorktreeUnsupported refuses launching a thread in an external Git linked worktree when the running T3 Code
// server does not advertise `workspaceStrategy` on `t3_thread_launch`, rather than silently starting in the project root.
func errT3CodeWorktreeUnsupported() error {
	return &rpc.Error{
		Code:    "unsupported",
		Message: "unsupported: 当前 T3 Code 版本不支持在外部 Git worktree 启动线程（t3_thread_launch 缺少 workspaceStrategy），请升级 T3 Code 或在主项目目录启动",
	}
}

// rememberWorktreeLocked records the worktree path Persona launched th in so its row reflects the worktree even before
// T3 Code's state database is read or on servers without a readable state database. b.mu held.
func (b *t3codeBridge) rememberWorktreeLocked(th t3codeThreadListed) {
	if th.worktreePath != "" && th.ThreadID != "" {
		b.worktrees[th.ThreadID] = &t3codeRememberedWorktree{path: th.worktreePath}
	}
}

// threadWorktrees reads each listed thread's worktreePath from T3 Code's state database (if known and readable),
// caching the result until the thread list's ids or update times change. A read failure logs once and falls back safely.
func (b *t3codeBridge) threadWorktrees(ctx context.Context, threads []t3codeThreadListed) map[string]string {
	if b.stateDB == "" || len(threads) == 0 {
		return nil
	}
	var key strings.Builder
	for _, th := range threads {
		key.WriteString(th.ThreadID + "\x1f" + th.UpdatedAt + "\n")
	}
	k := key.String()
	if k == b.worktreeDB.key {
		return b.worktreeDB.paths
	}
	b.worktreeDB.key = k
	m, err := t3codeThreadWorktrees(ctx, b.stateDB)
	if err != nil {
		if msg := err.Error(); msg != b.worktreeDB.failed {
			b.worktreeDB.failed = msg
			if b.logf != nil {
				b.logf("t3code bridge: reading thread worktree paths: %v", err)
			}
		}
		return b.worktreeDB.paths
	}
	b.worktreeDB.paths, b.worktreeDB.failed = m, ""
	return m
}

// t3codeThreadWorktrees reads non-empty worktreePath values for active threads from T3 Code's state database db.
func t3codeThreadWorktrees(ctx context.Context, db string) (map[string]string, error) {
	if _, err := os.Stat(db); err != nil {
		return nil, err
	}
	var rows []struct {
		ThreadID     string `json:"threadId"`
		WorktreePath string `json:"worktreePath"`
	}
	if err := querySQLite(ctx, db, t3codeWorktreeQuery, &rows); err != nil {
		return nil, err
	}
	out := make(map[string]string, len(rows))
	for _, r := range rows {
		tid := strings.TrimSpace(r.ThreadID)
		wt := strings.TrimSpace(r.WorktreePath)
		if tid == "" || wt == "" {
			continue
		}
		out[tid] = filepath.Clean(wt)
	}
	return out, nil
}
