// Command proposal-brief runs the document-surface outbound reference
// extension over the Persona extension protocol.
//
//persona:layer application
package main

import (
	"context"
	_ "embed"
	"errors"
	"io"
	"os"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

//go:embed manifest.json
var manifestBytes []byte

// program wires the real brief handler into the outbound namespace.
func program() ext.Program {
	h := &briefHandler{ledger: newLedger()}
	return ext.Program{
		ID:       extensionID,
		Version:  extensionVersion,
		Manifest: manifestBytes,
		Namespaces: map[string]ext.Handler{
			ext.OutboundNamespace: ext.Methods{
				"prepare": ext.Method(h.Prepare),
				// Observe answers no result; ext.Method still expects a value.
				"observe": ext.Method(func(ctx context.Context, p wire.OutboundObserveParams) (ext.Empty, error) {
					return ext.Empty{}, h.Observe(ctx, p)
				}),
			}.For(extensionID),
		},
	}
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "manifest" {
		_, _ = os.Stdout.Write(manifestBytes)
		return
	}
	if err := ext.Serve(context.Background(), os.Stdin, os.Stdout, program()); err != nil &&
		!errors.Is(err, io.EOF) {
		os.Exit(1)
	}
}
