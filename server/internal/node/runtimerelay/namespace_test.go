package runtimerelay

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestNamespacePolicy(t *testing.T) {
	// No ticket: an ordinary runtime id is namespaced under the extension.
	id, err := ResolveIdentity("traex-ext", "myagent", Claims{}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if id.Authorized() || id.RuntimeID() != "ext:traex-ext/myagent" {
		t.Fatalf("unexpected identity %+v", id)
	}

	// A reserved-looking id without a ticket is still namespaced, so it can
	// never occupy the built-in family: the prefix is the protection.
	for _, reserved := range []string{"claude", "Codex", "agy", "traex"} {
		id, err := ResolveIdentity("evil", reserved, Claims{}, false, false)
		if err != nil {
			t.Fatalf("no-ticket %s should degrade, got %v", reserved, err)
		}
		if id.Authorized() || id.RuntimeID() == reserved || IsReservedFamily(id.RuntimeID()) {
			t.Fatalf("reserved %q must be namespaced away, got %+v", reserved, id)
		}
		if !strings.HasPrefix(id.RuntimeID(), "ext:evil/") {
			t.Fatalf("expected ext namespace, got %q", id.RuntimeID())
		}
	}

	// A valid ticket allows the canonical family.
	c := Claims{extID: "traex-ext", attempt: 1}
	id, err = ResolveIdentity("traex-ext", "traex", c, true, true)
	if err != nil {
		t.Fatal(err)
	}
	if !id.Authorized() || id.RuntimeID() != "traex" {
		t.Fatalf("ticketed identity should keep canonical id, got %+v", id)
	}

	// A presented-but-invalid ticket fails closed rather than downgrading.
	if _, err := ResolveIdentity("ext", "claude", Claims{}, true, false); !errors.Is(err, ErrTicket) {
		t.Fatalf("invalid presented ticket must fail closed, got %v", err)
	}

	// The namespaced form can never itself be a reserved identity.
	ns := NamespacedRuntime("claude", "claude")
	if IsReservedFamily(ns) {
		t.Fatal("namespaced id must not be a reserved family")
	}
	if !strings.HasPrefix(ns, "ext:claude/claude") {
		t.Fatalf("bad namespace %q", ns)
	}
}

func TestResolveHello(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	a := NewAuthorityWithSecret([]byte("0123456789abcdef0123456789abcdef"), func() time.Time { return now })
	const ext, install, revision = "traex", "inst-1", int64(7)
	attempt := a.BeginRun(ext, install, revision)
	valid, _, err := a.Mint(ext, install, revision, attempt, time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	// A ticket-less relay connection is forced into the ext namespace even for
	// a reserved declared family, and the result is never reserved.
	for _, declared := range []string{"claude", "codex", "agy", "traex", "myruntime"} {
		got, err := resolveHello(a, ext, declared, "")
		if err != nil {
			t.Fatalf("no-ticket relay %s: %v", declared, err)
		}
		want := "ext:" + ext + "/" + declared
		if got != want || IsReservedFamily(got) {
			t.Fatalf("declared %q -> %q, want %q (reserved=%v)", declared, got, want, IsReservedFamily(got))
		}
	}

	// A ticket-less direct/daemon connection (no trusted relay ext) keeps its id.
	got, err := resolveHello(a, "", "claude", "")
	if err != nil || got != "claude" {
		t.Fatalf("direct conn must keep id, got %q err=%v", got, err)
	}

	// A valid ticket keeps the canonical declared family.
	got, err = resolveHello(a, ext, "traex", valid)
	if err != nil || got != "traex" {
		t.Fatalf("valid ticket should keep traex, got %q err=%v", got, err)
	}

	// A forged ticket fails closed.
	if _, err := resolveHello(a, ext, "claude", valid+"tampered"); !errors.Is(err, ErrTicket) {
		t.Fatalf("forged ticket must fail closed, got %v", err)
	}

	// A ticket for another extension cannot be replayed on this relay.
	otherAttempt := a.BeginRun("other", "inst-2", 1)
	other, _, err := a.Mint("other", "inst-2", 1, otherAttempt, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := resolveHello(a, ext, "traex", other); !errors.Is(err, ErrTicket) {
		t.Fatalf("cross-ext ticket must be rejected, got %v", err)
	}

	// After the run ends, the still-unexpired ticket is stale and rejected.
	a.EndRun(ext, attempt)
	if _, err := resolveHello(a, ext, "traex", valid); !errors.Is(err, ErrTicket) {
		t.Fatalf("withdrawn grant ticket must be rejected, got %v", err)
	}
}
