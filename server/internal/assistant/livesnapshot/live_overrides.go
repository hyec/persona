package livesnapshot

import "github.com/nwverse/persona/server/internal/prompts"

// ApplyLiveOverrides populates the live snapshot's deduplicated ToneCard and DirectionNotes
// override sections (including explicit cleared notices when an owner-facing conversation has
// no active tone card after a set was saved, or when direction records loaded cleanly and hold
// no active notes). When direction records fail to load, the direction-notes section is omitted
// rather than issuing a spurious retraction.
func ApplyLiveOverrides(c *prompts.AssistantContext, background, cleanRound bool, toneOwner string, toneOwnerCleared, directionsLoaded, hasDirection, notesActive bool, notes prompts.DirectionNotes) {
	c.ToneCard = toneOwner
	if background || cleanRound {
		return
	}
	c.ToneCardCleared = toneOwnerCleared && toneOwner == ""
	if directionsLoaded && (c.Leader || hasDirection) {
		if c.Leader || notesActive {
			c.DirectionNotes = prompts.RenderDirectionNotes(notes)
		}
		c.DirectionNotesCleared = c.DirectionNotes == ""
	}
}
