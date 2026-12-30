package localext

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type dreamChangeFixture struct {
	t      *testing.T
	dir    string
	ledger string
	now    time.Time
}

func newDreamChangeFixture(t *testing.T) dreamChangeFixture {
	base := t.TempDir()
	return dreamChangeFixture{t: t, dir: filepath.Join(base, "memory"), ledger: filepath.Join(base, "receipts"), now: time.Now()}
}

func (f dreamChangeFixture) read() map[string]any {
	f.t.Helper()
	value, err := DreamMemory(f.dir, memoryOp{Op: "dream-read"})
	if err != nil {
		f.t.Fatal(err)
	}
	return value.(map[string]any)
}

func (f dreamChangeFixture) op(n int, body string) memoryOp {
	f.t.Helper()
	return memoryOp{Op: "dream-apply", OperationID: fmt.Sprintf("%013d-%016x", f.now.UnixMilli(), n),
		Revision: f.read()["revision"].(string), Content: body}
}

func (f dreamChangeFixture) run(op memoryOp, want string) {
	f.t.Helper()
	got, err := RunMemoryDreamChange(f.dir, f.ledger, op, f.now)
	if err != nil || got.State != want {
		f.t.Fatalf("%s = %+v, %v, want %q", op.Op, got, err, want)
	}
}

func (f dreamChangeFixture) undo(apply memoryOp) memoryOp {
	return memoryOp{Op: "dream-undo", OperationID: apply.OperationID}
}

func (f dreamChangeFixture) write(name, text string) {
	f.t.Helper()
	if err := os.MkdirAll(f.dir, 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := WriteAtomic(filepath.Join(f.dir, name), []byte(text)); err != nil {
		f.t.Fatal(err)
	}
}

func (f dreamChangeFixture) disk(op memoryOp) dreamDiskChange {
	f.t.Helper()
	memory, err := openDreamDirectory(f.dir, true)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { _ = memory.Close() })
	ledger, err := openDreamDirectory(f.ledger, true)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { _ = ledger.Close() })
	return dreamDiskChange{memory: memory, ledger: ledger, id: op.OperationID}
}

// Publish one half, then let a fresh call rebuild its state from the receipt and the files.
func (f dreamChangeFixture) partial(c dreamDiskChange, r *dreamReceipt, slot int, before dreamFilePair, after *dreamFilePair) {
	f.t.Helper()
	stage := c.stage(slot, r.Phase)
	if after[slot].Content != nil {
		image, err := c.readyStage(stage, dreamFiles[slot].limit, after[slot].text())
		if err != nil {
			f.t.Fatal(err)
		}
		after[slot] = image
	}
	if err := r.save(c.ledger, c.id); err != nil {
		f.t.Fatal(err)
	}
	if err := c.publish(r, slot, before[slot], after[slot], stage); err != nil {
		f.t.Fatal(err)
	}
}

func TestMemoryDreamChangeApplyUndoAndReplay(t *testing.T) {
	f := newDreamChangeFixture(t)
	if got := f.read(); got["transactional"] != true || got["revision"] == "" || got["index_present"] != false {
		t.Fatalf("absent memory snapshot = %+v", got)
	}
	op := f.op(1, "Keep answers short.")
	resume := f.op(10, "Never accepted.")
	resume.ResumeOnly = true
	f.run(resume, "missing")
	resume.ResumeOnly = false
	f.run(resume, "missing") // A delayed submission cannot start work after recovery settled it.
	f.run(op, "applied")
	receipt, err := os.ReadFile(filepath.Join(f.ledger, op.OperationID+".json"))
	if err != nil || !strings.Contains(string(receipt), `"phase":"applied"`) {
		t.Fatalf("expected the persisted string phase, got %q, %v", receipt, err)
	}
	newRevision := f.read()["revision"]
	f.run(op, "applied")
	resume = op
	resume.ResumeOnly = true
	f.run(resume, "applied")
	got := f.read()
	if got["revision"] != newRevision || got["body"] != op.Content || strings.Count(got["index"].(string), "(dreaming.md)") != 1 {
		t.Fatalf("applied memory snapshot = %+v", got)
	}
	f.run(f.op(2, op.Content), "unchanged")
	f.run(f.undo(op), "undone")
	f.run(f.undo(op), "undone")
	f.run(op, "undone")
	got = f.read()
	if got["note"].(*string) != nil || got["body"] != "" || got["index_present"] != false {
		t.Fatalf("undo did not restore absent files: %+v", got)
	}
}

