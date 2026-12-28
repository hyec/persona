package node

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	filelocal "github.com/nwverse/persona/server/internal/node/machineops/local"
	"github.com/nwverse/persona/server/internal/node/machineops/local/machinefile"
	"github.com/nwverse/persona/server/internal/node/nodekit"
	"github.com/nwverse/persona/server/internal/node/workspace"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

// maxFileBytes caps what the phone can pull in one request: a bigger text file comes in pages (`offset`, `next`).
const maxFileBytes = filelocal.MaxFileBytes

type fileReadDependencies = filelocal.FileReadDeps

// FileContent is a file read for the phone's file viewer (paths mentioned in a conversation).
type FileContent = filelocal.FileContent

type fileReadHost struct{ n *Node }

func (h fileReadHost) ResolvePath(path, cwd string) string               { return h.n.resolvePath(path, cwd) }
func (h fileReadHost) StatSafe(path string) (string, os.FileInfo, error) { return h.n.statSafe(path) }
func (h fileReadHost) ExplainDenied(path string, err error) error {
	return explainDenied(path, h.n.home, err)
}
func (h fileReadHost) FileChangedError() error { return errFileChanged }

// resolvePath turns a path as the conversation wrote it into one on this machine: ~ is the home, a relative path is
// in cwd. "" when there is nothing to resolve it against. Path bytes are kept intact (#4567).
func (n *Node) resolvePath(path, cwd string) string {
	return nodekit.ResolveExactPath(path, n.home, cwd)
}

// readFile reads a file for the phone's viewer, delegating paging, virtual/sysfs handling and UTF-8
// boundary rules to machineops/local.ReadFile while keeping the node's path guard.
func (n *Node) readFile(path, cwd string, offset int64, stream bool) (*FileContent, error) {
	return filelocal.ReadFile(fileReadHost{n: n}, n.fileReadDeps, path, cwd, offset, stream)
}

// maxStatPaths bounds one fs.stat: a page of conversation mentions a few dozen paths at most.
const maxStatPaths = filelocal.MaxStatPaths

// PathStat is whether a path mentioned in a conversation is there on this machine: file, dir, device (a block or
// character device, socket or pipe — something that exists but is not a file the panel can open), denied (macOS keeps
// the folder from personad; opening it explains what to do) or missing (also: not resolvable, iCloud Drive).
type PathStat struct {
	Path string `json:"path"` // as asked
	Kind string `json:"kind"` // with detail also "link": a symlink whose target is not there (LinkBroken)
	Size int64  `json:"size,omitempty"`
	// MissingConfirmed distinguishes a filesystem result from a timeout or a hidden path.
	MissingConfirmed bool `json:"missing_confirmed,omitempty"`

	// With detail (the Info sheet, files_info.go): permission bits as chmod takes them, owner and group names (numbers
	// when unknown), the times the system keeps, a folder's item count, and for a symlink what it says, the real path
	// it leads to and whether that is missing. Absent where the platform has no such thing.
	Mode       *int       `json:"mode,omitempty"`
	Owner      string     `json:"owner,omitempty"`
	Group      string     `json:"group,omitempty"`
	ModTime    *time.Time `json:"mtime,omitempty"`
	ChangeTime *time.Time `json:"ctime,omitempty"`
	BirthTime  *time.Time `json:"birthtime,omitempty"`
	Items      *int       `json:"items,omitempty"`
	ItemsMore  bool       `json:"items_more,omitempty"`
	Symlink    bool       `json:"symlink,omitempty"`
	LinkTarget string     `json:"link_target,omitempty"`
	LinkReal   string     `json:"link_real,omitempty"`
	LinkBroken bool       `json:"link_broken,omitempty"`
	Mime       string     `json:"mime,omitempty"` // a regular file's type, as file.read would give it
}

// statPaths answers fs.stat: the phone links only the paths that are there (a path in a message may be another
// machine's, or gone). Secrets and iCloud Drive count as missing (pathguard.go). detail: the Info sheet's fields too.
func (n *Node) statPaths(paths []string, cwd string, detail ...bool) []PathStat {
	stat := (*Node).statPath
	if len(detail) > 0 && detail[0] {
		stat = (*Node).statDetail
	}
	return n.statPathsWith(paths, cwd, filelocal.DefaultStatTimeout, stat)
}

func (n *Node) statPathsWith(paths []string, cwd string, timeout time.Duration, stat func(*Node, string, string) PathStat) []PathStat {
	return filelocal.StatPathsBounded(
		paths,
		timeout,
		func(asked string) PathStat { return PathStat{Path: asked, Kind: "missing"} },
		func(asked string) PathStat { return stat(n, asked, cwd) },
	)
}

func (n *Node) statPath(asked, cwd string) PathStat {
	s := PathStat{Path: asked, Kind: "missing"}
	p := n.resolvePath(asked, cwd)
	if p == "" {
		return s
	}
	_, st, err := n.statSafe(p)
	switch {
	case err == nil:
		s.Kind = workspace.PathKindOf(st.Mode(), st.IsDir())
		if s.Kind == "file" {
			s.Size = st.Size()
		}
	case errors.Is(err, fs.ErrPermission):
		s.Kind = "denied"
	case errors.Is(err, fs.ErrNotExist):
		s.MissingConfirmed = true
	}
	return s
}

