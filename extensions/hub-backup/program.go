//persona:layer library
package main

import (
	"context"
	"errors"
	"os"
	"sync/atomic"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

const ExtensionID = "hub-backup"

type deps struct {
	now       func() time.Time
	homeDir   func() (string, error)
	readFile  func(path string, maxBytes int64) ([]byte, error)
	readTail  func(path string, maxLines int) ([]string, error)
	triggerer TriggerRunner
}

func defaultDeps() deps {
	return deps{
		now:       time.Now,
		homeDir:   os.UserHomeDir,
		readFile:  readBoundedFile,
		readTail:  readTailLines,
		triggerer: newSystemdRunner(),
	}
}

type service struct {
	deps   deps
	config atomic.Pointer[Config]
	locale atomic.Pointer[string]
}

func newService(d deps) *service {
	s := &service{deps: d}
	home, _ := d.homeDir()
	def, _ := ParseConfig(nil, home)
	s.config.Store(&def)
	loc := "en"
	s.locale.Store(&loc)
	return s
}

// Program returns the Persona extension program for hub-backup.
func Program() ext.Program {
	return programWithDeps(defaultDeps())
}

func programWithDeps(d deps) ext.Program {
	svc := newService(d)
	return ext.Program{
		ID:       ExtensionID,
		Version:  version,
		Manifest: manifest,
		Init: func(_ context.Context, init *ext.Init, _ *ext.Hub) (map[string]any, error) {
			if init == nil {
				return nil, errors.New("hub-backup: nil init params")
			}
			home, _ := svc.deps.homeDir()
			cfg, err := ParseConfig(init.InitializeParams.Config, home)
			if err != nil {
				return nil, err
			}
			svc.config.Store(&cfg)
			return nil, nil
		},
		UI: map[string]ext.Page{
			PageID:     {Render: svc.renderUI, Action: svc.handleAction},
			OverviewID: {Render: svc.renderUI},
		},
		Namespaces: map[string]ext.Handler{
			"connector": svc.connectorHandler(),
		},
	}
}

func (s *service) currentConfig() Config {
	if c := s.config.Load(); c != nil {
		return *c
	}
	return Config{}
}

func (s *service) currentLocale() string {
	if l := s.locale.Load(); l != nil && *l != "" {
		return *l
	}
	return "en"
}

func (s *service) setLocale(locale string) {
	if locale != "" {
		l := locale
		s.locale.Store(&l)
	}
}

func (s *service) evaluate(cfg Config) BackupReport {
	var (
		raw []byte
		err error
	)
	if cfg.StatusFile != "" {
		raw, err = s.deps.readFile(cfg.StatusFile, maxStatusFileBytes)
	}
	return EvaluateStatus(raw, err, cfg, s.deps.now())
}

func (s *service) renderUI(ctx context.Context, req *ext.UIRequest) (*wire.View, error) {
	if req == nil {
		return nil, errors.New("hub-backup: nil UI request")
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	s.setLocale(req.Locale)
	cfg := s.currentConfig()
	report := s.evaluate(cfg)

	var (
		logLines []string
		logErr   error
	)
	if req.Contribution != OverviewID && cfg.LogFile != "" && cfg.LogTailLines > 0 {
		logLines, logErr = s.deps.readTail(cfg.LogFile, cfg.LogTailLines)
	}
	return renderView(req.UIParams, report, cfg, logLines, logErr), nil
}

func (s *service) handleAction(ctx context.Context, req *ext.UIRequest) (*wire.ActionResult, error) {
	if req == nil {
		return nil, errors.New("hub-backup: nil UI action request")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.setLocale(req.Locale)
	words := wordsFor(req.Locale)
	cfg := s.currentConfig()

	var toast string
	switch req.Action {
	case ActionRefresh, "":
		toast = words.text("toast_refreshed")
	case ActionRunBackup:
		res := s.deps.triggerer.Start(ctx, cfg.SystemdUnit)
		toast = formatTriggerToast(words, cfg.SystemdUnit, res)
	default:
		return nil, &ext.Error{Code: "invalid", Message: "unknown action: " + req.Action}
	}

	view, err := s.renderUI(ctx, req)
	if err != nil {
		return nil, err
	}
	if req.Hub != nil {
		_ = req.Hub.Invalidate("")
		_ = req.Hub.ConnectorChanged(ConnectorID, "")
	}
	return &wire.ActionResult{View: view, Toast: toast}, nil
}

func formatTriggerToast(words copyTable, unit SystemdUnit, res TriggerResult) string {
	switch res.Outcome {
	case TriggerStarted:
		return words.format("toast_started", "{unit}", unit.String())
	case TriggerDisabled:
		return words.text("toast_disabled")
	case TriggerUnsupportedOS:
		return words.text("toast_unsupported")
	case TriggerBinaryMissing:
		return words.text("toast_missing_bin")
	default:
		detail := truncateRunes(res.Detail, 160)
		return words.format("toast_failed", "{unit}", unit.String(), "{detail}", detail)
	}
}
