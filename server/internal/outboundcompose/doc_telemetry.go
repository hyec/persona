package outboundcompose

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"
)

// Anonymous hashing and model-id sanitization shared by the retained doc-brief
// telemetry ledger and the hook screen. The IM ComposeOutcome record and its
// disk sink were removed with the Core IM engine in Tracking #34534.

const (
	anonHashHexLen  = 16
	maxModelIDRunes = 80
)

// HashAnonymous16 returns the first 16 lowercase hex chars of SHA-256(trimmed), or "" if empty.
func HashAnonymous16(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(trimmed))
	return hex.EncodeToString(sum[:])[:anonHashHexLen]
}

// SanitizeModelID strips URLs, query parameters, credential-like tokens, and whitespace so
// telemetry records only a bounded, non-sensitive model identifier.
func SanitizeModelID(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	lower := strings.ToLower(s)
	if strings.Contains(lower, "://") || strings.Contains(lower, "http") ||
		strings.Contains(lower, "sk-") || strings.Contains(lower, "key=") ||
		strings.Contains(lower, "token=") || strings.Contains(lower, "bearer") ||
		strings.Contains(lower, "aiza") || strings.Contains(lower, "akia") ||
		strings.Contains(lower, "ghp_") || strings.Contains(lower, "gho_") ||
		strings.Contains(lower, "xoxb-") || strings.Contains(lower, "xoxp-") ||
		strings.Count(s, "/") > 1 ||
		strings.ContainsAny(s, "@?#& \t\r\n") {
		return ""
	}
	var b strings.Builder
	b.Grow(min(len(s), maxModelIDRunes))
	for i := 0; i < len(s) && b.Len() < maxModelIDRunes; i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '.' || c == '_' || c == '-' || c == '/' || c == ':' {
			b.WriteByte(c)
		}
	}
	return b.String()
}

func formatRecordedAt(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}
