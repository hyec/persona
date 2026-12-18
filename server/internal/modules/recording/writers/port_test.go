package writers

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/nwverse/persona/sdk/go/kbdoc"
	recordingkbport "github.com/nwverse/persona/server/extensions/recording/kbport"
	"github.com/nwverse/persona/server/internal/recordingwire"
)

// fakeKBDocPort implements the coarse document port with canned selective
// responses and error; it records which selective method the readers call so
// the tests can prove single-part/book reads never fall back to ReadSnapshot.
type fakeKBDocPort struct {
	recordingkbport.Store
	part      kbdoc.DocPart
	partErr   error
	book      kbdoc.BookPatch
	bookErr   error
	snap      kbdoc.Snapshot
	err       error
	gotID     kbdoc.DomainID
	gotKinds  []kbdoc.DocKind
	gotPart   kbdoc.DocKind
	gotBook   kbdoc.BookName
	partCalls int
	bookCalls int
	snapCalls int
}

func (f *fakeKBDocPort) ReadSnapshot(_ context.Context, id kbdoc.DomainID, kinds ...kbdoc.DocKind) (kbdoc.Snapshot, error) {
	f.snapCalls++
	f.gotID = id
	f.gotKinds = kinds
	if f.err != nil {
		return kbdoc.Snapshot{}, f.err
	}
	return f.snap, nil
}

func (f *fakeKBDocPort) ReadPart(_ context.Context, id kbdoc.DomainID, kind kbdoc.DocKind) (kbdoc.DocPart, error) {
	f.partCalls++
	f.gotID = id
	f.gotPart = kind
	if f.partErr != nil {
		return kbdoc.DocPart{}, f.partErr
	}
	return f.part, nil
}

func (f *fakeKBDocPort) ReadBook(_ context.Context, id kbdoc.DomainID, book kbdoc.BookName) (kbdoc.BookPatch, error) {
	f.bookCalls++
	f.gotID = id
	f.gotBook = book
	if f.bookErr != nil {
		return kbdoc.BookPatch{}, f.bookErr
	}
	return f.book, nil
}

func kbdocErr(code kbdoc.ErrorCode) error { return &kbdoc.Error{Code: code} }

type providerCore struct {
	recordingwire.Core
	previous recordingwire.Provider
}

func (c providerCore) Provider() recordingwire.Provider { return c.previous }

func TestProviderReusesStateOnlyForTheSameStore(t *testing.T) {
	first := New(providerCore{}, nil)
	second := New(providerCore{previous: first}, nil)
	if second == first || second.state != first.state {
		t.Fatal("replacing the provider lost its store state")
	}
	if fresh := New(providerCore{}, nil); fresh.state == nil || fresh.state == first.state {
		t.Fatal("writers of another store share the audio state")
	}
}

// readSegments reads segments.json through the selective ReadPart(DocSegments)
// path (never ReadSnapshot): a missing domain/part or invalid id yields nil,
// nil (the historical absent-segments case), while CodeUnavailable and any
// other real failure propagate fail-closed so day append never overwrites a
// day recording with an empty segment list.
func TestReadSegmentsViaReadPart(t *testing.T) {
	id := recordingwire.ID("rec-segments")
	raw := []byte(`[{"n":1,"text":"hello"}]`)
	port := &fakeKBDocPort{part: kbdoc.DocPart{Kind: kbdoc.DocSegments, Content: raw}}
	st := &store{kb: port}
	got, err := st.readSegments(string(id))
	if err != nil {
		t.Fatalf("readSegments: %v", err)
	}
	if string(got) != string(raw) {
		t.Fatalf("readSegments = %q, want %q", got, raw)
	}
	if port.gotID != kbdoc.DomainID(id) || port.gotPart != kbdoc.DocSegments || port.partCalls != 1 {
		t.Fatalf("ReadPart args id=%q kind=%q calls=%d", port.gotID, port.gotPart, port.partCalls)
	}
	if port.snapCalls != 0 {
		t.Fatalf("readSegments must not call ReadSnapshot, got %d", port.snapCalls)
	}

	for _, code := range []kbdoc.ErrorCode{kbdoc.CodeNotFound, kbdoc.CodeInvalidParams} {
		seg, err := (&store{kb: &fakeKBDocPort{partErr: kbdocErr(code)}}).readSegments(string(id))
		if err != nil || seg != nil {
			t.Fatalf("code %s: want nil bytes/nil error, got %q / %v", code, seg, err)
		}
	}

	unavailable := kbdocErr(kbdoc.CodeUnavailable)
	seg, err := (&store{kb: &fakeKBDocPort{partErr: unavailable}}).readSegments(string(id))
	if err == nil || seg != nil {
		t.Fatalf("unavailable must fail closed, got bytes=%q err=%v", seg, err)
	}
	if kbdoc.ErrorCodeOf(err) != kbdoc.CodeUnavailable {
		t.Fatalf("unavailable code = %q, want %s", kbdoc.ErrorCodeOf(err), kbdoc.CodeUnavailable)
	}
}