func TestMemoryDreamResumeOnlyCancelsUnpublishedIntent(t *testing.T) {
	f := newDreamChangeFixture(t)
	op := f.op(11, "Use metric units.")
	disk := f.disk(op)
	r, err := disk.prepareApply(dreamDigest(op.Revision+":"+op.Content), op.Revision, op.Content)
	if err != nil || r.Phase != dreamApplying {
		t.Fatalf("prepare apply = %+v, %v", r, err)
	}
	// The node accepted the intent and durably prepared a file, then stopped before the first publish.
	stage := disk.stage(dreamIndex, r.Phase)
	staged, err := disk.readyStage(stage, dreamIndexLimit, r.Applied[dreamIndex].text())
	if err != nil {
		t.Fatal(err)
	}
	r.Applied[dreamIndex] = staged
	if err := r.save(disk.ledger, disk.id); err != nil {
		t.Fatal(err)
	}
	resume := op
	resume.ResumeOnly = true
	f.run(resume, "missing")
	f.run(op, "missing")
	if got := f.read(); got["body"] != "" || got["index_present"] != false {
		t.Fatalf("recovery started a write after authority was withdrawn: %+v", got)
	}
}

func TestMemoryDreamLostTerminalReceiptRespectsLaterDeletionAndEdit(t *testing.T) {
	for _, scenario := range []string{"delete", "edit"} {
		t.Run(scenario, func(t *testing.T) {
			f := newDreamChangeFixture(t)
			op := f.op(12, "Use metric units.")
			disk := f.disk(op)
			r, err := disk.prepareApply(dreamDigest(op.Revision+":"+op.Content), op.Revision, op.Content)
			if err != nil || r.Phase != dreamApplying {
				t.Fatalf("prepare apply = %+v, %v", r, err)
			}
			f.partial(disk, r, dreamIndex, r.Original, &r.Applied)
			f.partial(disk, r, dreamNote, r.Original, &r.Applied)
			// Stop after both files were published and before persisting the terminal receipt.
			if scenario == "delete" {
				if err := os.Remove(filepath.Join(f.dir, DreamNoteName)); err != nil {
					t.Fatal(err)
				}
			} else {
				f.write(DreamNoteName, "A later user edit.\n")
			}
			resume := op
			resume.ResumeOnly = true
			f.run(resume, "conflict")
			f.run(op, "conflict")
			got := f.read()
			if scenario == "delete" {
				if got["note"].(*string) != nil || got["index_present"] != false {
					t.Fatalf("replay restored a deleted note or left its dangling link: %+v", got)
				}
			} else if got["body"] != "A later user edit." || !memoryIndexHas(got["index"].(string), DreamNoteName) {
				t.Fatalf("replay overwrote the later edit or hid its note: %+v", got)
			}
		})
	}
}

func TestMemoryDreamChangePreservesMetadataAndNewerEdits(t *testing.T) {
	f := newDreamChangeFixture(t)
	const header = "---\nname: My preferences\nowner: custom\n---\n\n"
	f.write(DreamNoteName, header+"Older preference.\n")
	f.write(memoryIndexName, "") // Empty before the change, which differs from an absent file.
	op := f.op(3, "Updated preference.")
	f.run(op, "applied")
	if got := f.read(); *got["note"].(*string) != header+op.Content+"\n" {
		t.Fatalf("frontmatter was replaced: %+v", got)
	}
	f.run(f.undo(op), "undone")
	if got := f.read(); got["index_present"] != true || got["index"] != "" || got["body"] != "Older preference." {
		t.Fatalf("undo did not restore the empty index / previous note: %+v", got)
	}
	op = f.op(4, "Another preference.")
	f.run(op, "applied")
	f.write(DreamNoteName, header+"Later manual edit.\n")
	f.run(f.undo(op), "conflict")
	f.run(f.undo(op), "conflict")
	f.run(op, "applied")
	if got := f.read()["body"]; got != "Later manual edit." {
		t.Fatalf("undo overwrote the newer edit: %q", got)
	}
}

