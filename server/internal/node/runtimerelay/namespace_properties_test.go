package runtimerelay

import (
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"pgregory.net/rapid"
)

// legalNamespaceBytes reports whether s is non-empty and uses only the body
// alphabet allowed after the first character of a runtime id.
func legalNamespaceBytes(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '_', c == '-', c == '.':
		default:
			return false
		}
	}
	return true
}

// TestNamespacedRuntimeProperty checks the wire contract of every namespaced
// identity for arbitrary extension and runtime strings: bounded length, legal
// grammar, never a reserved family, deterministic, and unchanged by surrounding
// whitespace.
func TestNamespacedRuntimeProperty(t *testing.T) {
	segments := rapid.StringOfN(rapid.Rune(), 0, 320, 1200)
	rapid.Check(t, func(t *rapid.T) {
		ext := segments.Draw(t, "ext")
		runtimeID := segments.Draw(t, "runtime")
		id := NamespacedRuntime(ext, runtimeID)

		if len(id) > maxRuntimeIDLength {
			t.Fatalf("NamespacedRuntime(%q, %q) = %q has %d bytes, over %d", ext, runtimeID, id, len(id), maxRuntimeIDLength)
		}
		if !runtimeIDPattern.MatchString(id) || !runtimeIDRe.MatchString(id) {
			t.Fatalf("NamespacedRuntime(%q, %q) = %q is not grammar-legal", ext, runtimeID, id)
		}
		if !legalNamespaceBytes(id) {
			t.Fatalf("NamespacedRuntime(%q, %q) = %q has bytes outside the id alphabet", ext, runtimeID, id)
		}
		if strings.ContainsAny(id, ":/") {
			t.Fatalf("NamespacedRuntime(%q, %q) = %q contains a colon or slash", ext, runtimeID, id)
		}
		if !strings.HasPrefix(id, NamespacePrefix) {
			t.Fatalf("NamespacedRuntime(%q, %q) = %q lacks the %q prefix", ext, runtimeID, id, NamespacePrefix)
		}
		if IsReservedFamily(id) {
			t.Fatalf("NamespacedRuntime(%q, %q) = %q collides with a reserved family", ext, runtimeID, id)
		}
		if again := NamespacedRuntime(ext, runtimeID); again != id {
			t.Fatalf("NamespacedRuntime(%q, %q) is not deterministic: %q then %q", ext, runtimeID, id, again)
		}
		if padded := NamespacedRuntime(" \t"+ext+"\n", " "+runtimeID+" "); padded != id {
			t.Fatalf("surrounding whitespace changed NamespacedRuntime(%q, %q): %q vs %q", ext, runtimeID, id, padded)
		}
		if emptyRuntime := NamespacedRuntime(ext, ""); emptyRuntime != NamespacedRuntime(ext, ext) {
			t.Fatalf("empty runtime must fall back to the extension id: %q vs %q", emptyRuntime, NamespacedRuntime(ext, ext))
		}
	})
}

// TestSanitizeNamespaceSegmentProperty checks the segment sanitizer keeps every
// legal ASCII byte in order and replaces each other rune with exactly one byte.
func TestSanitizeNamespaceSegmentProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		in := rapid.StringOfN(rapid.Rune(), 0, 200, 800).Draw(t, "segment")
		out := sanitizeNamespaceSegment(in)

		if len(out) != utf8.RuneCountInString(in) {
			t.Fatalf("sanitizeNamespaceSegment(%q) = %q has %d bytes for %d runes", in, out, len(out), utf8.RuneCountInString(in))
		}
		if out != "" && !legalNamespaceBytes(out) {
			t.Fatalf("sanitizeNamespaceSegment(%q) = %q has illegal bytes", in, out)
		}
		if strings.ContainsAny(out, ":/") {
			t.Fatalf("sanitizeNamespaceSegment(%q) = %q kept a colon or slash", in, out)
		}

		// The legal ASCII runes of the input must survive in order as a
		// subsequence of the output.
		var keptIn strings.Builder
		for _, r := range in {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' {
				keptIn.WriteRune(r)
			}
		}
		wantKept := []rune(keptIn.String())
		next := 0
		for _, r := range out {
			if next < len(wantKept) && r == wantKept[next] {
				next++
			}
		}
		if next != len(wantKept) {
			t.Fatalf("sanitizeNamespaceSegment(%q) = %q did not preserve legal runes %q in order", in, out, keptIn.String())
		}
		disallowed := utf8.RuneCountInString(in) - len(wantKept)
		if replacements := strings.Count(out, "-") - strings.Count(keptIn.String(), "-"); replacements != disallowed {
			t.Fatalf("sanitizeNamespaceSegment(%q) = %q replaced %d runes, want %d", in, out, replacements, disallowed)
		}
	})
}

