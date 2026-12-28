//persona:layer library
package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nwverse/persona/sdk/go/wire"
)

const (
	PageID     = "hub-backup"
	OverviewID = "hub-backup-summary"

	ActionRefresh   = "refresh"
	ActionRunBackup = "run_backup"
)

func renderView(params wire.UIParams, report BackupReport, cfg Config, logLines []string, logErr error) *wire.View {
	words := wordsFor(params.Locale)
	if params.Contribution == OverviewID {
		return renderSummaryCard(words, report)
	}
	return renderDetailPage(words, report, cfg, logLines, logErr)
}

func renderSummaryCard(words copyTable, report BackupReport) *wire.View {
	tone := healthTone(report.Health)
	metric := wire.Component{
		Type:  wire.ComponentMetric,
		Label: words.text("status_label"),
		Value: healthLabel(words, report.Health),
		Tone:  tone,
	}

	var detail string
	switch report.Health {
	case HealthUnconfigured:
		detail = words.text("card_unconfigured")
	case HealthHealthy:
		detail = words.format("card_healthy", "{age}", formatAge(words, report.LastSuccess, report.EvaluatedAt))
	default:
		detail = words.format(
			"card_issues",
			"{n}", strconv.Itoa(max(len(report.Problems), 1)),
			"{age}", formatAge(words, report.LastSuccess, report.EvaluatedAt),
		)
	}

	items := []wire.Component{
		metric,
		{Type: wire.ComponentText, Style: wire.TextStyleSecondary, Text: detail},
	}

	return &wire.View{
		Title:        words.text("overview_title"),
		NoCache:      true,
		RefreshAfter: 60,
		Sections:     []wire.Section{{Items: items}},
	}
}