// readMissing is workspace.ReadMissing under the root's name for it.
func readMissing(err error) error { return workspace.ReadMissing(err) }

// readBoundary maps off-limits secret-path refusals to CodeMachineFileBoundary at the RPC boundary
// so the hub answers 403 Forbidden instead of 502 Bad Gateway while internal callers keep errOffLimits.
func readBoundary(err error) error {
	if errors.Is(err, errOffLimits) {
		return &rpc.Error{Code: proto.CodeMachineFileBoundary, Message: err.Error()}
	}
	return err
}

// fileRevision is workspace.FileRevision for root callers outside this slice.
func fileRevision(st os.FileInfo) string { return workspace.FileRevision(st) }

// explainDenied turns macOS refusing a protected folder into what to do about it; other errors pass through. Who has
// to be given Full Disk Access depends on what started this node (launchedVia).
func explainDenied(path, home string, err error) error {
	if !errors.Is(err, fs.ErrPermission) {
		return err
	}
	exe, _ := os.Executable()
	via := launchedVia(os.Getenv)
	return machinefile.ExplainDeniedFor(path, home, via, fullDiskAccessProgram(via, home, os.Getenv("XPC_SERVICE_NAME"), exe), err)
}

// DirEntry is one row of the phone's file tree.
type DirEntry = filelocal.DirEntry

const maxDirEntries = filelocal.MaxDirEntries

// resolveDir turns a listing request's path (empty: cwd, ~/, relative to cwd) into the clean path shown to the app and
// the real path behind it, refused when the path guard says so.
func (n *Node) resolveDir(path, cwd string) (shown, real string, err error) {
	path = n.expandPath(path, cwd)
	if path == "" {
		return "", "", fmt.Errorf("empty path")
	}
	real, err = n.realPath(absPath(path))
	if err != nil {
		return "", "", explainDenied(path, n.home, err)
	}
	return path, real, nil
}

// expandPath turns a path as the app gives it (~/…, relative to cwd, empty for cwd itself) into a clean one; "" when
// there is nothing to go by. Links are not followed. Path bytes are kept intact (#4567).
func (n *Node) expandPath(path, cwd string) string {
	return nodekit.ExpandExactPath(path, n.home, cwd)
}

// listDir lists a directory for the file tree in treeOrder. A folder over maxDirEntries keeps the first maxDirEntries in
// that order, so the order is decided on every entry before the cap; only the kept ones pay for a stat (e.Info).
func (n *Node) listDir(path, cwd string) (map[string]any, error) {
	path, real, err := n.resolveDir(path, cwd)
	if err != nil {
		return nil, err
	}
	return n.dirEntries(path, real, "")
}

// listTaskDir uses the existing path guard and lists only entries that resolve inside the selected directory.
func (n *Node) listTaskDir(path, cwd string) (map[string]any, error) {
	if !filepath.IsAbs(cwd) {
		return nil, os.ErrPermission
	}
	_, root, err := n.resolveDir("", cwd)
	if err != nil {
		return nil, err
	}
	shown, real, err := n.resolveDir(path, cwd)
	if err != nil {
		return nil, err
	}
	if !machinefile.WithinTaskDirectory(root, real) {
		return nil, os.ErrPermission
	}
	return n.dirEntries(shown, real, root)
}

func withinTaskDirectory(root, real string) bool {
	return machinefile.WithinTaskDirectory(root, real)
}

func (n *Node) dirEntries(path, real, taskRoot string) (map[string]any, error) {
	ents, err := os.ReadDir(real)
	if err != nil {
		return nil, explainDenied(path, n.home, err)
	}
	if taskRoot != "" {
		ents = slices.DeleteFunc(ents, func(e os.DirEntry) bool {
			entry := filepath.Join(real, e.Name())
			if e.Type()&os.ModeSymlink != 0 {
				resolved, err := n.realPath(entry)
				return err != nil || !machinefile.WithinTaskDirectory(taskRoot, resolved)
			}
			return n.offLimitsResolved(entry) != nil || (!e.IsDir() && !e.Type().IsRegular())
		})
	}
	list, truncated := filelocal.BuildDirListing(real, ents, n.statSafe, isLinkLoopErr, markIgnored)
	return map[string]any{"path": path, "entries": list, "truncated": truncated}, nil
}

func isLinkLoopErr(err error) bool { return errors.Is(err, errTooManyLinks) }

type treeEntry struct {
	e os.DirEntry
}

func (n *Node) treeOrder(real string, ents []os.DirEntry) []treeEntry {
	ordered := filelocal.OrderDirEntries(real, ents, n.statSafe, isLinkLoopErr)
	out := make([]treeEntry, len(ordered))
	for i, item := range ordered {
		out[i] = treeEntry{e: item.Entry()}
	}
	return out
}