// TestResolveIdentityProperty checks the identity policy over every combination
// of extension id, declared runtime, ticket presence and ticket validity.
func TestResolveIdentityProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		extID := rapid.StringOfN(rapid.Rune(), 0, 40, 120).Draw(t, "ext")
		declared := rapid.StringOfN(rapid.Rune(), 0, 40, 120).Draw(t, "declared")
		present := rapid.Bool().Draw(t, "present")
		valid := rapid.Bool().Draw(t, "valid")
		ticketExt := rapid.SampledFrom([]string{"", "ext.a", "ext.b", "claude"}).Draw(t, "ticketExt")
		claims := Claims{extID: ticketExt, installID: "i", revision: 1, attempt: 1, expiresUnix: 100}

		id, err := ResolveIdentity(extID, declared, claims, present, valid)
		switch {
		case present && !valid:
			if !errors.Is(err, ErrTicket) {
				t.Fatalf("invalid presented ticket must fail closed, got err=%v", err)
			}
			if id.Authorized() || id.RuntimeID() != "" || id.ExtID() != "" {
				t.Fatalf("failed identity must be zero, got %+v", id)
			}
		case present && valid:
			wantRuntime := declared
			if wantRuntime == "" {
				wantRuntime = ticketExt
			}
			if err != nil || !id.Authorized() || id.ExtID() != ticketExt || id.RuntimeID() != wantRuntime {
				t.Fatalf("valid ticket identity = (%+v, %v), want runtime %q ext %q authorized", id, err, wantRuntime, ticketExt)
			}
		case extID == "":
			if !errors.Is(err, ErrTicket) {
				t.Fatalf("unverified identity without extension id must fail, got err=%v", err)
			}
		default:
			want := NamespacedRuntime(extID, declared)
			if err != nil || id.Authorized() || id.ExtID() != extID || id.RuntimeID() != want {
				t.Fatalf("unverified identity = (%+v, %v), want runtime %q ext %q", id, err, want, extID)
			}
			if !runtimeIDPattern.MatchString(id.RuntimeID()) || IsReservedFamily(id.RuntimeID()) {
				t.Fatalf("unverified identity %q is illegal or reserved", id.RuntimeID())
			}
		}
	})
}

