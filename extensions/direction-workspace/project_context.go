package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/nwverse/persona/sdk/go/ext"
)

type publicationBinding struct {
	Workspace string `json:"workspace_id"`
	Project   string `json:"project_id"`
	Revision  int    `json:"binding_revision"`
}

func (w *workspace) publicationBinding() publicationBinding {
	return publicationBinding{w.ID, w.Project, w.Revision}
}

type publication struct {
	Binding    publicationBinding  `json:"binding"`
	Published  publicationBinding  `json:"published"`
	Authorized bool                `json:"authorized"`
	Brief      string              `json:"brief"`
	Decisions  []publishedDecision `json:"decisions,omitempty"`
	Artifacts  []publishedArtifact `json:"artifacts,omitempty"`
}

type publishedDecision struct {
	Text   string `json:"text"`
	Status string `json:"status"`
}

type publishedArtifact struct {
	Summary string `json:"summary"`
	Public  bool   `json:"public"`
}

// projectContext is a host-only read. Ordinary MCP reads still require a bearer
// grant. A missing KB stamp (including all older grants) never opts a project in.
func (a *app) projectContext(ctx context.Context, raw json.RawMessage) (any, error) {
	if ext.Contribution(raw) != projectionTool || a.store == "" {
		return nil, refused
	}
	entries, err := os.ReadDir(filepath.Join(string(a.store), "directions"))
	if err != nil {
		return nil, refused
	}
	var rows []publication
	for _, e := range entries {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !e.IsDir() || !validID.MatchString(e.Name()) {
			continue
		}
		w, err := a.load(e.Name())
		g := w.Projection
		if err != nil || g == nil || g.Digest == "" || g.KB == nil || *g.KB != w.publicationBinding() || w.Project == "" || w.Revision <= 0 {
			continue
		}
		view := w.selectedBrief(access{Project: w.Project, Revision: w.Revision}, g.selection, true)
		row := publication{Binding: w.publicationBinding(), Published: *g.KB, Authorized: true, Brief: view.Brief}
		for _, d := range view.Decisions {
			row.Decisions = append(row.Decisions, publishedDecision{d.Text, d.Status})
		}
		for _, summary := range view.Artifacts {
			row.Artifacts = append(row.Artifacts, publishedArtifact{summary, true})
		}
		rows = append(rows, row)
	}
	return rows, nil
}
