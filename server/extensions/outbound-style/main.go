// Command outbound-style runs the message-surface outbound reference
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

// program wires the real style handler into the outbound namespace. The
// Methods literal keys are the contract's "prepare" and "observe" calls;
// For(extensionID) scopes them to this manifest's contribution id.
func program() ext.Program {
	h := &styleHandler{stats: newStats()}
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
	// Some hosts and `personad extension test` ask for the manifest first.
	if len(os.Args) > 1 && os.Args[1] == "manifest" {
		_, _ = os.Stdout.Write(manifestBytes)
		return
	}
	if err := ext.Serve(context.Background(), os.Stdin, os.Stdout, program()); err != nil &&
		!errors.Is(err, io.EOF) {
		os.Exit(1)
	}
}