// TestResolveHelloProperty checks the hello identity policy across direct and
// relay connections with absent, valid and forged tickets.
func TestResolveHelloProperty(t *testing.T) {
	base := time.Unix(1_700_000_000, 0)
	a := NewAuthorityWithSecret([]byte("0123456789abcdef0123456789abcdef"), func() time.Time { return base })
	attemptA := a.BeginRun("ext.a", "i", 1)
	tokA, claimsA, err := a.Mint("ext.a", "i", 1, attemptA, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	attemptB := a.BeginRun("ext.b", "i", 1)
	tokB, claimsB, err := a.Mint("ext.b", "i", 1, attemptB, time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	rapid.Check(t, func(t *rapid.T) {
		relayExt := rapid.SampledFrom([]string{"", "ext.a", "ext.b"}).Draw(t, "relayExt")
		declared := rapid.StringOfN(rapid.Rune(), 0, 30, 100).Draw(t, "declared")
		kind := rapid.SampledFrom([]string{"none", "a", "b", "forged"}).Draw(t, "ticket")

		var ticket string
		var claims Claims
		switch kind {
		case "a":
			ticket, claims = tokA, claimsA
		case "b":
			ticket, claims = tokB, claimsB
		case "forged":
			ticket = tokA + "A"
		}

		got, err := resolveHello(a, relayExt, declared, ticket)
		switch kind {
		case "forged":
			if !errors.Is(err, ErrTicket) {
				t.Fatalf("forged ticket must fail closed, got id=%q err=%v", got, err)
			}
		case "none":
			if err != nil {
				t.Fatalf("ticket-less hello failed: %v", err)
			}
			want := declared
			if relayExt != "" {
				want = NamespacedRuntime(relayExt, declared)
				if !runtimeIDPattern.MatchString(got) || IsReservedFamily(got) {
					t.Fatalf("ticket-less relay hello %q is illegal or reserved", got)
				}
			}
			if got != want {
				t.Fatalf("ticket-less hello relay=%q declared=%q = %q, want %q", relayExt, declared, got, want)
			}
		default:
			if relayExt != "" && claims.ExtID() != relayExt {
				if !errors.Is(err, ErrTicket) {
					t.Fatalf("cross-extension ticket must fail, got id=%q err=%v", got, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("valid ticket hello failed: %v", err)
			}
			want := declared
			if strings.TrimSpace(want) == "" {
				want = claims.ExtID()
			}
			if got != want {
				t.Fatalf("valid ticket hello relay=%q declared=%q = %q, want %q", relayExt, declared, got, want)
			}
		}
	})
}

// TestReservedFamilyNormalizationProperty checks that case and separator
// variations of the built-in family names stay reserved while namespaced
// identities never do.
func TestReservedFamilyNormalizationProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		base := rapid.SampledFrom([]string{"claude", "codex", "agy", "traex"}).Draw(t, "family")
		var b strings.Builder
		for _, r := range base {
			if rapid.Bool().Draw(t, "upper") {
				b.WriteString(strings.ToUpper(string(r)))
			} else {
				b.WriteRune(r)
			}
			if rapid.Bool().Draw(t, "sep") {
				b.WriteString(rapid.SampledFrom([]string{"_", "-", ".", " "}).Draw(t, "sepChar"))
			}
		}
		if pad := rapid.IntRange(0, 2).Draw(t, "pad"); pad > 0 {
			b.WriteString(strings.Repeat(" ", pad))
		}
		got := b.String()
		if !IsReservedFamily(got) {
			t.Fatalf("variation %q of reserved family %q was not reserved", got, base)
		}
		if IsReservedFamily("x" + got) {
			t.Fatalf("non-family %q was treated as reserved", "x"+got)
		}
		if IsReservedFamily(NamespacedRuntime("evil", got)) {
			t.Fatalf("namespaced %q of %q became reserved", NamespacedRuntime("evil", got), got)
		}
	})
}

// TestNamespacedRuntimeLengthBoundary pins the exact 128-byte boundary: at the
// limit the readable form is returned verbatim, one byte over switches to the
// truncated hash form, and both stay grammar-legal.
func TestNamespacedRuntimeLengthBoundary(t *testing.T) {
	ext := strings.Repeat("e", 60)
	rt := strings.Repeat("r", 63) // 4 ("ext.") + 60 + 1 + 63 = 128
	exact := NamespacedRuntime(ext, rt)
	if exact != NamespacePrefix+ext+"."+rt {
		t.Fatalf("exact-limit id = %q, want the readable form", exact)
	}
	if len(exact) != maxRuntimeIDLength {
		t.Fatalf("exact-limit id length = %d, want %d", len(exact), maxRuntimeIDLength)
	}

	over := NamespacedRuntime(ext, rt+"r")
	if len(over) > maxRuntimeIDLength || !runtimeIDPattern.MatchString(over) {
		t.Fatalf("over-limit id %q is illegal (len %d)", over, len(over))
	}
	if over == NamespacePrefix+ext+"."+rt+"r" {
		t.Fatalf("over-limit id %q was not truncated", over)
	}
	if len(over) < len(NamespacePrefix)+namespaceHashLength+1 || over[len(over)-namespaceHashLength-1] != '-' {
		t.Fatalf("over-limit id %q lacks a hash suffix", over)
	}
	for _, r := range over[len(over)-namespaceHashLength:] {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			t.Fatalf("over-limit id %q has a non-hex hash suffix", over)
		}
	}
	if again := NamespacedRuntime(ext, rt+"r"); again != over {
		t.Fatalf("over-limit id is not deterministic: %q then %q", over, again)
	}
}

// TestNamespacedRuntimeTrimsAndFallsBack pins whitespace trimming and the empty
// runtime fallback without relying on the property runner.
func TestNamespacedRuntimeTrimsAndFallsBack(t *testing.T) {
	if got := NamespacedRuntime(" ext ", " rt "); got != "ext.ext.rt" {
		t.Fatalf("NamespacedRuntime with padding = %q, want ext.ext.rt", got)
	}
	if got := NamespacedRuntime("ext", "   "); got != "ext.ext.ext" {
		t.Fatalf("NamespacedRuntime with blank runtime = %q, want ext.ext.ext", got)
	}
	if got := NamespacedRuntime("a/b:c", "d/e:f"); got != "ext.a-b-c.d-e-f" {
		t.Fatalf("NamespacedRuntime with illegal chars = %q, want ext.a-b-c.d-e-f", got)
	}
}
