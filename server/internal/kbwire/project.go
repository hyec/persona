package kbwire

import "time"

// ProjectSource identifies a source shared by project views. Delivery is the
// source's own state. Environment verification requires separate evidence.
type ProjectSource struct {
	ID                      string     `json:"id"`
	URL                     string     `json:"url,omitempty"`
	Refs                    []string   `json:"refs,omitempty"`
	DeliveryState           string     `json:"delivery_state,omitempty"`
	DeliveryAt              *time.Time `json:"delivery_at,omitempty"`
	EnvironmentVerification string     `json:"environment_verification,omitempty"`
}

// ProjectEvidenceRef identifies one input and the revision of it used in a rewrite.
type ProjectEvidenceRef struct {
	Ref      string `json:"ref"`
	Position string `json:"position"`
	SourceID string `json:"source_id,omitempty"`
}

// ProjectCutoff describes the exact evidence window supplied to the rewrite.
// Timeline offsets are byte positions in log.md, starting at zero and ending exclusively.
type ProjectCutoff struct {
	TimelineFrom      int64                `json:"timeline_from"`
	TimelineThrough   int64                `json:"timeline_through"`
	TimelineTruncated bool                 `json:"timeline_truncated,omitempty"`
	Sources           []ProjectEvidenceRef `json:"sources,omitempty"`
}

// ProjectFieldFreshness describes a conclusion independently of the project's update time.
type ProjectFieldFreshness struct {
	Writer                 string         `json:"writer,omitempty"`
	Source                 string         `json:"source,omitempty"`
	Cutoff                 *ProjectCutoff `json:"cutoff,omitempty"`
	LockReason             string         `json:"lock_reason,omitempty"`
	ReviewBy               string         `json:"review_by"`
	NeedsReview            bool           `json:"needs_review"`
	ReviewReason           string         `json:"review_reason,omitempty"`
	UncoveredEvidenceCount *int           `json:"uncovered_evidence_count,omitempty"`
}

// ProjectFreshness is the common projection for project list and detail reads.
type ProjectFreshness struct {
	NeedsReview  bool                             `json:"needs_review"`
	TimelineEnd  int64                            `json:"timeline_end"`
	TimelineHash string                           `json:"timeline_hash,omitempty"`
	Evidence     []ProjectEvidenceRef             `json:"evidence,omitempty"`
	Fields       map[string]ProjectFieldFreshness `json:"fields"`
}

// WorkspaceID names one workspace in the active provider.
type WorkspaceID string

// ProjectID is the canonical slug of a KB project.
type ProjectID string

// WorkspaceBinding identifies a single incarnation of a workspace's project link.
type WorkspaceBinding struct {
	WorkspaceID     WorkspaceID `json:"workspace_id"`
	ProjectID       ProjectID   `json:"project_id"`
	BindingRevision int         `json:"binding_revision"`
}

// WorkspacePublication is the experimental provider response. The publication
// stamp is captured at approval, independently of the live binding.
type WorkspacePublication struct {
	Binding    WorkspaceBinding    `json:"binding"`
	Published  WorkspaceBinding    `json:"published"`
	Authorized bool                `json:"authorized"`
	Brief      string              `json:"brief"`
	Decisions  []WorkspaceDecision `json:"decisions"`
	Artifacts  []WorkspaceArtifact `json:"artifacts"`
}

// WorkspaceDecision carries the current status of a selected decision.
type WorkspaceDecision struct {
	Text   string `json:"text"`
	Status string `json:"status"`
}

// WorkspaceArtifact carries only the visibility and summary of a selected item.
type WorkspaceArtifact struct {
	Summary string `json:"summary"`
	Public  bool   `json:"public"`
}

// ProjectDetail adds owner-only context to the HTTP response. Keep the
// extension protocol's shared Detail independent of these publications.
type ProjectDetail struct {
	*Detail
	WorkspaceContext []WorkspaceContext `json:"workspace_context,omitempty"`
}

// WorkspaceContext is the approved, read-only projection for a project reader.
type WorkspaceContext struct {
	WorkspaceBinding
	Brief     string   `json:"brief"`
	Decisions []string `json:"decisions,omitempty"`
	Artifacts []string `json:"artifacts,omitempty"`
}
