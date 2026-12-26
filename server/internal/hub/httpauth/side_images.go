// Side-chat image validation and legacy-manager guards shared by the Hub's session fork and assistant aside routes.
package httpauth

import (
	"errors"
	"net/http"

	"github.com/nwverse/persona/server/internal/apierr"
	"github.com/nwverse/persona/server/internal/hub/todoids"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
)

// ValidateSideFork checks a POST /api/v1/sessions/{mid}/{sid}/fork request with side:true before contacting the node:
// the node must accept side chats, and any attached images require session_side_images_v1 and stay within the agent's
// per-message limit. Returns false once an error response has been written.
func ValidateSideFork(w http.ResponseWriter, p map[string]any, takesSides, takesSideImages bool, agent string) bool {
	if !takesSides {
		apierr.WriteCode(w, http.StatusConflict, "side_unsupported", i18n.Err("hub-session_side.node_outdated"))
		return false
	}
	rawImages, has := p["images"]
	if !has || rawImages == nil {
		return true
	}
	images, ok := rawImages.([]any)
	if !ok {
		apierr.Write(w, http.StatusBadRequest, errors.New("images must be an array"))
		return false
	}
	if len(images) == 0 {
		return true
	}
	if !takesSideImages {
		apierr.WriteCode(w, http.StatusConflict, "side_images_unsupported", i18n.Err("hub-session_side.images_node_outdated"))
		return false
	}
	return !apierr.ImagesOverLimit(w, proto.HubImageLimits.For(agent), len(images))
}

// GuardManagerImages refuses image-bearing requests targeting an older manager that lacks the route's image
// capability, while letting image-less requests and capable managers pass through unchanged.
func GuardManagerImages(w http.ResponseWriter, r *http.Request, capable bool, code, errKey string) bool {
	if capable {
		return true
	}
	withImages, ok := todoids.CheckCreate(w, r, proto.MessageBodyLimit)
	if !ok {
		return false
	}
	if withImages {
		apierr.WriteCode(w, http.StatusNotImplemented, code, i18n.Err(errKey))
		return false
	}
	return true
}

// GuardAsideImages refuses image-bearing assistant side chats targeting an older manager that has not announced
// assistant_aside_images.
func GuardAsideImages(w http.ResponseWriter, r *http.Request, capable bool) bool {
	return GuardManagerImages(w, r, capable, "assistant_aside_images_unsupported", "assistant-aside.images_unsupported")
}

// GuardHandoffImages refuses image-bearing inbox handoffs targeting an older manager that has not announced
// inbox_handoff_images.
func GuardHandoffImages(w http.ResponseWriter, r *http.Request, capable bool) bool {
	return GuardManagerImages(w, r, capable, "inbox_handoff_images_unsupported", "inbox-errors.handoff_images_unsupported")
}