func TestMemoryDreamChangeReconcilesInterruptedApplyAndUndo(t *testing.T) {
	f := newDreamChangeFixture(t)
	op := f.op(5, "Use metric units.")
	disk := f.disk(op)
	r, err := disk.prepareApply(dreamDigest(op.Revision+":"+op.Content), op.Revision, op.Content)
	if err != nil || r.Phase != dreamApplying {
		t.Fatalf("prepare apply = %+v, %v", r, err)
	}
	f.partial(disk, r, dreamIndex, r.Original, &r.Applied)
	resume := op
	resume.ResumeOnly = true
	f.run(resume, "applied")
	r, err = readDreamReceipt(disk.ledger, op.OperationID)
	if err != nil {
		t.Fatal(err)
	}
	if err := disk.prepareUndo(r); err != nil || r.Phase != dreamUndoing {
		t.Fatalf("prepare undo = %+v, %v", r, err)
	}
	f.partial(disk, r, dreamNote, r.Applied, &r.Restored)
	f.run(f.undo(op), "undone")
	if got := f.read(); got["body"] != "" || got["index_present"] != false {
		t.Fatalf("interrupted undo left a dangling index or note: %+v", got)
	}
}

func TestMemoryDreamChangeRollsBackOwnedHalfOnConflict(t *testing.T) {
	f := newDreamChangeFixture(t)
	op := f.op(6, "Prefer morning meetings.")
	disk := f.disk(op)
	r, err := disk.prepareApply(dreamDigest(op.Revision+":"+op.Content), op.Revision, op.Content)
	if err != nil || r.Phase != dreamApplying {
		t.Fatalf("prepare apply = %+v, %v", r, err)
	}
	f.partial(disk, r, dreamIndex, r.Original, &r.Applied)
	f.write(DreamNoteName, "A manual note.\n")
	f.run(op, "conflict")
	f.run(op, "conflict")
	if got := f.read(); got["body"] != "A manual note." || got["index_present"] != false {
		t.Fatalf("interrupted apply overwrote a later edit or left the partial index: %+v", got)
	}
}

func TestMemoryDreamChangeInterruptedUndoKeepsLaterIndex(t *testing.T) {
	f := newDreamChangeFixture(t)
	op := f.op(7, "Use Celsius.")
	f.run(op, "applied")
	disk := f.disk(op)
	r, err := readDreamReceipt(disk.ledger, op.OperationID)
	if err != nil {
		t.Fatal(err)
	}
	if err := disk.prepareUndo(r); err != nil || r.Phase != dreamUndoing {
		t.Fatalf("prepare undo = %+v, %v", r, err)
	}
	f.partial(disk, r, dreamNote, r.Applied, &r.Restored)
	const newerIndex = "- [My preferences](dreaming.md)\n- [My errands](errands.md)\n"
	f.write(memoryIndexName, newerIndex)
	f.run(f.undo(op), "conflict")
	if got := f.read(); got["body"] != op.Content || got["index"] != newerIndex {
		t.Fatalf("interrupted undo lost the note or the user's later index: %+v", got)
	}
}

func TestMemoryDreamChangeCannotReplayPrunedID(t *testing.T) {
	f := newDreamChangeFixture(t)
	op := f.op(8, "Use local dates.")
	f.run(op, "applied")
	f.now = f.now.Add(dreamReceiptLife + time.Hour)
	f.run(f.undo(op), "missing")            // A fresh undo cannot start once its window has elapsed.
	f.run(f.op(9, op.Content), "unchanged") // The new operation also prunes expired terminal receipts.
	f.run(f.undo(op), "missing")
	f.run(op, "missing")
}

func TestMemoryDreamUndoReceiptSurvivesExpiryBeforePrune(t *testing.T) {
	f := newDreamChangeFixture(t)
	op := f.op(13, "Use local dates.")
	f.run(op, "applied")
	f.now = f.now.Add(dreamReceiptLife - time.Hour)
	f.run(f.undo(op), "undone")
	f.now = f.now.Add(2 * time.Hour)
	f.run(f.undo(op), "undone")
}

func (f dreamChangeFixture) noStages() {
	f.t.Helper()
	entries, err := os.ReadDir(f.dir)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".persona-dream-") {
			f.t.Fatalf("stage left behind: %s", entry.Name())
		}
	}
}

