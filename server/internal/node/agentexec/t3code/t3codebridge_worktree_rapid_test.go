package t3code

import (
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/localpath"
	"pgregory.net/rapid"
)

// Property tests for the T3 Code workspace path gate (matchT3CodeProject and its localpath.Within containment check),
// covering deepest-root selection, sibling-prefix boundaries, deterministic tie-breaking, redundant-separator cleaning,
// filesystem root matching, and Windows extended-length prefix length consistency. No time.Sleep.

func drawPathSegment(t *rapid.T, label string) string {
	return rapid.StringMatching(`[a-zA-Z0-9][a-zA-Z0-9._-]{0,11}`).Draw(t, label)
}

func drawAbsPathSegments(t *rapid.T, label string, minLen, maxLen int) []string {
	n := rapid.IntRange(minLen, maxLen).Draw(t, label+"_len")
	segs := make([]string, n)
	for i := range n {
		segs[i] = drawPathSegment(t, label+"_seg")
	}
	return segs
}

func joinAbsPath(segs []string) string {
	sep := string(filepath.Separator)
	if runtime.GOOS == "windows" {
		if len(segs) == 0 {
			return `C:\`
		}
		return filepath.Join(append([]string{`C:\`}, segs...)...)
	}
	if len(segs) == 0 {
		return sep
	}
	return sep + filepath.Join(segs...)
}

func decorateWithNoise(t *rapid.T, clean string, label string) string {
	sep := string(filepath.Separator)
	parts := strings.Split(clean, sep)
	var b strings.Builder
	if runtime.GOOS == "windows" {
		// Keep drive prefix intact, insert redundant separators / "." / "sub/.." after it.
		vol := filepath.VolumeName(clean)
		b.WriteString(vol)
		rest := strings.TrimPrefix(clean[len(vol):], sep)
		if rest == "" {
			b.WriteString(sep)
			if rapid.Bool().Draw(t, label+"_extra_root_sep") {
				b.WriteString(sep)
			}
			return b.String()
		}
		parts = strings.Split(rest, sep)
	} else if len(parts) > 0 && parts[0] == "" {
		b.WriteString(sep)
		parts = parts[1:]
	}
	for _, seg := range parts {
		if seg == "" {
			continue
		}
		if rapid.Bool().Draw(t, label+"_dup_sep") {
			b.WriteString(sep)
		}
		if rapid.Bool().Draw(t, label+"_dot") {
			b.WriteString("." + sep)
		}
		if rapid.Bool().Draw(t, label+"_detour") {
			b.WriteString("tmp_detour" + sep + ".." + sep)
		}
		b.WriteString(seg)
		b.WriteString(sep)
	}
	out := b.String()
	if !rapid.Bool().Draw(t, label+"_keep_trailing_sep") && len(out) > len(sep) {
		out = strings.TrimRight(out, sep)
	}
	if runtime.GOOS != "windows" && out == "" {
		return sep
	}
	return out
}

func TestRapidMatchT3CodeProjectDeepestRootAndOrderIndependence(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		targetSegs := drawAbsPathSegments(t, "target", 0, 6)
		targetClean := joinAbsPath(targetSegs)
		targetRaw := decorateWithNoise(t, targetClean, "target_noise")

		// Generate a mix of ancestor roots (including optional fs root), sibling-prefix decoys,
		// unrelated paths, empty/whitespace roots, and empty-ID rows.
		n := rapid.IntRange(1, 14).Draw(t, "num_projects")
		projects := make([]t3codeProject, 0, n)
		var bestDepth int = -1
		var bestID string
		var hasMatch bool

		for i := range n {
			id := rapid.StringMatching(`proj-[a-z0-9]{1,8}`).Draw(t, "id")
			kind := rapid.IntRange(0, 5).Draw(t, "kind")
			var rootRaw string
			var rootClean string
			var matchable bool
			var depth int

			switch kind {
			case 0: // Ancestor of target (0 == fs root, len(targetSegs) == exact target).
				d := rapid.IntRange(0, len(targetSegs)).Draw(t, "anc_depth")
				rootClean = joinAbsPath(targetSegs[:d])
				rootRaw = decorateWithNoise(t, rootClean, "anc_noise")
				if rapid.Bool().Draw(t, "anc_pad_space") {
					rootRaw = "  " + rootRaw + "\t"
				}
				matchable = true
				depth = d
			case 1: // Sibling-prefix decoy: append suffix to last segment of a non-empty ancestor.
				if len(targetSegs) == 0 {
					rootClean = joinAbsPath([]string{drawPathSegment(t, "sib_root")})
				} else {
					d := rapid.IntRange(1, len(targetSegs)).Draw(t, "sib_depth")
					sib := slices.Clone(targetSegs[:d])
					suffix := rapid.StringMatching(`[a-z0-9_-]{1,5}`).Draw(t, "sib_suffix")
					sib[d-1] += suffix
					rootClean = joinAbsPath(sib)
				}
				rootRaw = decorateWithNoise(t, rootClean, "sib_noise")
			case 2: // Deeper child below target (target is strictly above this root, so never matches).
				extra := drawAbsPathSegments(t, "child_extra", 1, 3)
				childSegs := append(slices.Clone(targetSegs), extra...)
				rootClean = joinAbsPath(childSegs)
				rootRaw = decorateWithNoise(t, rootClean, "child_noise")
			case 3: // Unrelated absolute directory.
				otherSegs := drawAbsPathSegments(t, "other", 1, 4)
				rootClean = joinAbsPath(otherSegs)
				rootRaw = rootClean
				if localpath.Within(targetClean, rootClean) {
					matchable = true
					depth = len(otherSegs)
				}
			case 4: // Empty or whitespace-only workspace root (ignored).
				rootRaw = rapid.SampledFrom([]string{"", "   ", "\t\n"}).Draw(t, "empty_root")
			case 5: // Empty project ID (must never shadow a valid project).
				id = ""
				d := rapid.IntRange(0, len(targetSegs)).Draw(t, "empty_id_depth")
				rootClean = joinAbsPath(targetSegs[:d])
				rootRaw = rootClean
			}

			projects = append(projects, t3codeProject{
				ID:            id,
				Title:         "Project " + id,
				WorkspaceRoot: rootRaw,
			})

			if matchable && id != "" {
				// Among true ancestors of the same target, deeper segment count strictly implies
				// longer cleaned path length (and equal depth implies identical cleaned root).
				if !hasMatch || depth > bestDepth || (depth == bestDepth && id < bestID) {
					hasMatch = true
					bestDepth = depth
					bestID = id
				}
			}
			_ = i
		}

		got, ok := matchT3CodeProject(projects, targetRaw, false)
		if ok != hasMatch {
			t.Fatalf("matchT3CodeProject(%+v, %q) ok=%v, want %v (bestID=%q)", projects, targetRaw, ok, hasMatch, bestID)
		}
		if ok && got.ID != bestID {
			t.Fatalf("matchT3CodeProject(%+v, %q) ID=%q, want %q", projects, targetRaw, got.ID, bestID)
		}

		// Order independence: reversing and shuffling the project slice must yield the exact same decision.
		rev := slices.Clone(projects)
		slices.Reverse(rev)
		gotRev, okRev := matchT3CodeProject(rev, targetRaw, false)
		if okRev != ok || gotRev.ID != got.ID {
			t.Fatalf("order dependence on reverse: got (%q, %v), want (%q, %v)", gotRev.ID, okRev, got.ID, ok)
		}

		perm := slices.Clone(projects)
		for i := len(perm) - 1; i > 0; i-- {
			j := rapid.IntRange(0, i).Draw(t, "swap")
			perm[i], perm[j] = perm[j], perm[i]
		}
		gotPerm, okPerm := matchT3CodeProject(perm, targetRaw, false)
		if okPerm != ok || gotPerm.ID != got.ID {
			t.Fatalf("order dependence on permutation: got (%q, %v), want (%q, %v)", gotPerm.ID, okPerm, got.ID, ok)
		}
	})
}

func TestRapidMatchT3CodeProjectSiblingPrefixNeverMatches(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		baseSegs := drawAbsPathSegments(t, "base", 1, 5)
		suffix := rapid.StringMatching(`[a-zA-Z0-9._-]{1,8}`).Draw(t, "suffix")
		subSegs := drawAbsPathSegments(t, "sub", 0, 3)

		root := joinAbsPath(baseSegs)
		sibSegs := slices.Clone(baseSegs)
		sibSegs[len(sibSegs)-1] += suffix
		target := joinAbsPath(append(sibSegs, subSegs...))

		if localpath.Within(target, root) {
			t.Fatalf("localpath.Within(%q, %q) = true, want false for sibling prefix", target, root)
		}
		projects := []t3codeProject{{ID: "proj-base", WorkspaceRoot: root}}
		if p, ok := matchT3CodeProject(projects, target, false); ok {
			t.Fatalf("matchT3CodeProject matched sibling %q under %q as %+v", target, root, p)
		}
	})
}

func TestRapidMatchT3CodeProjectTieBreakAndExtendedPrefixLength(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		// Deterministic tie-breaking when multiple projects share the same normalized workspace root
		// despite redundant separators, dot segments, or whitespace.
		rootSegs := drawAbsPathSegments(t, "root", 0, 4)
		subSegs := drawAbsPathSegments(t, "sub", 0, 3)
		rootClean := joinAbsPath(rootSegs)
		target := decorateWithNoise(t, joinAbsPath(append(slices.Clone(rootSegs), subSegs...)), "target")

		k := rapid.IntRange(2, 6).Draw(t, "ties")
		projects := make([]t3codeProject, 0, k)
		minID := ""
		for range k {
			id := rapid.StringMatching(`p-[a-z0-9]{1,8}`).Draw(t, "tie_id")
			if minID == "" || id < minID {
				minID = id
			}
			projects = append(projects, t3codeProject{
				ID:            id,
				WorkspaceRoot: decorateWithNoise(t, rootClean, "tie_root"),
			})
		}
		got, ok := matchT3CodeProject(projects, target, false)
		if !ok || got.ID != minID {
			t.Fatalf("tie-break got (%q, %v), want (%q, true) for root %q target %q", got.ID, ok, minID, rootClean, target)
		}
	})

	rapid.Check(t, func(t *rapid.T) {
		// Windows extended-length prefixes (\\?\C:\... and //?/C:/...) must not inflate root length
		// so an ancestor with an extended prefix never outranks a deeper normal root, and equal roots
		// (one extended, one normal) tie-break purely by project ID.
		// Tested across all platforms because localpath.StripWinExtendedPath is cross-platform.
		parentSegs := drawAbsPathSegments(t, "win_parent", 1, 3)
		childSeg := drawPathSegment(t, "win_child")
		leafSegs := drawAbsPathSegments(t, "win_leaf", 0, 2)

		var parentRoot, childRoot, target, extParent string
		if runtime.GOOS == "windows" {
			parentRoot = `C:\` + strings.Join(parentSegs, `\`)
			childRoot = parentRoot + `\` + childSeg
			target = childRoot
			if len(leafSegs) > 0 {
				target += `\` + strings.Join(leafSegs, `\`)
			}
			extParent = `\\?\` + parentRoot
		} else {
			// On POSIX, forward-slash //?/C:/... is stripped by StripWinExtendedPath to C:/...;
			// verify length comparison uses the stripped root so a shorter extended ancestor never beats a deeper child.
			parentRoot = "C:/" + strings.Join(parentSegs, "/")
			childRoot = parentRoot + "/" + childSeg
			target = childRoot
			if len(leafSegs) > 0 {
				target += "/" + strings.Join(leafSegs, "/")
			}
			extParent = "//?/" + parentRoot
		}

		projects := []t3codeProject{
			{ID: "a-parent", WorkspaceRoot: extParent},
			{ID: "z-child", WorkspaceRoot: childRoot},
		}
		got, ok := matchT3CodeProject(projects, target, false)
		if !ok || got.ID != "z-child" {
			t.Fatalf("extended parent %q outranked deeper child %q for target %q: got (%q, %v)", extParent, childRoot, target, got.ID, ok)
		}

		// When both point to the exact same normalized root (one with extended prefix), lowest ID wins regardless of slice order.
		tied := []t3codeProject{
			{ID: "z-ext", WorkspaceRoot: extParent},
			{ID: "a-plain", WorkspaceRoot: parentRoot},
		}
		gotTie, okTie := matchT3CodeProject(tied, target, false)
		if !okTie || gotTie.ID != "a-plain" {
			t.Fatalf("extended vs plain equal-root tie-break got (%q, %v), want (a-plain, true)", gotTie.ID, okTie)
		}
	})
}

func TestMatchT3CodeProjectBoundaryRegressions(t *testing.T) {
	t.Run("sibling prefix never matches", func(t *testing.T) {
		projects := []t3codeProject{
			{ID: "proj-repo", WorkspaceRoot: "/repo"},
		}
		for _, target := range []string{"/repo-other", "/repo-other/sub", "/repo2", "/rep"} {
			if p, ok := matchT3CodeProject(projects, target, false); ok {
				t.Errorf("matchT3CodeProject(%q) = (%+v, true), want false", target, p)
			}
		}
	})

	t.Run("empty project ID never shadows valid ancestor", func(t *testing.T) {
		projects := []t3codeProject{
			{ID: "", WorkspaceRoot: "/work/app/pkg"},
			{ID: "proj-parent", WorkspaceRoot: "/work/app"},
		}
		got, ok := matchT3CodeProject(projects, "/work/app/pkg/sub", false)
		if !ok || got.ID != "proj-parent" {
			t.Fatalf("got (%+v, %v), want (proj-parent, true)", got, ok)
		}
	})

	t.Run("filesystem root matches nested paths and loses to deeper root", func(t *testing.T) {
		fsRoot := joinAbsPath(nil)
		deepRoot := joinAbsPath([]string{"work", "app"})
		target := joinAbsPath([]string{"work", "app", "pkg"})
		other := joinAbsPath([]string{"other", "dir"})

		projects := []t3codeProject{
			{ID: "proj-root", WorkspaceRoot: fsRoot},
			{ID: "proj-deep", WorkspaceRoot: deepRoot},
		}
		if got, ok := matchT3CodeProject(projects, target, false); !ok || got.ID != "proj-deep" {
			t.Fatalf("target %q got (%+v, %v), want (proj-deep, true)", target, got, ok)
		}
		if got, ok := matchT3CodeProject(projects, other, false); !ok || got.ID != "proj-root" {
			t.Fatalf("other %q got (%+v, %v), want (proj-root, true)", other, got, ok)
		}
		if got, ok := matchT3CodeProject(projects, fsRoot, false); !ok || got.ID != "proj-root" {
			t.Fatalf("fsRoot %q got (%+v, %v), want (proj-root, true)", fsRoot, got, ok)
		}
	})

	t.Run("dotdot escape outside root is rejected", func(t *testing.T) {
		projects := []t3codeProject{
			{ID: "proj-app", WorkspaceRoot: joinAbsPath([]string{"work", "app"})},
		}
		escaped := joinAbsPath([]string{"work", "app"}) + string(filepath.Separator) + ".." + string(filepath.Separator) + "other"
		if p, ok := matchT3CodeProject(projects, escaped, false); ok {
			t.Fatalf("escaped path %q unexpectedly matched %+v", escaped, p)
		}
	})

	t.Run("dotdot-prefixed child directory stays inside root", func(t *testing.T) {
		root := joinAbsPath([]string{"work", "app"})
		child := joinAbsPath([]string{"work", "app", "..cache", "item"})
		projects := []t3codeProject{{ID: "proj-app", WorkspaceRoot: root}}
		if got, ok := matchT3CodeProject(projects, child, false); !ok || got.ID != "proj-app" {
			t.Fatalf("child %q got (%+v, %v), want (proj-app, true)", child, got, ok)
		}
	})

	t.Run("whitespace and redundant separators normalize cleanly", func(t *testing.T) {
		sep := string(filepath.Separator)
		root := joinAbsPath([]string{"work", "app"})
		projects := []t3codeProject{
			{ID: "proj-b", WorkspaceRoot: "  " + root + sep + "." + sep + "  "},
			{ID: "proj-a", WorkspaceRoot: root + sep + sep},
		}
		target := " " + root + sep + "sub" + sep + ".." + sep + "pkg" + sep + " "
		if got, ok := matchT3CodeProject(projects, target, false); !ok || got.ID != "proj-a" {
			t.Fatalf("got (%+v, %v), want (proj-a, true)", got, ok)
		}
		if _, ok := matchT3CodeProject(projects, "   ", false); ok {
			t.Fatal("whitespace-only target unexpectedly matched")
		}
	})

	t.Run("Windows extended-length prefix does not inflate root length", func(t *testing.T) {
		var extParent, child, target string
		if runtime.GOOS == "windows" {
			extParent = `\\?\C:\a`
			child = `C:\a\bc`
			target = `C:\a\bc\sub`
		} else {
			extParent = "//?/C:/a"
			child = "C:/a/bc"
			target = "C:/a/bc/sub"
		}
		// Raw len(`\\?\C:\a`) == 8 > len(`C:\a\bc`) == 7, so stripping is required for child to win.
		projects := []t3codeProject{
			{ID: "a-parent", WorkspaceRoot: extParent},
			{ID: "z-child", WorkspaceRoot: child},
		}
		if got, ok := matchT3CodeProject(projects, target, false); !ok || got.ID != "z-child" {
			t.Fatalf("got (%+v, %v), want (z-child, true)", got, ok)
		}
	})

	if runtime.GOOS == "windows" {
		t.Run("Windows case-insensitive drive and directory matching", func(t *testing.T) {
			projects := []t3codeProject{
				{ID: "proj-main", WorkspaceRoot: `C:\Users\Alice\Repo`},
			}
			for _, target := range []string{
				`c:\users\alice\repo`,
				`c:\USERS\ALICE\REPO\sub\pkg`,
				`\\?\c:\users\alice\repo\sub`,
			} {
				if got, ok := matchT3CodeProject(projects, target, false); !ok || got.ID != "proj-main" {
					t.Errorf("matchT3CodeProject(%q) = (%+v, %v), want (proj-main, true)", target, got, ok)
				}
			}
		})
	}
}
