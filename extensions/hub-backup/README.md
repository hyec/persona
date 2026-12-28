# Hub Backup

Persona extension that monitors scheduled Hub backups on the Hub host, exposes a live status and redacted log view in Persona Web and Apps, triggers an on-demand `systemd` user backup service with confirmation, and sends deduplicated Inbox alerts when backups fail, degrade, or become stale.

## Why an extension on top of external timers?

Scheduled backup execution and cold recovery intentionally live outside `personad` (see `docs/operations/hub-backup.md` and `scripts/operations/persona_backup.py`) so backups keep running even if the Hub process crashes or fails an upgrade. This extension adds the observability, on-demand trigger, and alerting control plane without coupling backup reliability to the Hub process lifecycle.

## Supported `status.json` formats

1. **Upstream `scripts/operations/persona_backup.py`** (default path `~/.local/state/persona-backup/status.json`): reads per-command entries (`run`, `dr-daily`, `prune`, `copy-offsite`, `check`, `check-offsite`, `drill`), last success timestamps, and consecutive failure counts.
2. **Single-snapshot `status.json`**: reads snapshot-style status payloads (`snapshot`, `started_at`, `local_ok`, `remote_ok`, `db[]`, `local_counts`, `remote`, `error`) produced by standalone `pg_dump` / `rsync` backup scripts.

## Configuration

| Field | Default | Purpose |
| --- | --- | --- |
| `status_file` | `~/.local/state/persona-backup/status.json` | Path to the backup status JSON on the Hub host (`~/` supported). |
| `log_file` | `""` | Optional backup log path for a bounded, secret-redacted tail preview. |
| `systemd_unit` | `persona-backup.service` | Validated `.service` unit started via `systemctl --user start --no-block` when clicking **Run backup now**. Leave empty for read-only mode. |
| `stale_after_hours` | `36` | Threshold in hours since last successful backup before flagging stale and alerting. |
| `log_tail_lines` | `15` | Number of redacted trailing log lines shown in the detail page (`0` disables). |
| `alert_on_degraded` | `true` | Emit an Inbox alert when local backup succeeds but off-site/remote replication fails. |
| `triage_rules` | `""` | Custom Inbox triage rules for backup alerts; leave empty to default all alerts to **Needs you** (`action`). |

## Sandbox note

Reading host backup files outside this extension's private data directory and invoking `systemctl --user` require disabling the extension sandbox for `hub-backup` in the Hub's extension settings.

## Local verification

```sh
go -C extensions/hub-backup test -race -count=1 ./...
bash scripts/extensions/package.sh hub-backup
python3 -I scripts/extensions/check-program-version.py hub-backup
```
