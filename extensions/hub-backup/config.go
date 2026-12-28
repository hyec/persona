//persona:layer library
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	defaultStatusFile      = "~/.local/state/persona-backup/status.json"
	defaultSystemdUnit     = "persona-backup.service"
	defaultStaleAfterHours = 36
	minStaleAfterHours     = 1
	maxStaleAfterHours     = 720
	defaultLogTailLines    = 15
	maxLogTailLines        = 50
	maxTriageRulesRunes    = 4000
)

var systemdUnitPattern = regexp.MustCompile(`^[A-Za-z0-9@._-]{1,128}\.service$`)

// SystemdUnit is a validated systemd user service unit name. The zero value means
// manual triggering is disabled.
type SystemdUnit struct {
	name string
}

// ParseSystemdUnit validates a systemd .service unit name at the configuration boundary.
func ParseSystemdUnit(raw string) (SystemdUnit, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return SystemdUnit{}, nil
	}
	if !systemdUnitPattern.MatchString(trimmed) {
		return SystemdUnit{}, fmt.Errorf("invalid systemd unit name %q: expected <name>.service", trimmed)
	}
	return SystemdUnit{name: trimmed}, nil
}

// Enabled reports whether a systemd unit is configured for on-demand backup triggers.
func (u SystemdUnit) Enabled() bool { return u.name != "" }

// String returns the validated unit name, or empty when disabled.
func (u SystemdUnit) String() string { return u.name }

// Config is the validated runtime configuration parsed once at initialize.
type Config struct {
	StatusFile      string
	LogFile         string
	SystemdUnit     SystemdUnit
	StaleAfterHours int
	LogTailLines    int
	AlertOnDegraded bool
	TriageRules     string
}

type rawConfig struct {
	StatusFile      *string `json:"status_file"`
	LogFile         *string `json:"log_file"`
	SystemdUnit     *string `json:"systemd_unit"`
	StaleAfterHours *int    `json:"stale_after_hours"`
	LogTailLines    *int    `json:"log_tail_lines"`
	AlertOnDegraded *bool   `json:"alert_on_degraded"`
	TriageRules     *string `json:"triage_rules"`
}

// ParseConfig parses and normalizes extension configuration once at the protocol boundary.
func ParseConfig(raw json.RawMessage, homeDir string) (Config, error) {
	var in rawConfig
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &in); err != nil {
			return Config{}, fmt.Errorf("decode hub-backup config: %w", err)
		}
	}

	statusRaw := defaultStatusFile
	if in.StatusFile != nil {
		statusRaw = strings.TrimSpace(*in.StatusFile)
	}
	statusPath, err := expandPath(statusRaw, homeDir)
	if err != nil {
		return Config{}, fmt.Errorf("status_file: %w", err)
	}

	logPath := ""
	if in.LogFile != nil && strings.TrimSpace(*in.LogFile) != "" {
		logPath, err = expandPath(strings.TrimSpace(*in.LogFile), homeDir)
		if err != nil {
			return Config{}, fmt.Errorf("log_file: %w", err)
		}
	}

	unitRaw := defaultSystemdUnit
	if in.SystemdUnit != nil {
		unitRaw = *in.SystemdUnit
	}
	unit, err := ParseSystemdUnit(unitRaw)
	if err != nil {
		return Config{}, fmt.Errorf("systemd_unit: %w", err)
	}

	staleHours := defaultStaleAfterHours
	if in.StaleAfterHours != nil {
		staleHours = *in.StaleAfterHours
	}
	if staleHours < minStaleAfterHours {
		staleHours = minStaleAfterHours
	}
	if staleHours > maxStaleAfterHours {
		staleHours = maxStaleAfterHours
	}

	tailLines := defaultLogTailLines
	if in.LogTailLines != nil {
		tailLines = *in.LogTailLines
	}
	if tailLines < 0 {
		tailLines = 0
	}
	if tailLines > maxLogTailLines {
		tailLines = maxLogTailLines
	}

	alertDegraded := true
	if in.AlertOnDegraded != nil {
		alertDegraded = *in.AlertOnDegraded
	}

	triageRules := ""
	if in.TriageRules != nil {
		triageRules = truncateRunes(strings.TrimSpace(*in.TriageRules), maxTriageRulesRunes)
	}

	return Config{
		StatusFile:      statusPath,
		LogFile:         logPath,
		SystemdUnit:     unit,
		StaleAfterHours: staleHours,
		LogTailLines:    tailLines,
		AlertOnDegraded: alertDegraded,
		TriageRules:     triageRules,
	}, nil
}

func expandPath(p, homeDir string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", nil
	}
	if strings.ContainsRune(p, 0) {
		return "", errors.New("path contains NUL byte")
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		if strings.TrimSpace(homeDir) == "" {
			return "", errors.New("cannot expand ~ without home directory")
		}
		if p == "~" {
			return filepath.Clean(homeDir), nil
		}
		return filepath.Clean(filepath.Join(homeDir, p[2:])), nil
	}
	return filepath.Clean(p), nil
}