func renderDetailPage(words copyTable, report BackupReport, cfg Config, logLines []string, logErr error) *wire.View {
	tone := healthTone(report.Health)
	lastAge := formatAge(words, report.LastSuccess, report.EvaluatedAt)
	lastSubtitle := formatTimestamp(report.LastSuccess)

	summaryItems := []wire.Component{
		{
			Type:   wire.ComponentMetric,
			Label:  words.text("status_label"),
			Value:  healthLabel(words, report.Health),
			Detail: lastAge,
			Tone:   tone,
		},
		{
			Type:     wire.ComponentRow,
			Title:    words.text("last_success"),
			Subtitle: lastSubtitle,
			Badge:    &wire.Badge{Text: lastAge, Tone: tone},
		},
	}
	if report.SnapshotID != "" {
		summaryItems = append(summaryItems, wire.Component{
			Type:     wire.ComponentRow,
			Title:    words.text("snapshot"),
			Subtitle: report.SnapshotID,
		})
	}
	if report.DurationSec > 0 {
		summaryItems = append(summaryItems, wire.Component{
			Type:     wire.ComponentRow,
			Title:    words.text("duration"),
			Subtitle: formatDuration(report.DurationSec),
		})
	}

	sections := []wire.Section{{Items: summaryItems}}

	// Problems / guidance section.
	if len(report.Problems) > 0 || report.Health == HealthUnconfigured {
		probItems := make([]wire.Component, 0, len(report.Problems)+2)
		for _, p := range report.Problems {
			title := problemTitle(words, p)
			badgeTone := wire.ToneDanger
			if p.Code == ProblemMissingFile || p.Code == ProblemNeverSucceeded {
				badgeTone = wire.ToneCaution
			}
			if p.Code == ProblemRemoteFailed && report.Health == HealthDegraded {
				badgeTone = wire.ToneCaution
			}
			probItems = append(probItems, wire.Component{
				Type:     wire.ComponentRow,
				Title:    title,
				Subtitle: truncateRunes(p.Detail, 240),
				Badge:    &wire.Badge{Text: string(p.Code), Tone: badgeTone},
			})
		}
		if report.SandboxHint {
			probItems = append(probItems, wire.Component{
				Type:  wire.ComponentText,
				Style: wire.TextStyleSecondary,
				Text:  words.text("sandbox_hint"),
			})
		}
		if report.Health == HealthUnconfigured {
			probItems = append(probItems, wire.Component{
				Type:  wire.ComponentText,
				Style: wire.TextStyleSecondary,
				Text:  words.text("setup_hint"),
			})
		}
		sections = append(sections, wire.Section{
			Title: words.text("sec_problems"),
			Items: probItems,
		})
	}

	// Replication & storage counts section.
	if report.LocalState != ReplicationNotConfigured || report.RemoteState != ReplicationNotConfigured || report.LocalCounts != nil || report.RemoteCounts != nil {
		storageItems := make([]wire.Component, 0, 4)
		if report.LocalState != ReplicationNotConfigured || report.LocalCounts != nil {
			sub := ""
			if report.LocalCounts != nil {
				sub = formatCounts(words, *report.LocalCounts)
			}
			storageItems = append(storageItems, wire.Component{
				Type:     wire.ComponentRow,
				Title:    words.text("local_backup"),
				Subtitle: sub,
				Badge:    replicationBadge(words, report.LocalState),
			})
		}
		if report.RemoteState != ReplicationNotConfigured || report.RemoteCounts != nil {
			sub := ""
			if report.RemoteCounts != nil {
				sub = formatCounts(words, *report.RemoteCounts)
				if report.RemoteSec > 0 {
					sub += " · " + formatDuration(report.RemoteSec)
				}
			}
			storageItems = append(storageItems, wire.Component{
				Type:     wire.ComponentRow,
				Title:    words.text("remote_backup"),
				Subtitle: sub,
				Badge:    replicationBadge(words, report.RemoteState),
			})
		}
		if len(storageItems) > 0 {
			sections = append(sections, wire.Section{
				Title: words.text("sec_storage"),
				Items: storageItems,
			})
		}
	}

	// Databases section (single-snapshot schema).
	if len(report.Databases) > 0 {
		dbItems := make([]wire.Component, 0, len(report.Databases))
		for _, d := range report.Databases {
			dbItems = append(dbItems, wire.Component{
				Type:  wire.ComponentRow,
				Title: d.Name,
				Subtitle: words.format(
					"db_row_detail",
					"{size}", formatBytes(d.SizeBytes),
					"{toc}", strconv.Itoa(d.TOCEntries),
				),
				Badge: &wire.Badge{Text: words.text("repl_ok"), Tone: wire.TonePositive},
			})
		}
		sections = append(sections, wire.Section{
			Title: words.text("sec_databases"),
			Items: dbItems,
		})
	}

	// Scheduled jobs section (upstream persona_backup.py schema).
	if len(report.Commands) > 0 {
		cmdItems := make([]wire.Component, 0, len(report.Commands))
		for _, c := range report.Commands {
			parts := make([]string, 0, 3)
			if c.LastSuccess != nil {
				parts = append(parts, formatAge(words, c.LastSuccess, report.EvaluatedAt))
			}
			if c.LastSeconds > 0 {
				parts = append(parts, formatDuration(c.LastSeconds))
			}
			if c.ConsecutiveFailures > 0 {
				parts = append(parts, words.format("cmd_failures", "{n}", strconv.Itoa(c.ConsecutiveFailures)))
			}
			if c.LastError != "" && c.Outcome == OutcomeFailed {
				parts = append(parts, truncateRunes(c.LastError, 120))
			}
			cmdItems = append(cmdItems, wire.Component{
				Type:     wire.ComponentRow,
				Title:    c.Name,
				Subtitle: strings.Join(parts, " · "),
				Badge:    commandBadge(words, c.Outcome),
			})
		}
		sections = append(sections, wire.Section{
			Title: words.text("sec_commands"),
			Items: cmdItems,
		})
	}

	// Actions section.
	actionItems := []wire.Component{
		{
			Type:   wire.ComponentButton,
			Title:  words.text("btn_refresh"),
			Action: &wire.Action{ID: ActionRefresh},
		},
	}
	if cfg.SystemdUnit.Enabled() {
		actionItems = append(actionItems, wire.Component{
			Type:  wire.ComponentButton,
			Title: words.text("btn_run_now"),
			Tone:  wire.TonePositive,
			Action: &wire.Action{
				ID:      ActionRunBackup,
				Confirm: words.format("confirm_run", "{unit}", cfg.SystemdUnit.String()),
			},
		})
	}
	sections = append(sections, wire.Section{
		Title: words.text("sec_actions"),
		Items: actionItems,
	})

	// Optional redacted log tail section.
	if cfg.LogFile != "" && cfg.LogTailLines > 0 {
		var logComp wire.Component
		switch {
		case logErr != nil:
			logComp = wire.Component{
				Type:  wire.ComponentText,
				Style: wire.TextStyleSecondary,
				Text:  words.format("log_unreadable", "{detail}", truncateRunes(RedactSensitive(logErr.Error()), 200)),
			}
		case len(logLines) == 0:
			logComp = wire.Component{
				Type:  wire.ComponentText,
				Style: wire.TextStyleSecondary,
				Text:  words.text("log_empty"),
			}
		default:
			joined := truncateRunes(strings.Join(logLines, "\n"), maxLogRenderRunes)
			logComp = wire.Component{
				Type:  wire.ComponentText,
				Style: wire.TextStyleCode,
				Text:  joined,
			}
		}
		sections = append(sections, wire.Section{
			Title: words.text("sec_log"),
			Items: []wire.Component{logComp},
		})
	}

	return &wire.View{
		Title:        words.text("title"),
		NoCache:      true,
		RefreshAfter: 60,
		Sections:     sections,
	}
}

