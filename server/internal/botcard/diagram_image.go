package botcard

import (
	"context"
	"errors"
	"fmt"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/botcard/diagramimage"
)

// ErrDiagramUploadUnavailable is returned by DiagramImageElement when no
// uploader was supplied; callers should omit the image rather than fail.
var ErrDiagramUploadUnavailable = errors.New("botcard: diagram image uploader unavailable")

// DiagramPNG renders a validated wire diagram component to a deterministic PNG
// (≈1400 px wide, aspect preserved) suitable for Feishu image upload. Feishu
// Card JSON cannot run SVG/JS, so diagram components are rasterized through
// the same allowlisted primitive vocabulary the web client draws.
//
// Font handling: a CJK-capable TTF/OTF is discovered from Options-free
// defaults (DIAGRAMIMAGE_FONT_PATH, the user fonts dir and standard font
// directories). When no font is available the image still contains all
// shapes and text is omitted, so callers always get a valid picture. Use
// diagramimage.RenderPNG directly for explicit Options or ErrNoFont.
func DiagramPNG(e *wire.Component) ([]byte, error) {
	return diagramimage.RenderPNG(e, diagramimage.Options{})
}

// DiagramImageUploader is the upload capability a Feishu send path has. Both
// botport.Bot and modules/lark/feishubot.Client satisfy it with the same
// UploadImage(ctx, filename, png) (image_key, error) signature.
type DiagramImageUploader interface {
	UploadImage(ctx context.Context, filename string, data []byte) (string, error)
}

// DiagramImageElement renders e, uploads the PNG through up and returns the
// documented Feishu Card 2.0 img element (ImageBlock). It returns an error when
// rendering or upload fails; callers fail open by omitting the diagram rather
// than dropping the whole card.
func DiagramImageElement(ctx context.Context, e *wire.Component, up DiagramImageUploader) (map[string]any, error) {
	if e == nil {
		return nil, diagramimage.ErrInvalidDiagram
	}
	if up == nil {
		return nil, ErrDiagramUploadUnavailable
	}
	pngBytes, err := DiagramPNG(e)
	if err != nil {
		return nil, err
	}
	key, err := up.UploadImage(ctx, "diagram.png", pngBytes)
	if err != nil {
		return nil, err
	}
	el := ImageBlock(key, e.Alt)
	if el == nil {
		// ImageBlock rejects an empty/malformed key. Never return (nil, nil):
		// callers must be able to distinguish "nothing to send" from success.
		return nil, fmt.Errorf("botcard: diagram uploader returned an invalid image key")
	}
	return el, nil
}

// DiagramImageHook is the optional seam the pure Feishu view compiler consults
// for a wire "diagram" it cannot draw natively. Production wiring (the
// persona-view Feishu send path, which owns a request-scoped uploader)
// registers a function that renders + uploads and returns an ImageBlock. When
// nil — the default, and the state until that send path is wired — diagram
// components are omitted from the compiled card, exactly as before this slice.
// A nil element or non-nil error makes the compiler skip that diagram
// fail-open.
var DiagramImageHook func(e *wire.Component) (map[string]any, error)

// viewDiagramImageElements asks the registered hook for an image element. It
// never panics on a nil/unset hook.
func viewDiagramImageElements(e *wire.Component) []any {
	if DiagramImageHook == nil || e == nil {
		return nil
	}
	el, err := DiagramImageHook(e)
	if err != nil || el == nil {
		return nil
	}
	return []any{el}
}