// ReadMinutesDoc is the one minutes decoder the module shares. It reads through
// the selective ReadPart path (never ReadSnapshot), maps a missing domain/part
// and the coarse port's not-found/invalid codes to kbwire's ErrNotFound, passes
// unavailable through, and leaves corrupt JSON as a decode error (never
// ErrNotFound).
func TestReadMinutesDocMappingAndDecode(t *testing.T) {
	id := recordingwire.ID("rec-minutes")
	raw := []byte(`{"version":1,"title":"Design review"}`)
	port := &fakeKBDocPort{part: kbdoc.DocPart{Kind: kbdoc.DocMinutes, Content: raw}}
	m, err := ReadMinutesDoc(port, id)
	if err != nil {
		t.Fatalf("ReadMinutesDoc: %v", err)
	}
	if m.Version != 1 || m.Title != "Design review" {
		t.Fatalf("decoded minutes %+v", m)
	}
	if port.gotID != kbdoc.DomainID(id) || port.gotPart != kbdoc.DocMinutes || port.partCalls != 1 {
		t.Fatalf("ReadPart args id=%q kind=%q calls=%d", port.gotID, port.gotPart, port.partCalls)
	}
	if port.snapCalls != 0 {
		t.Fatalf("ReadMinutesDoc must not call ReadSnapshot, got %d", port.snapCalls)
	}

	if _, err := ReadMinutesDoc(&fakeKBDocPort{partErr: kbdocErr(kbdoc.CodeNotFound)}, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing part: err %v", err)
	}
	for _, code := range []kbdoc.ErrorCode{kbdoc.CodeNotFound, kbdoc.CodeInvalidParams} {
		if _, err := ReadMinutesDoc(&fakeKBDocPort{partErr: kbdocErr(code)}, id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("code %s: expected ErrNotFound, got %v", code, err)
		}
	}
	unavailable := kbdocErr(kbdoc.CodeUnavailable)
	if _, err := ReadMinutesDoc(&fakeKBDocPort{partErr: unavailable}, id); errors.Is(err, ErrNotFound) ||
		kbdoc.ErrorCodeOf(err) != kbdoc.CodeUnavailable {
		t.Fatalf("unavailable must propagate, got %v", err)
	}

	corrupt := &fakeKBDocPort{part: kbdoc.DocPart{Kind: kbdoc.DocMinutes, Content: []byte("{bad")}}
	if _, err := ReadMinutesDoc(corrupt, id); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("corrupt JSON must be a decode error, got %v", err)
	}
}

func TestReadRecapDocMappingAndDecode(t *testing.T) {
	id := recordingwire.ID("rec-recap")
	raw := []byte(`{"version":2,"day":"2026-12-18","summary":"done"}`)
	port := &fakeKBDocPort{part: kbdoc.DocPart{Kind: kbdoc.DocRecap, Content: raw}}
	m, err := readRecapDoc(port, id)
	if err != nil {
		t.Fatalf("readRecapDoc: %v", err)
	}
	if m.Version != 2 || m.Day != "2026-12-18" || m.Summary != "done" {
		t.Fatalf("decoded recap %+v", m)
	}
	if port.gotPart != kbdoc.DocRecap || port.snapCalls != 0 {
		t.Fatalf("recap must use ReadPart(DocRecap), got kind=%q snaps=%d", port.gotPart, port.snapCalls)
	}
	if _, err := readRecapDoc(&fakeKBDocPort{partErr: kbdocErr(kbdoc.CodeNotFound)}, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("not-found recap: err %v", err)
	}
}

