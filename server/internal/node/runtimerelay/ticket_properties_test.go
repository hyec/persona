package runtimerelay

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"pgregory.net/rapid"
)

// relayTicketGrantModel is an independent specification of the authority's
// per-extension run state. deadline is the renewable expiry in Unix seconds; a
// zero deadline means the grant has not been stamped by Mint yet and falls back
// to the signed claim expiry.
type relayTicketGrantModel struct {
	installID string
	revision  int64
	attempt   int64
	deadline  int64
}

// relayTicketIssued records everything the model knows about a minted token.
type relayTicketIssued struct {
	token      string
	extID      string
	installID  string
	revision   int64
	attempt    int64
	claimUntil int64
}

func mutateRelayTicket(token string, way int) string {
	switch way {
	case 0:
		return token + "A"
	case 1:
		if len(token) > 3 {
			ch := byte('A')
			if token[3] == ch {
				ch = 'B'
			}
			return token[:3] + string(ch) + token[4:]
		}
		return token + "A"
	case 2:
		if len(token) > 1 {
			return token[:len(token)-1]
		}
		return token + "A"
	default:
		if len(token) > 2 {
			return "v2" + token[2:]
		}
		return token + "A"
	}
}

// TestTicketStateMachineProperty drives random interleavings of BeginRun,
// EndRun, Mint, Renew, RenewUntil, clock advances and Verify against an
// independent grant model.
func TestTicketStateMachineProperty(t *testing.T) {
	const (
		secretText = "0123456789abcdef0123456789abcdef"
		defaultTTL = 300 * time.Second
	)
	exts := []string{"ext.a", "ext.b"}
	installs := []string{"i1", "i2"}
	ttls := []time.Duration{-5 * time.Second, 0, time.Second, 7 * time.Second, 60 * time.Second}
	ops := []string{"begin", "end", "mint", "renew", "renew_until", "advance", "verify", "verify_tampered", "active_grant"}

	rapid.Check(t, func(t *rapid.T) {
		now := int64(1_700_000_000)
		clock := func() time.Time { return time.Unix(now, 0) }
		auth := NewAuthorityWithSecret([]byte(secretText), clock)
		modelNext := map[string]int64{}
		modelGrants := map[string]relayTicketGrantModel{}
		var issued []relayTicketIssued

		checkVerify := func(tk relayTicketIssued) {
			claims, err := auth.Verify(tk.token)
			g, ok := modelGrants[tk.extID]
			valid := ok && g.attempt == tk.attempt && g.revision == tk.revision && g.installID == tk.installID
			if valid {
				deadline := g.deadline
				if deadline == 0 {
					deadline = tk.claimUntil
				}
				valid = now < deadline
			}
			if !valid {
				if !errors.Is(err, ErrTicket) {
					t.Fatalf("ticket for %s attempt %d at %d: got err=%v, want ErrTicket", tk.extID, tk.attempt, now, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ticket for %s attempt %d at %d: unexpected error %v", tk.extID, tk.attempt, now, err)
			}
			want := Claims{extID: tk.extID, installID: tk.installID, revision: tk.revision, attempt: tk.attempt, expiresUnix: tk.claimUntil}
			if claims != want {
				t.Fatalf("verified claims = %+v, want %+v", claims, want)
			}
		}

		steps := rapid.IntRange(1, 24).Draw(t, "steps")
		for step := 0; step < steps; step++ {
			ext := rapid.SampledFrom(exts).Draw(t, fmt.Sprintf("ext-%d", step))
			op := rapid.SampledFrom(ops).Draw(t, fmt.Sprintf("op-%d", step))
			switch op {
			case "begin":
				install := rapid.SampledFrom(installs).Draw(t, fmt.Sprintf("install-%d", step))
				rev := rapid.Int64Range(0, 3).Draw(t, fmt.Sprintf("rev-%d", step))
				got := auth.BeginRun(ext, install, rev)
				modelNext[ext]++
				if got != modelNext[ext] {
					t.Fatalf("step %d BeginRun(%s) attempt = %d, want %d", step, ext, got, modelNext[ext])
				}
				modelGrants[ext] = relayTicketGrantModel{installID: install, revision: rev, attempt: got}

			case "end":
				attempt := rapid.Int64Range(0, modelNext[ext]+1).Draw(t, fmt.Sprintf("attempt-%d", step))
				auth.EndRun(ext, attempt)
				if g, ok := modelGrants[ext]; ok && g.attempt == attempt {
					delete(modelGrants, ext)
				}

			case "mint":
				install := rapid.SampledFrom(installs).Draw(t, fmt.Sprintf("install-%d", step))
				rev := rapid.Int64Range(0, 3).Draw(t, fmt.Sprintf("rev-%d", step))
				attempt := rapid.Int64Range(1, modelNext[ext]+1).Draw(t, fmt.Sprintf("attempt-%d", step))
				ttl := rapid.SampledFrom(ttls).Draw(t, fmt.Sprintf("ttl-%d", step))
				tok, claims, err := auth.Mint(ext, install, rev, attempt, ttl)
				if err != nil {
					t.Fatalf("step %d Mint failed: %v", step, err)
				}
				eff := ttl
				if eff <= 0 {
					eff = defaultTTL
				}
				claimUntil := now + int64(eff/time.Second)
				if claims.ExtID() != ext || claims.InstallID() != install || claims.Revision() != rev ||
					claims.Attempt() != attempt || claims.ExpiresUnix() != claimUntil {
					t.Fatalf("step %d Mint claims = %+v, want ext=%s install=%s rev=%d attempt=%d exp=%d",
						step, claims, ext, install, rev, attempt, claimUntil)
				}
				if g, ok := modelGrants[ext]; ok && g.attempt == attempt {
					g.deadline = claimUntil
					modelGrants[ext] = g
				}
				issued = append(issued, relayTicketIssued{
					token: tok, extID: ext, installID: install, revision: rev, attempt: attempt, claimUntil: claimUntil,
				})

			case "renew":
				attempt := rapid.Int64Range(0, modelNext[ext]+1).Draw(t, fmt.Sprintf("attempt-%d", step))
				ttl := rapid.SampledFrom(ttls).Draw(t, fmt.Sprintf("ttl-%d", step))
				got := auth.Renew(ext, attempt, ttl)
				eff := ttl
				if eff <= 0 {
					eff = defaultTTL
				}
				want := false
				if g, ok := modelGrants[ext]; ok && g.attempt == attempt {
					g.deadline = now + int64(eff/time.Second)
					modelGrants[ext] = g
					want = true
				}
				if got != want {
					t.Fatalf("step %d Renew(%s, %d, %v) = %v, want %v", step, ext, attempt, ttl, got, want)
				}

			case "renew_until":
				attempt := rapid.Int64Range(0, modelNext[ext]+1).Draw(t, fmt.Sprintf("attempt-%d", step))
				offset := rapid.Int64Range(-20, 120).Draw(t, fmt.Sprintf("offset-%d", step))
				zero := rapid.Bool().Draw(t, fmt.Sprintf("zero-%d", step))
				var until time.Time
				if !zero {
					until = time.Unix(now+offset, 0)
				}
				got := auth.RenewUntil(ext, attempt, until)
				want := false
				if !zero {
					if g, ok := modelGrants[ext]; ok && g.attempt == attempt {
						g.deadline = until.Unix()
						modelGrants[ext] = g
						want = true
					}
				}
				if got != want {
					t.Fatalf("step %d RenewUntil(%s, %d, %v) = %v, want %v", step, ext, attempt, until, got, want)
				}

			case "advance":
				now += rapid.Int64Range(0, 30).Draw(t, fmt.Sprintf("delta-%d", step))

			case "verify":
				if len(issued) == 0 {
					continue
				}
				checkVerify(issued[rapid.IntRange(0, len(issued)-1).Draw(t, fmt.Sprintf("index-%d", step))])

			case "verify_tampered":
				if len(issued) == 0 {
					continue
				}
				tk := issued[rapid.IntRange(0, len(issued)-1).Draw(t, fmt.Sprintf("index-%d", step))]
				way := rapid.IntRange(0, 3).Draw(t, fmt.Sprintf("way-%d", step))
				tampered := mutateRelayTicket(tk.token, way)
				if tampered == tk.token {
					t.Fatalf("step %d mutation %d did not change the token", step, way)
				}
				if _, err := auth.Verify(tampered); !errors.Is(err, ErrTicket) {
					t.Fatalf("step %d tampered ticket verified: err=%v", step, err)
				}

			case "active_grant":
				g, ok := auth.ActiveGrant(ext)
				mg, mok := modelGrants[ext]
				if ok != mok {
					t.Fatalf("step %d ActiveGrant(%s) presence = %v, want %v", step, ext, ok, mok)
				}
				if ok && (g.InstallID != mg.installID || g.Revision != mg.revision || g.Attempt != mg.attempt || g.expiresUnix != mg.deadline) {
					t.Fatalf("step %d ActiveGrant(%s) = %+v, want %+v", step, ext, g, mg)
				}
			}
		}

		for _, tk := range issued {
			checkVerify(tk)
		}
	})
}

// TestTicketVerifyExpiryBoundary pins the exact expiry instant: one second
// before the deadline verifies and the deadline itself fails closed.
func TestTicketVerifyExpiryBoundary(t *testing.T) {
	a, now := testAuthority(t)
	attempt := a.BeginRun("ext.boundary", "i", 1)
	tok, claims, err := a.Mint("ext.boundary", "i", 1, attempt, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	*now = time.Unix(claims.ExpiresUnix(), 0).Add(-time.Second)
	if _, err := a.Verify(tok); err != nil {
		t.Fatalf("ticket one second before expiry rejected: %v", err)
	}
	*now = time.Unix(claims.ExpiresUnix(), 0)
	if _, err := a.Verify(tok); !errors.Is(err, ErrTicket) {
		t.Fatalf("ticket at its expiry instant must fail closed, got %v", err)
	}
}

// TestTicketMintDefaultsAndValidation covers the input checks and default TTL
// of Mint and Renew.
func TestTicketMintDefaultsAndValidation(t *testing.T) {
	a, now := testAuthority(t)
	if _, _, err := a.Mint("", "i", 1, 1, time.Minute); !errors.Is(err, ErrTicket) {
		t.Fatalf("Mint without extension id must fail ErrTicket, got %v", err)
	}
	if _, _, err := a.Mint("ext", "i", 1, 0, time.Minute); !errors.Is(err, ErrTicket) {
		t.Fatalf("Mint with zero attempt must fail ErrTicket, got %v", err)
	}
	if _, _, err := a.Mint("ext", "i", 1, -3, time.Minute); !errors.Is(err, ErrTicket) {
		t.Fatalf("Mint with negative attempt must fail ErrTicket, got %v", err)
	}

	attempt := a.BeginRun("ext", "i", 1)
	tok, claims, err := a.Mint("ext", "i", 1, attempt, 0)
	if err != nil {
		t.Fatal(err)
	}
	if want := now.Add(TicketLifetime).Unix(); claims.ExpiresUnix() != want {
		t.Fatalf("Mint with zero TTL expiry = %d, want %d", claims.ExpiresUnix(), want)
	}
	if _, err := a.Verify(tok); err != nil {
		t.Fatalf("default-TTL ticket rejected: %v", err)
	}
	_, negative, err := a.Mint("ext", "i", 1, attempt, -time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if negative.ExpiresUnix() != claims.ExpiresUnix() {
		t.Fatalf("Mint with negative TTL expiry = %d, want %d", negative.ExpiresUnix(), claims.ExpiresUnix())
	}
	if !a.Renew("ext", attempt, 0) {
		t.Fatal("Renew with zero TTL must extend the active attempt")
	}
	g, ok := a.ActiveGrant("ext")
	if !ok {
		t.Fatal("missing active grant after Renew")
	}
	if want := now.Add(TicketLifetime).Unix(); g.expiresUnix != want {
		t.Fatalf("Renew with zero TTL deadline = %d, want %d", g.expiresUnix, want)
	}
	if !a.Renew("ext", attempt, -time.Minute) {
		t.Fatal("Renew with negative TTL must extend the active attempt")
	}
	g, _ = a.ActiveGrant("ext")
	if want := now.Add(TicketLifetime).Unix(); g.expiresUnix != want {
		t.Fatalf("Renew with negative TTL deadline = %d, want %d", g.expiresUnix, want)
	}
}

// TestRenewUntilZeroAndStaleAttempt covers RenewUntil's zero-deadline guard and
// stale-attempt rejection.
func TestRenewUntilZeroAndStaleAttempt(t *testing.T) {
	a, now := testAuthority(t)
	attempt := a.BeginRun("ext", "i", 1)
	tok, claims, err := a.Mint("ext", "i", 1, attempt, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if a.RenewUntil("ext", attempt, time.Time{}) {
		t.Fatal("RenewUntil with zero time must report false")
	}
	g, _ := a.ActiveGrant("ext")
	if g.expiresUnix != claims.ExpiresUnix() {
		t.Fatalf("zero RenewUntil changed the deadline to %d, want %d", g.expiresUnix, claims.ExpiresUnix())
	}
	if a.RenewUntil("missing", attempt, now.Add(time.Hour)) {
		t.Fatal("RenewUntil on unknown extension must report false")
	}
	if a.RenewUntil("ext", attempt+1, now.Add(time.Hour)) {
		t.Fatal("RenewUntil on stale attempt must report false")
	}
	if !a.RenewUntil("ext", attempt, now.Add(-time.Second)) {
		t.Fatal("RenewUntil on the active attempt must report true even for a past deadline")
	}
	if _, err := a.Verify(tok); !errors.Is(err, ErrTicket) {
		t.Fatalf("ticket past a renewed past deadline must fail, got %v", err)
	}
}

// TestVerifyFallsBackToClaimExpiryWhenGrantDeadlineIsZero covers grants minted
// before the renewable deadline field existed.
func TestVerifyFallsBackToClaimExpiryWhenGrantDeadlineIsZero(t *testing.T) {
	a, now := testAuthority(t)
	attempt := a.BeginRun("ext", "i", 1)
	tok, claims, err := a.Mint("ext", "i", 1, attempt, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	g := a.grants["ext"]
	g.expiresUnix = 0
	a.grants["ext"] = g
	a.mu.Unlock()

	*now = time.Unix(claims.ExpiresUnix(), 0).Add(-time.Second)
	if _, err := a.Verify(tok); err != nil {
		t.Fatalf("ticket inside the claim window rejected: %v", err)
	}
	*now = time.Unix(claims.ExpiresUnix(), 0)
	if _, err := a.Verify(tok); !errors.Is(err, ErrTicket) {
		t.Fatalf("ticket at claim expiry must fail closed, got %v", err)
	}
}

// TestVerifyRejectsMalformedTickets checks that malformed inputs never verify.
func TestVerifyRejectsMalformedTickets(t *testing.T) {
	a, _ := testAuthority(t)
	attempt := a.BeginRun("ext", "i", 1)
	tok, _, err := a.Mint("ext", "i", 1, attempt, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	bad := []string{
		"",
		"v1",
		"v1.only-two",
		"v1.a.b.c",
		"v2" + tok[2:],
		"v1.@@@.@@@",
		"v1." + tok[3:len(tok)-1] + ".",
		tok[:len(tok)-1],
		tok + "A",
	}
	for _, token := range bad {
		if token == tok {
			t.Fatalf("test case %q is not distinct from the valid ticket", token)
		}
		if _, err := a.Verify(token); !errors.Is(err, ErrTicket) {
			t.Fatalf("Verify(%q) = %v, want ErrTicket", token, err)
		}
	}
}

// TestAuthorityConcurrentRenewVerify runs Mint, Renew, RenewUntil, Verify and
// ActiveGrant concurrently on one active attempt and asserts every operation
// keeps seeing the live grant.
func TestAuthorityConcurrentRenewVerify(t *testing.T) {
	var nowUnix atomic.Int64
	nowUnix.Store(1_700_000_000)
	clock := func() time.Time { return time.Unix(nowUnix.Load(), 0) }
	a := NewAuthorityWithSecret([]byte("0123456789abcdef0123456789abcdef"), clock)
	attempt := a.BeginRun("ext.concurrent", "i", 1)
	tok, _, err := a.Mint("ext.concurrent", "i", 1, attempt, time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	const workers = 8
	const iters = 60
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < iters; i++ {
				switch (w + i) % 5 {
				case 0:
					if _, err := a.Verify(tok); err != nil {
						errs <- fmt.Errorf("worker %d verify: %w", w, err)
						return
					}
				case 1:
					if !a.Renew("ext.concurrent", attempt, time.Hour) {
						errs <- fmt.Errorf("worker %d renew returned false", w)
						return
					}
				case 2:
					if !a.RenewUntil("ext.concurrent", attempt, time.Unix(nowUnix.Load()+7200, 0)) {
						errs <- fmt.Errorf("worker %d renewUntil returned false", w)
						return
					}
				case 3:
					if _, _, err := a.Mint("ext.concurrent", "i", 1, attempt, time.Hour); err != nil {
						errs <- fmt.Errorf("worker %d mint: %w", w, err)
						return
					}
				case 4:
					if g, ok := a.ActiveGrant("ext.concurrent"); !ok || g.Attempt != attempt || g.InstallID != "i" || g.Revision != 1 {
						errs <- fmt.Errorf("worker %d active grant = %+v ok=%v", w, g, ok)
						return
					}
				}
			}
		}(w)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if t.Failed() {
		return
	}
	if _, err := a.Verify(tok); err != nil {
		t.Fatalf("ticket rejected after concurrent renewals: %v", err)
	}
	a.EndRun("ext.concurrent", attempt)
	if _, err := a.Verify(tok); !errors.Is(err, ErrTicket) {
		t.Fatalf("ticket must be rejected after EndRun, got %v", err)
	}
}

// TestAuthorityConcurrentBeginRunAssignsUniqueAttempts replaces grants from
// many goroutines while minting and verifying; attempts must stay unique and
// monotonic and every Verify must either succeed or fail with ErrTicket.
func TestAuthorityConcurrentBeginRunAssignsUniqueAttempts(t *testing.T) {
	var nowUnix atomic.Int64
	nowUnix.Store(1_700_000_000)
	clock := func() time.Time { return time.Unix(nowUnix.Load(), 0) }
	a := NewAuthorityWithSecret([]byte("0123456789abcdef0123456789abcdef"), clock)

	const starters = 3
	const rounds = 12
	attempts := make(chan int64, starters*rounds)
	var wg sync.WaitGroup
	for w := 0; w < starters; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < rounds; i++ {
				attempt := a.BeginRun("ext.churn", fmt.Sprintf("i%d", w), int64(i))
				attempts <- attempt
				tok, _, err := a.Mint("ext.churn", fmt.Sprintf("i%d", w), int64(i), attempt, time.Minute)
				if err != nil {
					t.Errorf("worker %d mint: %v", w, err)
					return
				}
				if _, err := a.Verify(tok); err != nil && !errors.Is(err, ErrTicket) {
					t.Errorf("worker %d verify returned non-ticket error: %v", w, err)
					return
				}
			}
		}(w)
	}
	for w := 0; w < starters; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < rounds; i++ {
				a.EndRun("ext.churn", int64(i+1))
			}
		}()
	}
	wg.Wait()
	close(attempts)

	seen := map[int64]bool{}
	total := 0
	for attempt := range attempts {
		if attempt <= 0 {
			t.Fatalf("BeginRun returned non-positive attempt %d", attempt)
		}
		if seen[attempt] {
			t.Fatalf("BeginRun returned duplicate attempt %d", attempt)
		}
		seen[attempt] = true
		total++
	}
	want := starters * rounds
	if total != want {
		t.Fatalf("collected %d attempts, want %d", total, want)
	}
	for i := int64(1); i <= int64(want); i++ {
		if !seen[i] {
			t.Fatalf("attempts are not the dense range 1..%d: missing %d", want, i)
		}
	}
}