// A file system without RENAME_NOREPLACE (GPFS returns EINVAL) must still publish the first note and
// index through the link fallback, and undo must keep working after it.
func TestMemoryDreamChangePublishesFirstNoteWithoutRenameNoReplace(t *testing.T) {
	f := newDreamChangeFixture(t)
	previous := dreamRenameNoReplace
	dreamRenameNoReplace = func(*os.Root, string, string) error { return ErrNoReplaceRename }
	t.Cleanup(func() { dreamRenameNoReplace = previous })

	first := f.op(14, "Keep answers short.")
	f.run(first, "applied")
	if got := f.read(); got["body"] != first.Content || !memoryIndexHas(got["index"].(string), DreamNoteName) {
		t.Fatalf("first note without rename-no-replace = %+v", got)
	}
	f.noStages()
	second := f.op(15, "Use metric units.")
	f.run(second, "applied")
	if got := f.read(); got["body"] != second.Content {
		t.Fatalf("second note without rename-no-replace = %+v", got)
	}
	f.run(f.undo(second), "undone")
	if got := f.read(); got["body"] != first.Content {
		t.Fatalf("undo without rename-no-replace = %+v", got)
	}
	f.noStages()
}

// A publish interrupted between the link and the stage removal leaves both names: the retry must
// recognize the linked file by its receipt stamp, publish the other half, and clean the stage up.
func TestMemoryDreamChangeRetryAfterLinkedStageLeftBehind(t *testing.T) {
	f := newDreamChangeFixture(t)
	previous := dreamRenameNoReplace
	dreamRenameNoReplace = func(*os.Root, string, string) error { return ErrNoReplaceRename }
	t.Cleanup(func() { dreamRenameNoReplace = previous })

	op := f.op(16, "Reply briefly.")
	disk := f.disk(op)
	r, err := disk.prepareApply(dreamDigest(op.Revision+":"+op.Content), op.Revision, op.Content)
	if err != nil || r.Phase != dreamApplying {
		t.Fatalf("prepare apply = %+v, %v", r, err)
	}
	stage := disk.stage(dreamIndex, r.Phase)
	staged, err := disk.readyStage(stage, dreamIndexLimit, r.Applied[dreamIndex].text())
	if err != nil {
		t.Fatal(err)
	}
	r.Applied[dreamIndex] = staged
	if err := r.save(disk.ledger, disk.id); err != nil {
		t.Fatal(err)
	}
	if err := disk.memory.Link(stage, memoryIndexName); err != nil {
		t.Fatal(err)
	}
	resume := op
	resume.ResumeOnly = true
	f.run(resume, "applied")
	if got := f.read(); got["body"] != op.Content || !memoryIndexHas(got["index"].(string), DreamNoteName) {
		t.Fatalf("resume after a left-over stage = %+v", got)
	}
	f.noStages()
}