// A missing photo/artifact book is an empty book with Next=1, never an error;
// the read-side high-water normalization must still apply to hand-written bytes.
// A real I/O failure (CodeUnavailable) is wrapped with the book prefix and
// propagated, never collapsed to an empty book.
func TestReadBooksDocEmptyAndNormalized(t *testing.T) {
	id := recordingwire.ID("rec-books")

	b, err := readPhotosDoc(&fakeKBDocPort{bookErr: kbdocErr(kbdoc.CodeNotFound)}, id)
	if err != nil || b.Next != 1 || len(b.Photos) != 0 {
		t.Fatalf("empty photos book: %+v err=%v", b, err)
	}
	raw := []byte(`{"next":1,"photos":[{"n":5}],"deleted":[{"n":3}]}`)
	port := &fakeKBDocPort{book: kbdoc.BookPatch{Book: kbdoc.BookPhotos, Data: raw}}
	b, err = readPhotosDoc(port, id)
	if err != nil {
		t.Fatalf("readPhotosDoc: %v", err)
	}
	if b.Next != 6 {
		t.Fatalf("photos Next high-water = %d, want 6", b.Next)
	}
	if port.gotBook != kbdoc.BookPhotos || port.bookCalls != 1 || port.snapCalls != 0 {
		t.Fatalf("photos must use ReadBook(photos), got book=%q calls=%d snaps=%d", port.gotBook, port.bookCalls, port.snapCalls)
	}

	if _, err := readPhotosDoc(&fakeKBDocPort{book: kbdoc.BookPatch{Book: kbdoc.BookPhotos, Data: []byte("{bad")}}, id); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("corrupt photos book must fail decode, got %v", err)
	}
	// An unreadable photos book must be wrapped with its historical prefix and
	// keep the unavailable code through errors.As.
	photosIO := &fakeKBDocPort{bookErr: &kbdoc.Error{Code: kbdoc.CodeUnavailable, Message: "is a directory"}}
	if _, err := readPhotosDoc(photosIO, id); err == nil ||
		kbdoc.ErrorCodeOf(err) != kbdoc.CodeUnavailable ||
		!strings.Contains(err.Error(), "photos of "+string(id)) {
		t.Fatalf("unreadable photos must wrap and propagate, got %v", err)
	}

	a, err := readArtifactsDoc(&fakeKBDocPort{bookErr: kbdocErr(kbdoc.CodeNotFound)}, id)
	if err != nil || a.Next != 1 {
		t.Fatalf("empty artifacts book: %+v err=%v", a, err)
	}
	rawA := []byte(`{"next":1,"artifacts":[{"n":4}]}`)
	a, err = readArtifactsDoc(&fakeKBDocPort{book: kbdoc.BookPatch{Book: kbdoc.BookArtifacts, Data: rawA}}, id)
	if err != nil {
		t.Fatalf("readArtifactsDoc: %v", err)
	}
	if a.Next != 5 {
		t.Fatalf("artifacts Next high-water = %d, want 5", a.Next)
	}
	artIO := &fakeKBDocPort{bookErr: kbdocErr(kbdoc.CodeUnavailable)}
	if _, err := readArtifactsDoc(artIO, id); kbdoc.ErrorCodeOf(err) != kbdoc.CodeUnavailable ||
		!strings.Contains(err.Error(), "artifacts of "+string(id)) {
		t.Fatalf("unavailable artifacts must wrap and propagate, got %v", err)
	}
}

// Concurrent decodes share no mutable decoder state; the race detector verifies
// the shared helpers are safe to call from the recording workers.
func TestReadMinutesDocConcurrentRace(t *testing.T) {
	done := make(chan struct{})
	for range 16 {
		go func() {
			defer func() { done <- struct{}{} }()
			port := &fakeKBDocPort{part: kbdoc.DocPart{Kind: kbdoc.DocMinutes, Content: []byte(`{"version":1}`)}}
			for range 100 {
				if _, err := ReadMinutesDoc(port, "rec-race"); err != nil {
					t.Errorf("concurrent read: %v", err)
					return
				}
			}
		}()
	}
	for range 16 {
		<-done
	}
}