func healthTone(h HealthState) string {
	switch h {
	case HealthHealthy:
		return wire.TonePositive
	case HealthDegraded, HealthStale, HealthUnconfigured:
		return wire.ToneCaution
	case HealthFailed:
		return wire.ToneDanger
	default:
		return wire.ToneNeutral
	}
}

func healthLabel(words copyTable, h HealthState) string {
	switch h {
	case HealthHealthy:
		return words.text("health_healthy")
	case HealthDegraded:
		return words.text("health_degraded")
	case HealthStale:
		return words.text("health_stale")
	case HealthFailed:
		return words.text("health_failed")
	default:
		return words.text("health_unconfigured")
	}
}

func replicationBadge(words copyTable, s ReplicationState) *wire.Badge {
	switch s {
	case ReplicationOK:
		return &wire.Badge{Text: words.text("repl_ok"), Tone: wire.TonePositive}
	case ReplicationFailed:
		return &wire.Badge{Text: words.text("repl_failed"), Tone: wire.ToneDanger}
	default:
		return &wire.Badge{Text: words.text("repl_not_configured"), Tone: wire.ToneNeutral}
	}
}

func commandBadge(words copyTable, o CommandOutcome) *wire.Badge {
	switch o {
	case OutcomeOK:
		return &wire.Badge{Text: words.text("cmd_ok"), Tone: wire.TonePositive}
	case OutcomeFailed:
		return &wire.Badge{Text: words.text("cmd_failed"), Tone: wire.ToneDanger}
	case OutcomeSkipped:
		return &wire.Badge{Text: words.text("cmd_skipped"), Tone: wire.ToneCaution}
	default:
		return &wire.Badge{Text: words.text("cmd_never"), Tone: wire.ToneNeutral}
	}
}

func problemTitle(words copyTable, p Problem) string {
	if p.Command != "" {
		return p.Command
	}
	switch p.Code {
	case ProblemLocalFailed:
		return words.text("local_backup")
	case ProblemRemoteFailed:
		return words.text("remote_backup")
	case ProblemStaleBackup:
		return words.text("health_stale")
	default:
		return words.text("status_label")
	}
}

func formatCounts(words copyTable, c SnapshotCounts) string {
	disk := c.TotalDisk
	if disk == "" {
		disk = "—"
	}
	return words.format(
		"counts_detail",
		"{db_d}", strconv.Itoa(c.DBDaily),
		"{db_w}", strconv.Itoa(c.DBWeekly),
		"{f_d}", strconv.Itoa(c.FilesDaily),
		"{disk}", disk,
	)
}

func formatAge(words copyTable, ts *time.Time, now time.Time) string {
	if ts == nil {
		return words.text("never")
	}
	d := now.Sub(*ts)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return words.text("age_just_now")
	case d < time.Hour:
		return words.format("age_minutes", "{n}", strconv.Itoa(int(d.Minutes())))
	case d < 48*time.Hour:
		return words.format("age_hours", "{n}", strconv.Itoa(int(math.Floor(d.Hours()))))
	default:
		return words.format("age_days", "{n}", strconv.Itoa(int(math.Floor(d.Hours()/24))))
	}
}

func formatTimestamp(ts *time.Time) string {
	if ts == nil {
		return "—"
	}
	return ts.Format("2006-01-02 15:04:05 MST")
}

func formatDuration(sec float64) string {
	if sec < 60 {
		return fmt.Sprintf("%.1fs", sec)
	}
	mins := int(sec) / 60
	rem := sec - float64(mins*60)
	return fmt.Sprintf("%dm%.0fs", mins, rem)
}

func formatBytes(b int64) string {
	const (
		kib = 1024.0
		mib = 1024.0 * 1024.0
		gib = 1024.0 * 1024.0 * 1024.0
	)
	f := float64(b)
	switch {
	case f >= gib:
		return fmt.Sprintf("%.2f GiB", f/gib)
	case f >= mib:
		return fmt.Sprintf("%.2f MiB", f/mib)
	case f >= kib:
		return fmt.Sprintf("%.1f KiB", f/kib)
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func truncateRunes(s string, limit int) string {
	if limit <= 0 || utf8.RuneCountInString(s) <= limit {
		return s
	}
	if limit == 1 {
		return "…"
	}
	n := 0
	for i := range s {
		if n == limit-1 {
			return s[:i] + "…"
		}
		n++
	}
	return s
}