func TestMemoryDreamPublishNewWithoutRenameNoReplace(t *testing.T) {
	previous := dreamRenameNoReplace
	dreamRenameNoReplace = func(*os.Root, string, string) error { return ErrNoReplaceRename }
	t.Cleanup(func() { dreamRenameNoReplace = previous })
	for _, tc := range []struct {
		name     string
		existing bool
		linkErr  error
		want     func(error) bool
	}{
		{"free name", false, nil, func(err error) bool { return err == nil }},
		{"taken name", true, nil, func(err error) bool { return errors.Is(err, os.ErrExist) }},
		{"no hard links", false, &os.LinkError{Op: "link", Old: "stage", New: "note", Err: errors.New("operation not supported")},
			func(err error) bool { return errors.Is(err, errDreamPublishUnsupported) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			dir, ledgerDir := filepath.Join(base, "memory"), filepath.Join(base, "receipts")
			for _, d := range []string{dir, ledgerDir} {
				if err := os.MkdirAll(d, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			ledger, err := os.OpenRoot(ledgerDir)
			if err != nil {
				t.Fatal(err)
			}
			defer ledger.Close()
			if err := os.WriteFile(filepath.Join(dir, "stage"), []byte("new\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if tc.existing {
				if err := os.WriteFile(filepath.Join(dir, "note"), []byte("existing\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.linkErr != nil {
				previousLink := dreamLink
				dreamLink = func(*os.Root, string, string) error { return tc.linkErr }
				t.Cleanup(func() { dreamLink = previousLink })
			}
			r := &dreamReceipt{Phase: dreamApplying}
			c := dreamDiskChange{memory: root, ledger: ledger, id: "0100000000000-0000000000000000"}
			err = c.publishNew(r, dreamNote, "note", "stage")
			if !tc.want(err) {
				t.Fatalf("publishNew = %v", err)
			}
			if tc.existing {
				if data, rerr := os.ReadFile(filepath.Join(dir, "note")); rerr != nil || string(data) != "existing\n" {
					t.Fatalf("existing note replaced: %q, %v", data, rerr)
				}
				return
			}
			if err != nil {
				if !r.Linking[dreamNote] {
					t.Fatalf("linking mark not kept for an unsupported link: %+v", r.Linking)
				}
				return
			}
			if data, rerr := os.ReadFile(filepath.Join(dir, "note")); rerr != nil || string(data) != "new\n" {
				t.Fatalf("published note = %q, %v", data, rerr)
			}
			if _, serr := os.Lstat(filepath.Join(dir, "stage")); !errors.Is(serr, os.ErrNotExist) {
				t.Fatalf("stage still present after publish: %v", serr)
			}
		})
	}
}

// A file system with neither a rename-no-replace nor a hard link cannot publish the first note. The
// operation must still roll back its partial write, settle its receipt and report the file system
// error, rather than leave the receipt pending and lock out every later operation.
func TestMemoryDreamChangeSettlesUnsupportedPublish(t *testing.T) {
	f := newDreamChangeFixture(t)
	const original = "# Memory\n"
	f.write(memoryIndexName, original)
	previousRename := dreamRenameNoReplace
	dreamRenameNoReplace = func(*os.Root, string, string) error { return ErrNoReplaceRename }
	previousLink := dreamLink
	linkErr := &os.LinkError{Op: "link", Old: "stage", New: DreamNoteName, Err: errors.New("operation not supported")}
	dreamLink = func(*os.Root, string, string) error { return linkErr }
	t.Cleanup(func() { dreamRenameNoReplace = previousRename; dreamLink = previousLink })

	op := f.op(17, "Keep answers short.")
	if got, err := RunMemoryDreamChange(f.dir, f.ledger, op, f.now); err == nil || !errors.Is(err, errDreamPublishUnsupported) {
		t.Fatalf("apply without publish primitives = %+v, %v", got, err)
	}
	got := f.read()
	if got["index"] != original || got["note"].(*string) != nil {
		t.Fatalf("failed publish left a partial change: %+v", got)
	}
	f.noStages()
	// The receipt is settled: the same operation now reports a conflict, and a later one is admitted.
	f.run(op, "conflict")
	next := f.op(18, "Use metric units.")
	if _, err := RunMemoryDreamChange(f.dir, f.ledger, next, f.now); err == nil || !errors.Is(err, errDreamPublishUnsupported) {
		t.Fatalf("next apply = %v", err)
	}
	if got := f.read(); got["index"] != original || got["note"].(*string) != nil {
		t.Fatalf("next failed publish left a partial change: %+v", got)
	}
	f.noStages()
}

// If the owner deletes the note after an interrupted link and before the retry, the retry must not
// bring it back: the linking mark in the receipt says the link already happened.
func TestMemoryDreamChangeDoesNotRestoreNoteDeletedAfterLink(t *testing.T) {
	f := newDreamChangeFixture(t)
	previousRename := dreamRenameNoReplace
	dreamRenameNoReplace = func(*os.Root, string, string) error { return ErrNoReplaceRename }
	t.Cleanup(func() { dreamRenameNoReplace = previousRename })

	op := f.op(19, "Reply briefly.")
	disk := f.disk(op)
	r, err := disk.prepareApply(dreamDigest(op.Revision+":"+op.Content), op.Revision, op.Content)
	if err != nil || r.Phase != dreamApplying {
		t.Fatalf("prepare apply = %+v, %v", r, err)
	}
	f.partial(disk, r, dreamIndex, r.Original, &r.Applied)
	// Publish the note through the link fallback and stop before its stage cleanup.
	stage := disk.stage(dreamNote, r.Phase)
	staged, err := disk.readyStage(stage, dreamNoteLimit, r.Applied[dreamNote].text())
	if err != nil {
		t.Fatal(err)
	}
	r.Applied[dreamNote] = staged
	r.Linking[dreamNote] = true
	if err := r.save(disk.ledger, disk.id); err != nil {
		t.Fatal(err)
	}
	if err := disk.memory.Link(stage, DreamNoteName); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(f.dir, DreamNoteName)); err != nil {
		t.Fatal(err)
	}
	resume := op
	resume.ResumeOnly = true
	f.run(resume, "conflict")
	got := f.read()
	if got["index_present"] != false || got["note"].(*string) != nil {
		t.Fatalf("retry restored a deleted linked note or left its index: %+v", got)
	}
	f.noStages()
}
