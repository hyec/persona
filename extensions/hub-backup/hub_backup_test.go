package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/exttest"
	"github.com/nwverse/persona/sdk/go/wire"
)

type fakeRunner struct {
	calls  []SystemdUnit
	result TriggerResult
}

func (f *fakeRunner) Start(_ context.Context, unit SystemdUnit) TriggerResult {
	f.calls = append(f.calls, unit)
	if !unit.Enabled() {
		return TriggerResult{Outcome: TriggerDisabled}
	}
	return f.result
}

func TestConformance(t *testing.T) {
	dir := t.TempDir()
	statusPath := filepath.Join(dir, "status.json")
	if err := os.WriteFile(statusPath, []byte(`{
		"run": {"last_result": "ok", "last_success": "2026-12-28T03:30:00Z", "last_end": "2026-12-28T03:31:00Z", "last_seconds": 60.0, "consecutive_failures": 0}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	prog := programWithDeps(deps{
		now:       func() time.Time { return time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC) },
		homeDir:   func() (string, error) { return dir, nil },
		readFile:  func(_ string, max int64) ([]byte, error) { return readBoundedFile(statusPath, max) },
		readTail:  readTailLines,
		triggerer: &fakeRunner{result: TriggerResult{Outcome: TriggerStarted}},
	})
	exttest.Check(t, manifest, exttest.Serve(t, prog))
}

func TestParseConfigAndSystemdUnit(t *testing.T) {
	cfg, err := ParseConfig(nil, "/home/tester")
	if err != nil {
		t.Fatalf("ParseConfig default failed: %v", err)
	}
	if cfg.StatusFile != "/home/tester/.local/state/persona-backup/status.json" {
		t.Fatalf("unexpected default status_file: %q", cfg.StatusFile)
	}
	if !cfg.SystemdUnit.Enabled() || cfg.SystemdUnit.String() != "persona-backup.service" {
		t.Fatalf("unexpected default systemd_unit: %q", cfg.SystemdUnit.String())
	}
	if cfg.StaleAfterHours != defaultStaleAfterHours || cfg.LogTailLines != defaultLogTailLines || !cfg.AlertOnDegraded {
		t.Fatalf("unexpected default numeric/bool config: %+v", cfg)
	}

	// Empty systemd_unit disables manual trigger.
	cfg2, err := ParseConfig(json.RawMessage(`{"status_file":"~/b/status.json","systemd_unit":"","stale_after_hours":9999,"log_tail_lines":-5,"alert_on_degraded":false}`), "/home/tester")
	if err != nil {
		t.Fatalf("ParseConfig custom failed: %v", err)
	}
	if cfg2.SystemdUnit.Enabled() {
		t.Fatal("expected disabled systemd_unit")
	}
	if cfg2.StaleAfterHours != maxStaleAfterHours {
		t.Fatalf("expected clamped stale_after_hours=%d, got %d", maxStaleAfterHours, cfg2.StaleAfterHours)
	}
	if cfg2.LogTailLines != 0 {
		t.Fatalf("expected clamped log_tail_lines=0, got %d", cfg2.LogTailLines)
	}
	if cfg2.AlertOnDegraded {
		t.Fatal("expected alert_on_degraded=false")
	}

	for _, bad := range []string{
		"persona-backup",
		"persona-backup.timer",
		"../evil.service",
		"foo.service; rm -rf /",
		"bad space.service",
	} {
		if _, err := ParseSystemdUnit(bad); err == nil {
			t.Errorf("expected ParseSystemdUnit(%q) to fail", bad)
		}
	}
	for _, good := range []string{"", "persona-hub-backup.service", "backup@prod_01.service"} {
		if _, err := ParseSystemdUnit(good); err != nil {
			t.Errorf("expected ParseSystemdUnit(%q) to succeed, got %v", good, err)
		}
	}
}

func TestEvaluateStatusOperatorCommands(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	cfg := Config{StatusFile: "/tmp/status.json", StaleAfterHours: 6, AlertOnDegraded: true}

	t.Run("healthy", func(t *testing.T) {
		raw := []byte(`{
			"run": {"last_result":"ok","last_success":"2026-12-28T10:00:00Z","last_end":"2026-12-28T10:01:00Z","last_seconds":58.2,"consecutive_failures":0},
			"copy-offsite": {"last_result":"ok","last_success":"2026-12-28T03:35:00Z","last_end":"2026-12-28T03:36:00Z","last_seconds":42.0,"consecutive_failures":0},
			"drill": {"last_result":"ok","last_success":"2026-12-20T04:00:00Z","last_end":"2026-12-20T04:02:00Z","last_seconds":120.0,"consecutive_failures":0}
		}`)
		r := EvaluateStatus(raw, nil, cfg, now)
		if r.Kind != ReportKindOperatorCommands || r.Health != HealthHealthy {
			t.Fatalf("want operator_commands/healthy, got %s/%s (problems=%+v)", r.Kind, r.Health, r.Problems)
		}
		if r.NeedsInboxAlert(cfg) {
			t.Fatal("healthy report should not alert")
		}
	})

	t.Run("stale", func(t *testing.T) {
		raw := []byte(`{
			"run": {"last_result":"ok","last_success":"2026-12-28T01:00:00Z","last_end":"2026-12-28T01:01:00Z","last_seconds":40.0,"consecutive_failures":0}
		}`)
		r := EvaluateStatus(raw, nil, cfg, now)
		if r.Health != HealthStale {
			t.Fatalf("want stale, got %s", r.Health)
		}
		if !r.NeedsInboxAlert(cfg) {
			t.Fatal("stale report must alert")
		}
	})

	t.Run("offsite_degraded", func(t *testing.T) {
		raw := []byte(`{
			"run": {"last_result":"ok","last_success":"2026-12-28T11:00:00Z","last_end":"2026-12-28T11:01:00Z","last_seconds":40.0,"consecutive_failures":0},
			"copy-offsite": {"last_result":"failed","last_failure":"2026-12-28T03:40:00Z","last_end":"2026-12-28T03:40:00Z","consecutive_failures":2,"last_error":"S3 timeout password=topsecret"}
		}`)
		r := EvaluateStatus(raw, nil, cfg, now)
		if r.Health != HealthDegraded || r.RemoteState != ReplicationFailed {
			t.Fatalf("want degraded/remote_failed, got %s/%s", r.Health, r.RemoteState)
		}
		if strings.Contains(r.Problems[0].Detail, "topsecret") {
			t.Fatalf("secret leaked in problem detail: %q", r.Problems[0].Detail)
		}
		if !r.NeedsInboxAlert(cfg) {
			t.Fatal("degraded report should alert when alert_on_degraded=true")
		}
		cfgMuted := cfg
		cfgMuted.AlertOnDegraded = false
		if r.NeedsInboxAlert(cfgMuted) {
			t.Fatal("degraded report should not alert when alert_on_degraded=false")
		}
	})

	t.Run("primary_failed", func(t *testing.T) {
		raw := []byte(`{
			"run": {"last_result":"failed","last_success":"2026-12-28T11:00:00Z","last_failure":"2026-12-28T11:30:00Z","consecutive_failures":1,"last_error":"pg_dump postgres://u:s3cr3t@127.0.0.1:5432/db failed"}
		}`)
		r := EvaluateStatus(raw, nil, cfg, now)
		if r.Health != HealthFailed {
			t.Fatalf("want failed, got %s", r.Health)
		}
		if strings.Contains(r.Problems[0].Detail, "s3cr3t") {
			t.Fatalf("postgres password leaked: %q", r.Problems[0].Detail)
		}
	})
}

func TestEvaluateStatusSnapshotFormat(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	cfg := Config{StatusFile: "/tmp/status.json", StaleAfterHours: 36, AlertOnDegraded: true}

	t.Run("healthy_snapshot", func(t *testing.T) {
		raw := []byte(`{
			"snapshot": "2026-12-28T033000+0800",
			"week": "2026-W53",
			"started_at": "2026-12-28T03:30:00+08:00",
			"local_ok": true,
			"remote_ok": true,
			"error": null,
			"duration_sec": 55.3,
			"db": [
				{"db_name": "persona", "size_bytes": 1922326, "toc_entries": 504},
				{"db_name": "persona_manager", "size_bytes": 217538668, "toc_entries": 1568}
			],
			"local_counts": {"db_daily": 2, "db_weekly": 1, "files_daily": 2, "total_disk": "7.2G"},
			"remote": {"duration_sec": 7.8, "remote_db_daily": "2", "remote_db_weekly": "1", "remote_files_daily": "2", "remote_total_du": "7.2G"}
		}`)
		r := EvaluateStatus(raw, nil, cfg, now)
		if r.Kind != ReportKindSnapshot || r.Health != HealthHealthy {
			t.Fatalf("want snapshot/healthy, got %s/%s (problems=%+v)", r.Kind, r.Health, r.Problems)
		}
		if len(r.Databases) != 2 || r.LocalCounts == nil || r.RemoteCounts == nil || r.RemoteCounts.DBDaily != 2 {
			t.Fatalf("unexpected snapshot parsed fields: %+v", r)
		}
	})

	t.Run("remote_failed_degraded", func(t *testing.T) {
		raw := []byte(`{
			"snapshot": "2026-12-28T033000+0800",
			"started_at": "2026-12-28T03:30:00+08:00",
			"local_ok": true,
			"remote_ok": false,
			"error": "remote_sync: ssh timed out"
		}`)
		r := EvaluateStatus(raw, nil, cfg, now)
		if r.Health != HealthDegraded || r.LocalState != ReplicationOK || r.RemoteState != ReplicationFailed {
			t.Fatalf("want degraded/ok/failed, got %s/%s/%s", r.Health, r.LocalState, r.RemoteState)
		}
	})

	t.Run("missing_and_permission_errors", func(t *testing.T) {
		rMissing := EvaluateStatus(nil, os.ErrNotExist, cfg, now)
		if rMissing.Health != HealthUnconfigured || rMissing.NeedsInboxAlert(cfg) {
			t.Fatalf("missing file should be unconfigured without inbox spam, got %s", rMissing.Health)
		}
		rPerm := EvaluateStatus(nil, os.ErrPermission, cfg, now)
		if rPerm.Health != HealthFailed || !rPerm.SandboxHint {
			t.Fatalf("permission error should be failed with SandboxHint, got %s hint=%v", rPerm.Health, rPerm.SandboxHint)
		}
	})
}

func TestRedactAndTailLines(t *testing.T) {
	in := strings.Join([]string{
		`connect postgres://alice:superpass@127.0.0.1:5432/persona`,
		`Authorization: Bearer abc.def.ghi`,
		`Authorization: Basic dXNlcjpwYXNz`,
		`token=mysecret`,
		`PGPASSWORD=my_pg_pass`,
		`RESTIC_PASSWORD="correct horse battery"`,
		`AWS_SECRET_ACCESS_KEY='two word key'`,
		`{"password": "json horse phrase", "api_key": "quoted secret val"}`,
		`jd_0123456789abcdef sk-1234567890 AKIAIOSFODNN7EXAMPLE`,
	}, " ")
	out := RedactSensitive(in)
	for _, leaked := range []string{
		"superpass", "abc.def.ghi", "dXNlcjpwYXNz", "mysecret",
		"my_pg_pass", "correct", "horse", "battery",
		"two word", "json", "phrase", "quoted secret",
		"jd_0123456789abcdef", "sk-1234567890", "AKIAIOSFODNN7EXAMPLE",
	} {
		if strings.Contains(out, leaked) {
			t.Errorf("RedactSensitive leaked %q in %q", leaked, out)
		}
	}

	// Unterminated quoted secrets (e.g. truncated log lines) must still be redacted without
	// swallowing subsequent safe lines.
	unterminatedCases := []struct {
		name     string
		in       string
		leaks    []string
		preserve []string
	}{
		{
			name:  "unterminated_double_quote_single_token",
			in:    `token:"abc123secret`,
			leaks: []string{"abc123secret"},
		},
		{
			name:  "unterminated_double_quote_with_spaces",
			in:    `password:"correct horse battery`,
			leaks: []string{"correct", "horse", "battery"},
		},
		{
			name:  "unterminated_single_quote_with_spaces",
			in:    `api_key='two word secret`,
			leaks: []string{"two", "word", "secret"},
		},
		{
			name:  "unterminated_trailing_backslash",
			in:    `RESTIC_PASSWORD="trailing\`,
			leaks: []string{"trailing"},
		},
		{
			name:     "multiline_unterminated_preserves_next_line",
			in:       "password:\"line1 secret\nbackup completed cleanly ok=true",
			leaks:    []string{"line1", "secret"},
			preserve: []string{"backup completed cleanly ok=true"},
		},
		{
			name:     "crlf_unterminated_preserves_next_line",
			in:       "token=\"crlf secret\r\nnext_line_safe=1",
			leaks:    []string{"crlf", "secret"},
			preserve: []string{"next_line_safe=1"},
		},
		{
			name:     "closed_json_preserves_neighbor_fields",
			in:       `{"password": "escaped \"inner\" secret", "status": "ok"}`,
			leaks:    []string{"escaped", "inner", "secret"},
			preserve: []string{`"status": "ok"`},
		},
	}
	for _, tc := range unterminatedCases {
		t.Run(tc.name, func(t *testing.T) {
			got := RedactSensitive(tc.in)
			for _, leak := range tc.leaks {
				if strings.Contains(got, leak) {
					t.Errorf("RedactSensitive(%q) leaked %q in %q", tc.in, leak, got)
				}
			}
			for _, want := range tc.preserve {
				if !strings.Contains(got, want) {
					t.Errorf("RedactSensitive(%q) dropped %q in %q", tc.in, want, got)
				}
			}
		})
	}

	// Write a log larger than maxLogReadBytes and verify tail reads cleanly without partial first line.
	dir := t.TempDir()
	logPath := filepath.Join(dir, "backup.log")
	var b strings.Builder
	for i := 0; i < 2000; i++ {
		b.WriteString("2026-12-28 line padding payload with password=hidden1234567890 text\n")
	}
	b.WriteString("FINAL_MARKER_OK\n")
	if err := os.WriteFile(logPath, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	lines, err := readTailLines(logPath, 5)
	if err != nil {
		t.Fatalf("readTailLines failed: %v", err)
	}
	if len(lines) != 5 || lines[4] != "FINAL_MARKER_OK" {
		t.Fatalf("unexpected tail lines: %#v", lines)
	}
	if strings.Contains(strings.Join(lines, "\n"), "hidden1234567890") {
		t.Fatal("password leaked in tail lines")
	}
}

func TestSystemdRunner(t *testing.T) {
	unit, err := ParseSystemdUnit("persona-backup.service")
	if err != nil {
		t.Fatal(err)
	}

	// Non-Linux returns unsupported_os cleanly.
	rMac := &systemdRunner{goos: "darwin"}
	if res := rMac.Start(context.Background(), unit); res.Outcome != TriggerUnsupportedOS {
		t.Fatalf("want unsupported_os, got %+v", res)
	}

	// Linux executes systemctl --user start --no-block <unit>.
	var gotArgs []string
	rLinux := &systemdRunner{
		goos:     "linux",
		lookPath: func(string) (string, error) { return "/usr/bin/systemctl", nil },
		runCmd: func(_ context.Context, name string, args ...string) ([]byte, error) {
			gotArgs = append([]string{name}, args...)
			return nil, nil
		},
	}
	if res := rLinux.Start(context.Background(), unit); res.Outcome != TriggerStarted {
		t.Fatalf("want started, got %+v", res)
	}
	want := "/usr/bin/systemctl --user start --no-block persona-backup.service"
	if strings.Join(gotArgs, " ") != want {
		t.Fatalf("want %q, got %q", want, strings.Join(gotArgs, " "))
	}

	// Command failure redacts error output.
	rFail := &systemdRunner{
		goos:     "linux",
		lookPath: func(string) (string, error) { return "/usr/bin/systemctl", nil },
		runCmd: func(_ context.Context, _ string, _ ...string) ([]byte, error) {
			return []byte("failed with token=secret999"), errors.New("exit status 1")
		},
	}
	resFail := rFail.Start(context.Background(), unit)
	if resFail.Outcome != TriggerFailed || strings.Contains(resFail.Detail, "secret999") {
		t.Fatalf("unexpected fail result: %+v", resFail)
	}
}

func TestConnectorInboxAlertAndSettle(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	currentRaw := []byte(`{"snapshot":"2026-12-28T033000+0800","started_at":"2026-12-28T03:30:00+08:00","local_ok":false,"remote_ok":false,"error":"disk full"}`)

	svc := newService(deps{
		now:       func() time.Time { return now },
		homeDir:   func() (string, error) { return "/home/tester", nil },
		readFile:  func(_ string, _ int64) ([]byte, error) { return currentRaw, nil },
		readTail:  readTailLines,
		triggerer: &fakeRunner{result: TriggerResult{Outcome: TriggerStarted}},
	})

	// Failed backup emits one action-tier Inbox item with stable fingerprint.
	collected1, err := svc.connInboxCollect(context.Background(), wire.ConnectorParams{Contribution: ConnectorID})
	if err != nil {
		t.Fatalf("collect failed: %v", err)
	}
	if len(collected1.Things) != 1 {
		t.Fatalf("want 1 alert thing, got %d", len(collected1.Things))
	}
	thing := collected1.Things[0]
	if thing.Thread != AlertThread || thing.Kind != AlertKind || thing.Tier != wire.ConnectorTierAction || thing.Last == "" {
		t.Fatalf("unexpected alert thing: %+v", thing)
	}

	// Same state produces identical Last fingerprint (no duplicate spam).
	collected2, err := svc.connInboxCollect(context.Background(), wire.ConnectorParams{Contribution: ConnectorID})
	if err != nil {
		t.Fatal(err)
	}
	if collected2.Things[0].Last != thing.Last {
		t.Fatalf("fingerprint drifted for identical incident: %q vs %q", thing.Last, collected2.Things[0].Last)
	}

	// While still failing, settle does not clear the open thread.
	notSettled, err := svc.connInboxSettle(context.Background(), wire.ConnectorSettleParams{Contribution: ConnectorID, Threads: []string{AlertThread}})
	if err != nil || len(notSettled.Settled) != 0 {
		t.Fatalf("expected thread to stay open while failing, got %+v err=%v", notSettled, err)
	}

	// Once backup recovers, collect returns empty and settle closes the thread.
	currentRaw = []byte(`{"snapshot":"2026-12-28T113000+0800","started_at":"2026-12-28T11:30:00+08:00","local_ok":true,"remote_ok":true,"error":null}`)
	collectedOK, err := svc.connInboxCollect(context.Background(), wire.ConnectorParams{Contribution: ConnectorID})
	if err != nil || len(collectedOK.Things) != 0 {
		t.Fatalf("expected 0 alerts after recovery, got %d err=%v", len(collectedOK.Things), err)
	}
	settled, err := svc.connInboxSettle(context.Background(), wire.ConnectorSettleParams{Contribution: ConnectorID, Threads: []string{AlertThread}})
	if err != nil || settled.Settled[AlertThread] == "" {
		t.Fatalf("expected AlertThread to settle after recovery, got %+v err=%v", settled, err)
	}
}

func TestUIActionsAndConfirmGuard(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	runner := &fakeRunner{result: TriggerResult{Outcome: TriggerStarted}}
	svc := newService(deps{
		now:     func() time.Time { return now },
		homeDir: func() (string, error) { return "/home/tester", nil },
		readFile: func(_ string, _ int64) ([]byte, error) {
			return []byte(`{"run":{"last_result":"ok","last_success":"2026-12-28T11:00:00Z","last_end":"2026-12-28T11:01:00Z","last_seconds":30}}`), nil
		},
		readTail:  readTailLines,
		triggerer: runner,
	})

	// Detail page must expose a confirmation-guarded run_backup button.
	v, err := svc.renderUI(context.Background(), &ext.UIRequest{UIParams: wire.UIParams{Contribution: PageID, Locale: "zh-Hans"}})
	if err != nil {
		t.Fatal(err)
	}
	foundRunBtn := false
	for _, sec := range v.Sections {
		for _, item := range sec.Items {
			if item.Action != nil && item.Action.ID == ActionRunBackup {
				foundRunBtn = true
				if item.Action.Confirm == "" {
					t.Fatal("run_backup button must carry explicit confirmation prompt")
				}
			}
		}
	}
	if !foundRunBtn {
		t.Fatal("run_backup button missing when systemd_unit is enabled")
	}

	// Executing run_backup calls runner once and returns toast + refreshed view.
	res, err := svc.handleAction(context.Background(), &ext.UIRequest{UIParams: wire.UIParams{Contribution: PageID, Action: ActionRunBackup, Locale: "en"}})
	if err != nil {
		t.Fatalf("handleAction run_backup failed: %v", err)
	}
	if len(runner.calls) != 1 || runner.calls[0].String() != defaultSystemdUnit {
		t.Fatalf("unexpected runner calls: %+v", runner.calls)
	}
	if res.View == nil || !strings.Contains(res.Toast, defaultSystemdUnit) {
		t.Fatalf("unexpected action result: %+v", res)
	}

	// Unknown action returns invalid error.
	if _, err := svc.handleAction(context.Background(), &ext.UIRequest{UIParams: wire.UIParams{Contribution: PageID, Action: "bogus"}}); err == nil {
		t.Fatal("expected error for unknown action")
	}
}

func TestManifestDeclaresTriageRulesAndFallback(t *testing.T) {
	var m struct {
		Contributes struct {
			Connectors []struct {
				ID           string   `json:"id"`
				Capabilities []string `json:"capabilities"`
			} `json:"connectors"`
		} `json:"contributes"`
		Configuration struct {
			Properties map[string]struct {
				Type string `json:"type"`
			} `json:"properties"`
		} `json:"configuration"`
	}
	if err := json.Unmarshal(authorManifest, &m); err != nil {
		t.Fatalf("unmarshal authorManifest: %v", err)
	}
	prop, ok := m.Configuration.Properties["triage_rules"]
	if !ok || prop.Type != "string" {
		t.Fatalf("manifest must declare top-level string triage_rules, got %+v (ok=%v)", prop, ok)
	}
	if len(m.Contributes.Connectors) != 1 {
		t.Fatalf("expected 1 connector, got %d", len(m.Contributes.Connectors))
	}
	caps := strings.Join(m.Contributes.Connectors[0].Capabilities, ",")
	for _, want := range []string{"status", "inbox", "fallback"} {
		if !strings.Contains(caps, want) {
			t.Fatalf("connector capabilities %q missing %q", caps, want)
		}
	}
}

func TestConnectorStatusStaysOKForAlertableStates(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name      string
		raw       []byte
		readErr   error
		wantState string
	}{
		{
			name:      "failed_backup_stays_ok_for_inbox_collect",
			raw:       []byte(`{"snapshot":"2026-12-28T033000+0800","started_at":"2026-12-28T03:30:00+08:00","local_ok":false,"remote_ok":false,"error":"pg_dump failed"}`),
			wantState: wire.ConnectorStateOk,
		},
		{
			name:      "stale_backup_stays_ok_for_inbox_collect",
			raw:       []byte(`{"snapshot":"2026-12-20T033000+0800","started_at":"2026-12-20T03:30:00+08:00","local_ok":true,"remote_ok":true,"error":null}`),
			wantState: wire.ConnectorStateOk,
		},
		{
			name:      "degraded_backup_stays_ok_for_inbox_collect",
			raw:       []byte(`{"snapshot":"2026-12-28T113000+0800","started_at":"2026-12-28T11:30:00+08:00","local_ok":true,"remote_ok":false,"error":"ssh timeout"}`),
			wantState: wire.ConnectorStateOk,
		},
		{
			name:      "permission_error_stays_ok_so_alert_still_delivers",
			readErr:   os.ErrPermission,
			wantState: wire.ConnectorStateOk,
		},
		{
			name:      "unconfigured_is_not_configured",
			readErr:   os.ErrNotExist,
			wantState: wire.ConnectorStateNotConfigured,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := newService(deps{
				now:       func() time.Time { return now },
				homeDir:   func() (string, error) { return "/home/tester", nil },
				readFile:  func(_ string, _ int64) ([]byte, error) { return tc.raw, tc.readErr },
				readTail:  readTailLines,
				triggerer: &fakeRunner{result: TriggerResult{Outcome: TriggerStarted}},
			})
			st, err := svc.connStatus(context.Background(), wire.ConnectorParams{Contribution: ConnectorID})
			if err != nil {
				t.Fatalf("connStatus err: %v", err)
			}
			if st.State != tc.wantState {
				t.Fatalf("want connector state %q, got %q (account=%q err=%q)", tc.wantState, st.State, st.Account, st.Error)
			}
		})
	}
}

func TestConnectorForwardsTriageRules(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	failedRaw := []byte(`{"snapshot":"2026-12-28T033000+0800","started_at":"2026-12-28T03:30:00+08:00","local_ok":false,"remote_ok":false,"error":"disk full"}`)

	svc := newService(deps{
		now:       func() time.Time { return now },
		homeDir:   func() (string, error) { return "/home/tester", nil },
		readFile:  func(_ string, _ int64) ([]byte, error) { return failedRaw, nil },
		readTail:  readTailLines,
		triggerer: &fakeRunner{result: TriggerResult{Outcome: TriggerStarted}},
	})
	cfg, err := ParseConfig(json.RawMessage(`{"triage_rules":"Only local DB failure is action; off-site delay is fyi."}`), "/home/tester")
	if err != nil {
		t.Fatal(err)
	}
	svc.config.Store(&cfg)

	res, err := svc.connInboxCollect(context.Background(), wire.ConnectorParams{Contribution: ConnectorID})
	if err != nil || len(res.Things) != 1 {
		t.Fatalf("expected 1 thing, got %d err=%v", len(res.Things), err)
	}
	thing := res.Things[0]
	if thing.Rules != "Only local DB failure is action; off-site delay is fyi." {
		t.Fatalf("unexpected Rules: %q", thing.Rules)
	}
	if thing.Tier != "" {
		t.Fatalf("expected empty Tier when custom triage_rules are set, got %q", thing.Tier)
	}
	if thing.Extra == nil || thing.Extra.RuleTier != wire.ConnectorTierAction {
		t.Fatalf("expected Extra.RuleTier=%q fallback, got %+v", wire.ConnectorTierAction, thing.Extra)
	}
}
