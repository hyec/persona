package node

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

// A read of a path that is not there answers not_found, through the node's own dispatch (what goes back to the hub),
// whether the file or a folder above it is missing: the hub answers 404 and the apps say the file is gone instead of
// "the service couldn't complete this request" (#18227). The words stay the error's own, naming what is missing.
func TestReadMethodsAnswerNotFoundForAPathThatIsNotThere(t *testing.T) {
	n, home := testNode(t)
	if err := os.WriteFile(filepath.Join(home, "here.txt"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	missing := map[string]string{
		"file":   filepath.Join(home, "notes.md"),                   // its folder is there
		"folder": filepath.Join(home, "gone", "tmp", "out.txt"),     // a folder above it is not
		"top":    filepath.Join(home, "private", "tmp", "demo.txt"), // a macOS path asked of a computer without /private
	}
	for what, path := range missing {
		cases := []struct {
			method string
			params any
		}{
			{methodFileRead, map[string]any{"path": path}},
			{methodFileRead, map[string]any{"path": path, "stream": true}},
			{methodFileRead, map[string]any{"path": strings.TrimPrefix(path, home+"/"), "cwd": home}},
			{methodFileChunk, proto.FileChunkRequest{Path: path}},
			{methodFileThumb, proto.FileThumbRequest{Path: path}},
			{methodFileConvert, proto.FileConvertRequest{Path: path}},
			{methodFsList, map[string]any{"path": path}},
			{methodFsTaskList, map[string]any{"path": strings.TrimPrefix(path, home+"/"), "cwd": home}},
			{methodFsFind, map[string]any{"cwd": path}},
			{proto.MethodMachineFilesList, proto.MachineFileListRequest{Path: path}},
			{proto.MethodMachineFilesPreview, proto.MachineFilePreviewRequest{Path: path}},
			{proto.MethodMachineFilesTail, proto.MachineFileTailRequest{Path: path}},
			{proto.MethodMachineFilesChunk, proto.MachineFileChunkRequest{Path: path}},
		}
		for _, c := range cases {
			params, err := json.Marshal(c.params)
			if err != nil {
				t.Fatal(err)
			}
			_, err = n.handleMethod(context.Background(), c.method, params)
			var re *rpc.Error
			if !errors.As(err, &re) || re.Code != proto.CodeNotFound {
				t.Errorf("%s of a missing %s %s: %#v, want code %s", c.method, what, params, err, proto.CodeNotFound)
				continue
			}
			if !strings.Contains(re.Message, "no such file or directory") && !strings.Contains(re.Message, "cannot find") {
				t.Errorf("%s of a missing %s: words %q are not the lookup's own", c.method, what, re.Message)
			}
		}
	}

	// Anything else keeps its uncoded answer: the hub goes on reporting it as before.
	other := []struct {
		method string
		params any
	}{
		{methodFileRead, map[string]any{"path": filepath.Join(home, "here.txt"), "offset": 1 << 20}}, // offset outside the file
		{methodFileChunk, proto.FileChunkRequest{Path: home}},                                        // a folder, not a file
		{methodFsFind, map[string]any{"cwd": filepath.Join(home, "here.txt")}},                       // a file, not a folder
		{proto.MethodMachineFilesPreview, proto.MachineFilePreviewRequest{Path: home}},               // a folder, not a file
	}
	for _, c := range other {
		params, err := json.Marshal(c.params)
		if err != nil {
			t.Fatal(err)
		}
		_, err = n.handleMethod(context.Background(), c.method, params)
		var re *rpc.Error
		if err == nil || errors.As(err, &re) && re.Code == proto.CodeNotFound {
			t.Errorf("%s %s: %#v, want an error that is not not_found", c.method, params, err)
		}
	}
	if fc, err := n.handleMethod(context.Background(), methodFileRead, json.RawMessage(`{"path":"~/here.txt"}`)); err != nil || fc.(*FileContent).Text != "hello\n" {
		t.Fatalf("a file that is there: %+v, %v", fc, err)
	}
}

// Off-limits secret paths answer machine_file_boundary through RPC dispatch so the hub returns 403 Forbidden
// instead of 502 Bad Gateway, while internal openRegular/readFile callers keep errors.Is(err, errOffLimits) (#45523).
func TestReadMethodsAnswerBoundaryForOffLimitsPaths(t *testing.T) {
	n, home := testNode(t)
	profileSecret := filepath.Join(home, ".persona", "agy-profiles", "oauth", "home", ".gemini", "antigravity-cli", "antigravity-oauth-token-unified")
	if err := os.MkdirAll(filepath.Dir(profileSecret), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(profileSecret, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	sshKey := filepath.Join(home, ".ssh", "id_rsa")
	if err := os.MkdirAll(filepath.Dir(sshKey), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sshKey, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{profileSecret, sshKey} {
		cases := []struct {
			method string
			params any
		}{
			{methodFileRead, map[string]any{"path": path}},
			{methodFileChunk, proto.FileChunkRequest{Path: path}},
			{methodFileThumb, proto.FileThumbRequest{Path: path}},
			{methodFileConvert, proto.FileConvertRequest{Path: path, To: "pdf"}},
		}
		for _, c := range cases {
			params, err := json.Marshal(c.params)
			if err != nil {
				t.Fatal(err)
			}
			_, err = n.handleMethod(context.Background(), c.method, params)
			var re *rpc.Error
			if !errors.As(err, &re) || re.Code != proto.CodeMachineFileBoundary {
				t.Errorf("%s on off-limits %s: got %#v, want rpc.Error code %s", c.method, path, err, proto.CodeMachineFileBoundary)
			}
		}
	}
}
