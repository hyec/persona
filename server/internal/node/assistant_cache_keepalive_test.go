//go:build !node_shard || node_assistant

package node

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/node/agentexec"
	nodeassistant "github.com/nwverse/persona/server/internal/node/assistant"
	"github.com/nwverse/persona/server/internal/node/sessionexec/record/recordwire"
	"github.com/nwverse/persona/server/internal/proto"
)

const cacheFixtureBody = `{"model":"example-model","system":[{"type":"text","text":"fixture prompt","cache_control":{"type":"ephemeral","ttl":"1h"}}],"messages":[{"role":"user","content":"fixture"}],"max_tokens":100,"stream":true}`

// The isolated fake CLI uses the last --settings env over its launcher's process
// env, as Claude does. It calls a fake provider, then emits that provider message
// id on the root stream. It never invokes a real CLI or reads real configuration.
const cacheWirePython = `import json, os, sys, urllib.request
args=sys.argv[1:]
base=os.environ.get('ANTHROPIC_BASE_URL','')
for i, arg in enumerate(args):
 if arg=='--settings' and i+1<len(args):
  try:
   with open(args[i+1]) as f: base=json.load(f).get('env',{}).get('ANTHROPIC_BASE_URL',base)
  except FileNotFoundError: pass
body=os.environ['CACHE_FIXTURE_BODY'].encode()
req=urllib.request.Request(base.rstrip('/')+'/v1/messages',body,{'Content-Type':'application/json','X-Api-Key':'fixture-key'})
with urllib.request.urlopen(req,timeout=5) as r: raw=r.read().decode()
for line in raw.splitlines():
 if line.startswith('data: '):
  e=json.loads(line[6:])
  if e.get('type')=='message_start':
   print(json.dumps({'type':'stream_event','parent_tool_use_id':('tool_child' if os.environ.get('CACHE_FIXTURE_CHILD') else None),'event':e}),flush=True)
`

// cacheBase is where the cache proxy of p's runner listens, "" for none.
func cacheBase(p *nodeassistant.Process) string { return p.RunnerProc().Endpoints().CacheBase }

// cacheProxyOf is the proxy the node keeps p's prompt cache warm with.
func cacheProxyOf(n *Node, p *nodeassistant.Process) nodeassistant.WarmProxy {
	return n.cacheWarmPool().Proxy(p.ID())
}

func TestAssistantCacheProxyScopeAndLauncherPrecedence(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		allow, managed, override bool
	}{{"main", true, false, false}, {"lead", true, true, false}, {"background", false, false, false}, {"worker", false, false, false}, {"child", false, false, false}, {"override", true, false, true}, {"inherited-child", true, false, false}} {
		t.Run(tc.name, func(t *testing.T) {
			f := cliTestBash(t)
			t.Setenv("CACHE_FIXTURE_BODY", cacheFixtureBody)
			if tc.name == "inherited-child" {
				t.Setenv("CACHE_FIXTURE_CHILD", "1")
			}
			writeFile(t, filepath.Join(f.dir, "cache-wire.py"), cacheWirePython)
			script := strings.Replace(fakeCLI, `*'"type":"user"'*)`, `*'"type":"user"'*)`+"\n      python3 \"$CLI_FAKE_DIR/cache-wire.py\" \"$@\"", 1)
			replaceFakeClaude(t, script)
			var requests atomic.Int32
			var marked atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && r.URL.Path == "/" && slices.Contains(portProbeAgents, r.Header.Get("User-Agent")) {
					// A Persona node on the machine running these tests (they run under its agents) finds this server
					// among an agent's ports and probes it (ports.go). It is not a provider request: counted, it let
					// the wait below pass before the CLI's own request and failed the byte check.
					return
				}
				b, _ := io.ReadAll(r.Body)
				requests.Add(1)
				if r.Header.Get("X-Persona-Request-Kind") == "cache-keepalive" {
					marked.Add(1)
					_, _ = io.WriteString(w, `{"usage":{"cache_read_input_tokens":1234,"cache_creation_input_tokens":0,"output_tokens":1}}`)
					return
				}
				if string(b) != cacheFixtureBody {
					t.Error("normal provider bytes changed")
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, "data: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_fixture\",\"model\":\"example-model\",\"usage\":{\"input_tokens\":1,\"cache_creation_input_tokens\":1234}}}\n\n")
			}))
			defer upstream.Close()
			launcher := "gw"
			if tc.managed {
				f.fakeLaunch(t)
				f.n.setManaged([]proto.ManagedLauncher{{Name: launcher, Kind: "api", BaseURL: upstream.URL, Model: "example-model"}})
			} else {
				rc := fmt.Sprintf("gw() { export ANTHROPIC_BASE_URL=%q; command claude \"$@\"; }\n", upstream.URL)
				if tc.override {
					file := filepath.Join(os.Getenv("HOME"), "override.json")
					writeFile(t, file, fmt.Sprintf(`{"env":{"ANTHROPIC_BASE_URL":%q}}`, upstream.URL))
					rc = fmt.Sprintf("gw() { command claude \"$@\" --settings %q; }\n", file)
				}
				writeFile(t, filepath.Join(os.Getenv("HOME"), ".zshrc"), rc)
				settleFile(t, filepath.Join(os.Getenv("HOME"), ".zshrc"))
				writeFile(t, filepath.Join(os.Getenv("HOME"), ".bashrc"), rc)
				settleFile(t, filepath.Join(os.Getenv("HOME"), ".bashrc"))
			}
			e := cliExec()
			e.Model = "example-model"
			e.IsMain = tc.name == "main"
			e.FollowsSetting = tc.name == "lead" || tc.name == "background"
			policy := &assistantwire.CacheKeepalive{Enabled: true, IntervalMinutes: 55, MaxRequests: 24}
			if tc.allow {
				e.CacheKeepalive = policy
			}
			p, err := f.n.spawnClaude(newUUID(), t.TempDir(), launcher, false, false, e)
			if err != nil {
				t.Fatal(err)
			}
			defer f.n.stopAssistant(p.ID())
			if (cacheBase(p) != "") != tc.allow {
				t.Fatal("wrong process got a proxy")
			}
			// A send marks the conversation busy before it writes (writeQueuedAgain); the turn's result clears it. Without
			// that, f.idle below could pass before the node read the provider's message_start, and Tick found nothing yet.
			p.HoldTurn()
			if err := p.Write([]byte(`{"type":"user","message":{"role":"user","content":"fixture"}}`)); err != nil {
				t.Fatal(err)
			}
			cliWait(t, "fake provider request", func() bool { return requests.Load() == 1 })
			f.idle(t, p.ID())
			// The result clears busy before it sends the turn's last delta, the clear of its live text: wait for that too,
			// or it can land between the snapshots below and read as the refresh's output.
			cliWait(t, "the turn's live text cleared", func() bool {
				f.fh.mu.Lock()
				defer f.fh.mu.Unlock()
				return len(f.fh.deltas) > 0 && f.fh.deltas[len(f.fh.deltas)-1] == ""
			})
			var barrier any
			if err := f.n.peer.Call(context.Background(), "assistant.lark", map[string]any{}, &barrier); err != nil {
				t.Fatal(err)
			}
			f.fh.mu.Lock()
			deltas, interactions := len(f.fh.deltas), len(f.fh.asked)
			f.fh.mu.Unlock()
			before := f.file("stdin.jsonl")
			if tc.allow {
				cacheProxyOf(f.n, p).Tick(context.Background(), time.Now().Add(55*time.Minute), policy, true)
			}
			want := int32(0)
			if tc.allow && !tc.override && tc.name != "inherited-child" {
				want = 1
			}
			if marked.Load() != want {
				t.Fatalf("refreshes %d want %d", marked.Load(), want)
			}
			if f.file("stdin.jsonl") != before {
				t.Fatal("keepalive wrote a conversation input")
			}
			if err := f.n.peer.Call(context.Background(), "assistant.lark", map[string]any{}, &barrier); err != nil {
				t.Fatal(err)
			}
			f.fh.mu.Lock()
			afterDeltas, afterInteractions := len(f.fh.deltas), len(f.fh.asked)
			newDeltas := slices.Clone(f.fh.deltas[deltas:])
			f.fh.mu.Unlock()
			if afterDeltas != deltas || afterInteractions != interactions {
				t.Fatalf("refresh emitted UI output or interactions: deltas %q, interactions %d -> %d", newDeltas, interactions, afterInteractions)
			}
			if want == 1 {
				// Idle reaping releases the CLI, but its Runner still owns the snapshot.
				p.Stop()
				select {
				case <-p.Exited():
				case <-time.After(10 * time.Second):
					t.Fatal("hosted CLI did not release")
				}
				select {
				case <-p.RunnerProc().Done():
					t.Fatal("idle release discarded the warm cache")
				default:
				}
				f.fh.mu.Lock()
				f.fh.model = map[string]any{"launcher": launcher, "model": e.Model, "model_fingerprint": e.Fingerprint, "is_main": e.IsMain, "cache_keepalive": policy}
				f.fh.mu.Unlock()
				f.n.sweepCacheWarm(context.Background(), time.Now().Add(110*time.Minute))
				cliWait(t, "the authorized reaper's refresh", func() bool { return marked.Load() == 2 })
				old := p.RunnerProc()
				next, err := f.n.spawnClaude(p.ID(), p.StartedWith().Cwd, launcher, true, false, e)
				if err != nil {
					t.Fatal(err)
				}
				if next.RunnerProc() == old {
					t.Fatal("resume reused the released CLI")
				}
				select {
				case <-old.Done():
				default:
					t.Fatal("old cache runner was not retired before resume")
				}
				cliWait(t, "cached conversation resumes", func() bool { return strings.Contains(f.file("cli-argv"), "--resume "+p.ID()) })
				p = next

				f.fh.mu.Lock()
				delete(f.fh.model, "cache_keepalive")
				f.fh.mu.Unlock()
				lookAtCacheWarm(f.n, time.Now().Add(165*time.Minute))
				if marked.Load() != 2 {
					t.Fatal("removed role kept refreshing")
				}
			}
			if strings.Contains(f.log.String(), "fixture-key") || strings.Contains(f.log.String(), "fixture prompt") {
				t.Fatal("private log")
			}
		})
	}
}

// lookAtCacheWarm is sweepCacheWarm that returns when its looks are over.
func lookAtCacheWarm(n *Node, now time.Time) {
	for _, c := range n.cacheWarmPool().Checks() {
		n.checkCacheWarm(context.Background(), c, now)
		c.Done()
	}
}

// A main or lead conversation on a Persona-managed Claude launcher whose gateway is an HTTPS address (#12786): the
// start mounts the proxy in its settings, which win over the provider's own ANTHROPIC_BASE_URL that `personad launch`
// puts in the process environment; the proxy forwards to that HTTPS gateway. A start the manager gave no role (as a
// session.send without one did) runs straight on the gateway.
func TestAssistantCacheProxyMountsForHTTPSManagedLauncher(t *testing.T) {
	const gateway = "https://gateway.example/anthropic"
	for _, tc := range []struct {
		name  string
		allow bool
	}{{"attested", true}, {"no-role", false}} {
		t.Run(tc.name, func(t *testing.T) {
			f := cliTestBash(t)
			f.fakeLaunch(t)
			f.n.setManaged([]proto.ManagedLauncher{{Name: "gw", Kind: "api", BaseURL: gateway, Model: "example-model"}})
			e := cliExec()
			e.Model = "example-model"
			e.IsMain = true
			if tc.allow {
				e.CacheKeepalive = &assistantwire.CacheKeepalive{Enabled: true, IntervalMinutes: 55, MaxRequests: 24}
			}
			c := f.n.assistantCompactionPolicy("gw", t.TempDir(), "", e)
			if !c.endpointKnown || c.endpoint != gateway {
				t.Fatalf("managed endpoint %q known=%v", c.endpoint, c.endpointKnown)
			}
			id := newUUID()
			p, err := f.n.spawnClaude(id, t.TempDir(), "gw", false, false, e)
			if err != nil {
				t.Fatal(err)
			}
			defer f.n.stopAssistant(p.ID())
			if mounted := cacheBase(p) != ""; mounted != tc.allow {
				t.Fatalf("proxy mounted: %v, want %v", mounted, tc.allow)
			}
			dir := f.n.dir
			if dir == "" {
				dir = filepath.Join(f.n.home, ".persona")
			}
			b, err := os.ReadFile(filepath.Join(dir, "launcher-settings", "assistant-compact-"+id+".json"))
			if err != nil {
				t.Fatal(err)
			}
			var s struct {
				Env map[string]any `json:"env"`
			}
			if err := json.Unmarshal(b, &s); err != nil {
				t.Fatal(err)
			}
			base, _ := s.Env["ANTHROPIC_BASE_URL"].(string)
			if tc.allow {
				if base != cacheBase(p) || !strings.HasPrefix(base, "http://127.0.0.1:") {
					t.Fatalf("settings base %q, want the proxy", base)
				}
				if s.Env[nodeassistant.PromptCaching1hEnv] != "1" {
					t.Fatalf("settings %s = %v: Claude Code would declare only a five-minute cache, which Replay refuses", nodeassistant.PromptCaching1hEnv, s.Env[nodeassistant.PromptCaching1hEnv])
				}
				if f.n.cacheWarmPool().Proxy(id) == nil {
					t.Fatal("proxy not registered for refreshes")
				}
			} else if strings.HasPrefix(base, "http://127.0.0.1:") {
				t.Fatalf("unattested start points at a proxy: %q", base)
			} else if _, set := s.Env[nodeassistant.PromptCaching1hEnv]; set {
				t.Fatalf("unattested start asks for one-hour cache writes")
			}
		})
	}
}

func TestAssistantCacheProxyMergesLoopbackNoProxy(t *testing.T) {
	const gateway = "https://gateway.example/anthropic"
	const proxyAddr = "http://proxy.example:3128"
	policy := &assistantwire.CacheKeepalive{Enabled: true, IntervalMinutes: 55, MaxRequests: 24}

	clearProxyEnv := func(t *testing.T) {
		t.Helper()
		for _, k := range nodeassistant.ProxyEnvKeys() {
			t.Setenv(k, "")
			_ = os.Unsetenv(k)
		}
	}

	readCompactEnv := func(t *testing.T, f *cliFixture, id string) map[string]any {
		t.Helper()
		dir := f.n.dir
		if dir == "" {
			dir = filepath.Join(f.n.home, ".persona")
		}
		b, err := os.ReadFile(filepath.Join(dir, "launcher-settings", "assistant-compact-"+id+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var s struct {
			Env map[string]any `json:"env"`
		}
		if err := json.Unmarshal(b, &s); err != nil {
			t.Fatal(err)
		}
		return s.Env
	}

	t.Run("managed proxy with empty NoProxy does not inherit host wildcard", func(t *testing.T) {
		clearProxyEnv(t)
		f := cliTestBash(t)
		f.fakeLaunch(t)
		t.Setenv("NO_PROXY", "host.example,*")
		t.Setenv("no_proxy", "*")
		writeFile(t, filepath.Join(f.n.home, ".claude", "settings.json"), `{"env":{"NO_PROXY":"*","no_proxy":"*"}}`)
		f.n.setManaged([]proto.ManagedLauncher{{Name: "gw", Kind: "api", BaseURL: gateway, Model: "example-model", Proxy: proxyAddr}})

		e := cliExec()
		e.Model = "example-model"
		e.IsMain = true
		e.ConfigDir = "default"
		e.CacheKeepalive = policy
		id := newUUID()
		p, err := f.n.spawnClaude(id, t.TempDir(), "gw", false, false, e)
		if err != nil {
			t.Fatal(err)
		}
		defer f.n.stopAssistant(p.ID())

		env := readCompactEnv(t, f, id)
		if env["NO_PROXY"] != "127.0.0.1,localhost" || env["no_proxy"] != "127.0.0.1,localhost" {
			t.Fatalf("settings NO_PROXY=%q no_proxy=%q, want 127.0.0.1,localhost", env["NO_PROXY"], env["no_proxy"])
		}
		if envValue(nowOf(p).Cmd.Env, "NO_PROXY") != "127.0.0.1,localhost" || envValue(nowOf(p).Cmd.Env, "no_proxy") != "127.0.0.1,localhost" {
			t.Fatalf("process NO_PROXY=%q no_proxy=%q, want 127.0.0.1,localhost", envValue(nowOf(p).Cmd.Env, "NO_PROXY"), envValue(nowOf(p).Cmd.Env, "no_proxy"))
		}
	})

	t.Run("managed proxy with NoProxy merges loopback without dropping entries", func(t *testing.T) {
		clearProxyEnv(t)
		f := cliTestBash(t)
		f.fakeLaunch(t)
		f.n.setManaged([]proto.ManagedLauncher{{Name: "gw", Kind: "api", BaseURL: gateway, Model: "example-model", Proxy: proxyAddr, NoProxy: "gw.example.com"}})

		e := cliExec()
		e.Model = "example-model"
		e.IsMain = true
		e.ConfigDir = "default"
		e.CacheKeepalive = policy
		id := newUUID()
		p, err := f.n.spawnClaude(id, t.TempDir(), "gw", false, false, e)
		if err != nil {
			t.Fatal(err)
		}
		defer f.n.stopAssistant(p.ID())

		env := readCompactEnv(t, f, id)
		want := "127.0.0.1,localhost,gw.example.com"
		if env["NO_PROXY"] != want || env["no_proxy"] != want {
			t.Fatalf("settings NO_PROXY=%q no_proxy=%q, want %q", env["NO_PROXY"], env["no_proxy"], want)
		}
	})

	t.Run("managed follow-host proxy preserves launcher NoProxy and host NO_PROXY in both spellings", func(t *testing.T) {
		clearProxyEnv(t)
		f := cliTestBash(t)
		f.fakeLaunch(t)
		t.Setenv("HTTP_PROXY", proxyAddr)
		t.Setenv("NO_PROXY", ".corp.example")
		f.n.setManaged([]proto.ManagedLauncher{{Name: "gw", Kind: "api", BaseURL: gateway, Model: "example-model", NoProxy: "gw.example.com"}})

		e := cliExec()
		e.Model = "example-model"
		e.IsMain = true
		e.ConfigDir = "default"
		e.CacheKeepalive = policy
		id := newUUID()
		p, err := f.n.spawnClaude(id, t.TempDir(), "gw", false, false, e)
		if err != nil {
			t.Fatal(err)
		}
		defer f.n.stopAssistant(p.ID())

		env := readCompactEnv(t, f, id)
		want := "127.0.0.1,localhost,gw.example.com,.corp.example"
		if env["NO_PROXY"] != want || env["no_proxy"] != want {
			t.Fatalf("settings NO_PROXY=%q no_proxy=%q, want %q", env["NO_PROXY"], env["no_proxy"], want)
		}
	})

	t.Run("managed without own proxy preserves user settings NO_PROXY without overwriting", func(t *testing.T) {
		clearProxyEnv(t)
		f := cliTestBash(t)
		f.fakeLaunch(t)
		t.Setenv("NO_PROXY", "host.example")
		writeFile(t, filepath.Join(f.n.home, ".claude", "settings.json"), `{"env":{"HTTP_PROXY":"`+proxyAddr+`","NO_PROXY":".internal.example"}}`)
		f.n.setManaged([]proto.ManagedLauncher{{Name: "gw", Kind: "api", BaseURL: gateway, Model: "example-model"}})

		e := cliExec()
		e.Model = "example-model"
		e.IsMain = true
		e.ConfigDir = "default"
		e.CacheKeepalive = policy
		id := newUUID()
		p, err := f.n.spawnClaude(id, t.TempDir(), "gw", false, false, e)
		if err != nil {
			t.Fatal(err)
		}
		defer f.n.stopAssistant(p.ID())

		env := readCompactEnv(t, f, id)
		want := "127.0.0.1,localhost,.internal.example"
		if env["NO_PROXY"] != want || env["no_proxy"] != want {
			t.Fatalf("settings NO_PROXY=%q no_proxy=%q, want %q", env["NO_PROXY"], env["no_proxy"], want)
		}
	})

	t.Run("managed wildcard NoProxy stays wildcard", func(t *testing.T) {
		clearProxyEnv(t)
		f := cliTestBash(t)
		f.fakeLaunch(t)
		f.n.setManaged([]proto.ManagedLauncher{{Name: "gw", Kind: "api", BaseURL: gateway, Model: "example-model", NoProxy: "*"}})

		e := cliExec()
		e.Model = "example-model"
		e.IsMain = true
		e.ConfigDir = "default"
		e.CacheKeepalive = policy
		id := newUUID()
		p, err := f.n.spawnClaude(id, t.TempDir(), "gw", false, false, e)
		if err != nil {
			t.Fatal(err)
		}
		defer f.n.stopAssistant(p.ID())

		env := readCompactEnv(t, f, id)
		if env["NO_PROXY"] != "*" || env["no_proxy"] != "*" {
			t.Fatalf("settings NO_PROXY=%q no_proxy=%q, want *", env["NO_PROXY"], env["no_proxy"])
		}
	})

	t.Run("unmanaged launcher merges existing settings and shell NO_PROXY per spelling", func(t *testing.T) {
		clearProxyEnv(t)
		f := cliTestBash(t)
		cwd := t.TempDir()
		rc := fmt.Sprintf("export ALL_PROXY=%q\ngw() { export ANTHROPIC_BASE_URL=%q; command claude \"$@\"; }\n", proxyAddr, gateway)
		writeFile(t, filepath.Join(os.Getenv("HOME"), ".zshrc"), rc)
		settleFile(t, filepath.Join(os.Getenv("HOME"), ".zshrc"))
		writeFile(t, filepath.Join(os.Getenv("HOME"), ".bashrc"), rc)
		settleFile(t, filepath.Join(os.Getenv("HOME"), ".bashrc"))
		writeFile(t, filepath.Join(f.n.home, ".claude", "settings.json"), `{"env":{"no_proxy":".corp.example,localhost"}}`)
		writeFile(t, filepath.Join(cwd, ".claude", "settings.json"), `{"env":{"NO_PROXY":".proj.example"}}`)

		e := cliExec()
		e.Model = "example-model"
		e.IsMain = true
		e.ConfigDir = "default"
		e.CacheKeepalive = policy
		id := newUUID()
		p, err := f.n.spawnClaude(id, cwd, "gw", false, false, e)
		if err != nil {
			t.Fatal(err)
		}
		defer f.n.stopAssistant(p.ID())

		env := readCompactEnv(t, f, id)
		if env["NO_PROXY"] != "127.0.0.1,localhost,.proj.example" {
			t.Fatalf("settings NO_PROXY=%q, want 127.0.0.1,localhost,.proj.example", env["NO_PROXY"])
		}
		if env["no_proxy"] != "127.0.0.1,localhost,.corp.example" {
			t.Fatalf("settings no_proxy=%q, want 127.0.0.1,localhost,.corp.example", env["no_proxy"])
		}
		if envValue(nowOf(p).Cmd.Env, "NO_PROXY") != "127.0.0.1,localhost,.proj.example" || envValue(nowOf(p).Cmd.Env, "no_proxy") != "127.0.0.1,localhost,.corp.example" {
			t.Fatalf("process NO_PROXY=%q no_proxy=%q", envValue(nowOf(p).Cmd.Env, "NO_PROXY"), envValue(nowOf(p).Cmd.Env, "no_proxy"))
		}
	})
}

// End-to-end verification of both issue A (loopback proxy bypass in NO_PROXY/no_proxy
// prevents 503 when HTTP_PROXY is set) and issue B (cachewarm.Proxy forwards normal
// requests and background keepalive ticks through the launcher's effective proxy).
const cacheWireProxyPython = `import json, os, sys, urllib.request
args=sys.argv[1:]
for i, arg in enumerate(args):
 if arg=='--settings' and i+1<len(args):
  try:
   with open(args[i+1]) as f:
    for k, v in json.load(f).get('env',{}).items():
     os.environ[k]=str(v)
  except FileNotFoundError: pass
base=os.environ.get('ANTHROPIC_BASE_URL','')
body=os.environ['CACHE_FIXTURE_BODY'].encode()
req=urllib.request.Request(base.rstrip('/')+'/v1/messages',body,{'Content-Type':'application/json','X-Api-Key':'fixture-key'})
with urllib.request.urlopen(req,timeout=5) as r: raw=r.read().decode()
for line in raw.splitlines():
 if line.startswith('data: '):
  e=json.loads(line[6:])
  if e.get('type')=='message_start':
   print(json.dumps({'type':'stream_event','parent_tool_use_id':None,'event':e}),flush=True)
`

func TestAssistantCacheProxyEndToEndLoopbackBypassAndUpstreamProxy(t *testing.T) {
	for _, tc := range []struct {
		name    string
		managed bool
	}{
		{"managed_proxy_empty_noproxy", true},
		{"unmanaged_shell_proxy", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, k := range nodeassistant.ProxyEnvKeys() {
				t.Setenv(k, "")
				_ = os.Unsetenv(k)
			}
			f := cliTestBash(t)
			t.Setenv("CACHE_FIXTURE_BODY", cacheFixtureBody)
			writeFile(t, filepath.Join(f.dir, "cache-wire-proxy.py"), cacheWireProxyPython)
			script := strings.Replace(fakeCLI, `*'"type":"user"'*)`, `*'"type":"user"'*)`+"\n      python3 \"$CLI_FAKE_DIR/cache-wire-proxy.py\" \"$@\"", 1)
			replaceFakeClaude(t, script)

			var loopback503 atomic.Int32
			var normalViaProxy atomic.Int32
			var keepaliveViaProxy atomic.Int32
			fakeProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				host := strings.ToLower(r.URL.Hostname())
				if host == "127.0.0.1" || host == "localhost" {
					loopback503.Add(1)
					http.Error(w, "loopback request misrouted to HTTP proxy", http.StatusServiceUnavailable)
					return
				}
				if host != "upstream.example" {
					http.Error(w, "unexpected upstream host", http.StatusBadGateway)
					return
				}
				_, _ = io.ReadAll(r.Body)
				if r.Header.Get("X-Persona-Request-Kind") == "cache-keepalive" {
					keepaliveViaProxy.Add(1)
					_, _ = io.WriteString(w, `{"usage":{"cache_read_input_tokens":2345,"cache_creation_input_tokens":0,"output_tokens":1}}`)
					return
				}
				normalViaProxy.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, "data: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_proxied\",\"model\":\"example-model\",\"usage\":{\"input_tokens\":1,\"cache_creation_input_tokens\":2345}}}\n\n")
			}))
			defer fakeProxy.Close()

			const upstreamBase = "http://upstream.example/provider"
			launcher := "gw"
			if tc.managed {
				f.fakeLaunch(t)
				f.n.setManaged([]proto.ManagedLauncher{{
					Name: launcher, Kind: "api", BaseURL: upstreamBase, Model: "example-model", Proxy: fakeProxy.URL,
				}})
			} else {
				rc := fmt.Sprintf("gw() { export ANTHROPIC_BASE_URL=%q HTTP_PROXY=%q NO_PROXY=.corp.example; command claude \"$@\"; }\n", upstreamBase, fakeProxy.URL)
				writeFile(t, filepath.Join(os.Getenv("HOME"), ".zshrc"), rc)
				settleFile(t, filepath.Join(os.Getenv("HOME"), ".zshrc"))
				writeFile(t, filepath.Join(os.Getenv("HOME"), ".bashrc"), rc)
				settleFile(t, filepath.Join(os.Getenv("HOME"), ".bashrc"))
			}

			policy := &assistantwire.CacheKeepalive{Enabled: true, IntervalMinutes: 55, MaxRequests: 24}
			e := cliExec()
			e.Model = "example-model"
			e.IsMain = true
			e.CacheKeepalive = policy
			p, err := f.n.spawnClaude(newUUID(), t.TempDir(), launcher, false, false, e)
			if err != nil {
				t.Fatal(err)
			}
			defer f.n.stopAssistant(p.ID())
			if cacheBase(p) == "" {
				t.Fatal("cache proxy not mounted")
			}

			p.HoldTurn()
			if err := p.Write([]byte(`{"type":"user","message":{"role":"user","content":"fixture"}}`)); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if t.Failed() {
					tail := p.LastState().Stderr
					t.Logf("cmd=%q exited=%v stderr=%q log=%q argv=%q stdin=%q", nowOf(p).Cmd.Args, !p.Alive(), tail, f.log.String(), f.file("cli-argv"), f.file("stdin.jsonl"))
				}
			})
			cliWait(t, "proxied upstream request", func() bool { return normalViaProxy.Load() == 1 })
			f.idle(t, p.ID())

			cacheProxyOf(f.n, p).Tick(context.Background(), time.Now().Add(55*time.Minute), policy, true)
			if got := loopback503.Load(); got != 0 {
				t.Fatalf("loopback requests sent to HTTP proxy = %d, want 0", got)
			}
			if got := keepaliveViaProxy.Load(); got != 1 {
				t.Fatalf("keepalive requests through launcher proxy = %d, want 1", got)
			}
		})
	}
}

func TestCacheWarmEffectiveProxyRouting(t *testing.T) {
	clearProxyEnv := func(t *testing.T) {
		t.Helper()
		fakeClaudeHomeBash(t, "exit 0\n")
		for _, k := range nodeassistant.ProxyEnvKeys() {
			t.Setenv(k, "")
			_ = os.Unsetenv(k)
		}
	}
	resolveURL := func(t *testing.T, env map[string]string, target string) string {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, target, nil)
		if err != nil {
			t.Fatal(err)
		}
		u, err := nodeassistant.CacheWarmProxyFunc(env)(req)
		if err != nil {
			t.Fatalf("proxy func error for %s: %v", target, err)
		}
		if u == nil {
			return ""
		}
		return u.String()
	}

	t.Run("managed launcher proxy used when node has no global proxy", func(t *testing.T) {
		clearProxyEnv(t)
		home := t.TempDir()
		n := &Node{home: home, dir: filepath.Join(home, ".persona")}
		n.setManaged([]proto.ManagedLauncher{{Name: "m", Kind: "api", BaseURL: "https://gateway.example", Proxy: "http://model-proxy.example:8080"}})
		c := assistantCompaction{endpoint: "https://gateway.example", endpointKnown: true}
		got := n.claudeEffectiveProxyEnv("m", t.TempDir(), "", "", c)
		if u := resolveURL(t, got, "https://gateway.example/v1/messages"); u != "http://model-proxy.example:8080" {
			t.Fatalf("proxy = %q, want http://model-proxy.example:8080", u)
		}
	})

	t.Run("managed launcher NoProxy wildcard bypasses node global proxy", func(t *testing.T) {
		clearProxyEnv(t)
		t.Setenv("HTTPS_PROXY", "http://node-proxy.example:8080")
		t.Setenv("HTTP_PROXY", "http://node-proxy.example:8080")
		home := t.TempDir()
		n := &Node{home: home, dir: filepath.Join(home, ".persona")}
		n.setManaged([]proto.ManagedLauncher{{Name: "m", Kind: "api", BaseURL: "https://gateway.example", NoProxy: "*"}})
		c := assistantCompaction{endpoint: "https://gateway.example", endpointKnown: true}
		got := n.claudeEffectiveProxyEnv("m", t.TempDir(), "", "", c)
		if u := resolveURL(t, got, "https://gateway.example/v1/messages"); u != "" {
			t.Fatalf("proxy = %q, want direct", u)
		}
	})

	t.Run("managed launcher proxy and Env override node global proxy", func(t *testing.T) {
		clearProxyEnv(t)
		t.Setenv("HTTPS_PROXY", "http://node-proxy.example:8080")
		home := t.TempDir()
		n := &Node{home: home, dir: filepath.Join(home, ".persona")}
		n.setManaged([]proto.ManagedLauncher{
			{Name: "other", Kind: "api", BaseURL: "https://gateway.example", Proxy: "http://other-proxy.example:9090"},
			{Name: "cleared", Kind: "api", BaseURL: "https://gateway.example", Env: "HTTPS_PROXY=\nHTTP_PROXY="},
			{Name: "all", Kind: "api", BaseURL: "https://gateway.example", Env: "HTTPS_PROXY=\nALL_PROXY=socks5://socks-proxy.example:1080"},
		})
		c := assistantCompaction{endpoint: "https://gateway.example", endpointKnown: true}
		if u := resolveURL(t, n.claudeEffectiveProxyEnv("other", t.TempDir(), "", "", c), "https://gateway.example/v1/messages"); u != "http://other-proxy.example:9090" {
			t.Fatalf("other proxy = %q", u)
		}
		if u := resolveURL(t, n.claudeEffectiveProxyEnv("cleared", t.TempDir(), "", "", c), "https://gateway.example/v1/messages"); u != "" {
			t.Fatalf("cleared proxy = %q, want direct", u)
		}
		if u := resolveURL(t, n.claudeEffectiveProxyEnv("all", t.TempDir(), "", "", c), "https://gateway.example/v1/messages"); u != "socks5://socks-proxy.example:1080" {
			t.Fatalf("all proxy = %q", u)
		}
	})

	t.Run("managed launcher strips dead inherited proxies when gateway answers directly", func(t *testing.T) {
		clearProxyEnv(t)
		alive, dead := proxyPorts(t)
		t.Setenv("HTTP_PROXY", dead)
		t.Setenv("HTTPS_PROXY", dead)
		for _, file := range []string{".bashrc", ".zshrc"} {
			writeFile(t, filepath.Join(os.Getenv("HOME"), file), "export http_proxy="+shellQuote(dead)+"\n")
		}
		home := t.TempDir()
		profile := filepath.Join(home, ".claude")
		writeFile(t, filepath.Join(profile, "settings.json"), `{"env":{"https_proxy":"`+dead+`"}}`)
		n := &Node{home: home, dir: filepath.Join(home, ".persona")}
		n.setManaged([]proto.ManagedLauncher{{Name: "m", Kind: "api", BaseURL: alive}})
		c := assistantCompaction{endpoint: alive, endpointKnown: true, profile: profile}
		got := n.claudeEffectiveProxyEnv("m", t.TempDir(), "", profile, c)
		for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
			if got[k] != "" {
				t.Fatalf("dead proxy %s not stripped: %q", k, got[k])
			}
		}
		if u := resolveURL(t, got, "https://gateway.example/v1/messages"); u != "" {
			t.Fatalf("proxy after dead-proxy strip = %q, want direct", u)
		}
	})

	t.Run("managed launcher routes with the shell proxy and bypass", func(t *testing.T) {
		clearProxyEnv(t)
		alive, _ := proxyPorts(t)
		home := os.Getenv("HOME")
		for _, file := range []string{".bashrc", ".zshrc"} {
			writeFile(t, filepath.Join(home, file), "export HTTPS_PROXY="+shellQuote(alive)+" no_proxy=direct.example\n")
		}
		n := &Node{home: home}
		n.setManaged([]proto.ManagedLauncher{{Name: "managed", Kind: "api"}})
		got := n.claudeEffectiveProxyEnv("managed", "", "", "", assistantCompaction{endpoint: "https://direct.example"})
		if u := resolveURL(t, got, "https://direct.example/v1/messages"); u != "" {
			t.Fatalf("shell no_proxy was ignored: %s", u)
		}
		if u := resolveURL(t, got, "https://other.example/v1/messages"); u != alive {
			t.Fatalf("shell HTTPS_PROXY = %q, want %q", u, alive)
		}
	})
}

func TestCacheWarmBreakerCooldownAndPolicyReset(t *testing.T) {
	logs := &syncBuffer{}
	n := assistantNode(t)
	n.logger = log.New(logs, "", 0)
	const launcher = "gateway"
	const upstream = "https://upstream.example/private-provider-path"
	l := proto.ManagedLauncher{Name: launcher, Kind: "api", BaseURL: upstream}
	n.setManaged([]proto.ManagedLauncher{l})
	route := nodeassistant.NewWarmRoute(launcher, upstream)
	stamp := n.cacheWarmLauncherStamp(launcher)
	b := n.cacheWarmPool().Breaker()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	b.SetNow(func() time.Time { return now })
	if !b.Trip(route, stamp) {
		t.Fatal("initial trip did not open cooldown")
	}
	c := assistantCompaction{endpointKnown: true, endpoint: upstream}
	e := modelExecution{CacheKeepalive: &assistantwire.CacheKeepalive{Enabled: true, IntervalMinutes: 55, MaxRequests: 24}}
	if p, upper, lower := n.startCacheWarmWith(newUUID(), launcher, "", "", "", c, e, false); p != nil || upper != "" || lower != "" {
		t.Fatal("active cooldown did not bypass proxy setup")
	}
	if got := logs.String(); !strings.Contains(got, "launcher=gateway circuit=bypassed") || strings.Contains(got, "upstream.example") || strings.Contains(got, "private-provider-path") {
		t.Fatalf("unexpected bypass log %q", got)
	}
	l.NoProxy = "upstream.example"
	n.setManaged([]proto.ManagedLauncher{l})
	newStamp := n.cacheWarmLauncherStamp(launcher)
	if b.Bypassed(route, newStamp) || !b.Trip(route, newStamp) {
		t.Fatal("updated launcher settings inherited a stale cooldown")
	}
	if _, err := nodeCall(t, n, "assistant.cache_clear", map[string]any{"session_id": newUUID()}); err != nil {
		t.Fatal(err)
	}
	if !b.Bypassed(route, newStamp) {
		t.Fatal("clearing a single conversation's snapshot reset a shared cooldown")
	}
	for _, enabled := range []bool{false, true} {
		if _, err := nodeCall(t, n, "assistant.cache_clear", map[string]any{"session_id": newUUID(), "cache_keepalive_enabled": enabled}); err != nil {
			t.Fatal(err)
		}
		if b.Bypassed(route, newStamp) || b.Trip(route, newStamp) != enabled {
			t.Fatalf("stale cooldown after changing cache keepalive to %t", enabled)
		}
	}
	// An older manager still sends enabled:false with its decision.
	e.CacheKeepalive.Enabled = false
	if p := n.startCacheWarm(newUUID(), launcher, c, e, false); p != nil || b.Bypassed(route, newStamp) || b.Trip(route, newStamp) {
		t.Fatal("disabled cache keepalive mounted a proxy or retained a cooldown")
	}
}

func TestCacheWarmExcludesUnsupportedStarts(t *testing.T) {
	n := assistantNode(t)
	n.setManaged([]proto.ManagedLauncher{{Name: "gateway", Kind: "api", BaseURL: "https://api.example.com"}, {Name: "codex-provider", Agent: "codex"},
		{Name: "other-provider", Agent: "agy"}, {Name: "local-claude", Agent: "claude", Local: true}})
	on := &assistantwire.CacheKeepalive{Enabled: true, IntervalMinutes: 55, MaxRequests: 24}
	warm := func(launcher string, endpointKnown, excluded bool, e modelExecution) bool {
		_, _, _, ok := n.cacheWarmResources("example", launcher, "", "", "", assistantCompaction{endpointKnown: endpointKnown, endpoint: "https://api.example.com"}, e, excluded)
		return ok
	}
	if !warm("gateway", true, false, modelExecution{CacheKeepalive: on}) {
		t.Fatal("a gateway's conversation gets no proxy")
	}
	for _, launcher := range []string{"codex-provider", "other-provider", "local-claude", proto.ExternalLauncherPrefix + strings.Repeat("a", 32)} {
		if warm(launcher, true, false, modelExecution{CacheKeepalive: on}) {
			t.Errorf("%s got a proxy", launcher)
		}
	}
	for _, e := range []modelExecution{{IsMain: true}, {FollowsSetting: true}, {CacheKeepalive: on, Strict: true}} {
		if warm("gateway", true, false, e) {
			t.Errorf("%+v got a proxy", e)
		}
	}
	if warm("gateway", true, true, modelExecution{CacheKeepalive: on}) || warm("gateway", false, false, modelExecution{CacheKeepalive: on}) {
		t.Error("a spare, a guest or an unknown gateway got a proxy")
	}
}

// The sweep keeps no conversation warm that the manager does not know, that is a visitor's or that is the router's.
func TestCacheWarmSweepForgetsWhatItMayNotKeep(t *testing.T) {
	f := cliTestBash(t)
	policy := map[string]any{"enabled": true, "interval_minutes": 55, "max_requests": 24}
	for name, tc := range map[string]struct {
		model  map[string]any
		record sessionState
	}{
		"unknown":  {},
		"visitor":  {model: map[string]any{"launcher": "gw", "cache_keepalive": policy}, record: sessionState{Visitor: true}},
		"a router": {model: map[string]any{"launcher": "gw", "cache_keepalive": policy}, record: sessionState{SessionProfile: string(assistantwire.SessionProfileRouter)}},
	} {
		t.Run(name, func(t *testing.T) {
			f.fh.mu.Lock()
			f.fh.model = tc.model
			f.fh.mu.Unlock()
			id := newUUID()
			f.n.state.put(id, tc.record)
			launcher, current, _ := f.n.assistantModelDecision(t.Context(), id)
			proxy := &warmFake{}
			f.n.cacheWarmPool().Put(id, proxy, launcher, current.Execution, f.n.executionFingerprint(launcher, modelExecution{}))
			f.n.sweepCacheWarm(t.Context(), time.Now())
			cliWait(t, "the look to end", func() bool { return proxy.forgets.Load() == 1 })
		})
	}
}

func TestCacheWarmRecyclingRetainsFailureBeforeReplacement(t *testing.T) {
	n := assistantNode(t)
	p := testProc(agentexec.ProcessStart{ID: agentexec.SessionID(newUUID()), Agent: "claude", Stdin: &stdinBuf{}}, func(p *nodeassistant.Process) {
		p.ResultRead(agentexec.TurnResult{Failure: agentexec.TurnFailure{Text: "502 upstream request failed"}}, nil, nil)
	})
	n.processes.Register(p.ID(), "", testProc(agentexec.ProcessStart{ID: agentexec.SessionID(p.ID()), Agent: "claude"}))
	defer n.assistantExec().Life().Take(p.ID())()
	if !n.recycleTrippedCacheWarm(p) || p.Stopped() {
		t.Fatal("a process that was replaced is none to recycle")
	}
	n.processes.Register(p.ID(), "", p)
	if !n.recycleTrippedCacheWarm(p) || !p.Stopped() {
		t.Fatal("idle CLI was not stopped")
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if got := n.exitErrors[p.ID()].text; got != p.LastState().TurnErr.Text {
		t.Fatalf("failure available to the next send = %q, want %q", got, p.LastState().TurnErr.Text)
	}
}

func TestAssistantCacheWarmTripRecyclesClaude(t *testing.T) {
	for _, stage := range []string{"result", "next send", "idle release", "during compaction"} {
		t.Run(stage, func(t *testing.T) {
			f := cliTestBash(t)
			f.fakeLaunch(t)
			f.fh.setCatalog("launch", nil)
			const launcher = "cache-gateway"
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost && r.URL.Path == "/private-provider-path/v1/messages" {
					panic(http.ErrAbortHandler)
				}
				http.NotFound(w, r)
			}))
			t.Cleanup(up.Close)
			upstream := up.URL + "/private-provider-path"
			f.n.setManaged([]proto.ManagedLauncher{{Name: launcher, Kind: "api", BaseURL: upstream}})
			e := cliExec()
			e.IsMain = true
			e.CacheKeepalive = &assistantwire.CacheKeepalive{Enabled: true, IntervalMinutes: 55, MaxRequests: 24}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cwd := t.TempDir()
			id, err := f.n.assistantSend(ctx, "", cwd, launcher, "initial turn", nil, "", "", e)
			if err != nil {
				t.Fatal(err)
			}
			f.idle(t, id)
			first := f.proc(id)
			if cacheBase(first) == "" {
				t.Fatal("eligible conversation did not mount a cache proxy")
			}
			path := filepath.Join(cwd, id+".jsonl")
			writeFile(t, path, `{"type":"user","message":{"role":"user","content":"initial turn"}}`+"\n")
			f.n.localTranscripts.Paths().SetNow(id, path)

			var done chan error
			if stage == "during compaction" {
				done = make(chan error, 1)
				first.CompactedTo(idleCompactPolicy.ContextTokens)
				f.n.state.update(id, func(st *sessionState) bool {
					st.IdleCompaction = &recordwire.IdleCompactionState{Policy: idleCompactPolicy, Since: time.Now().Add(-time.Hour), Tokens: idleCompactPolicy.ContextTokens}
					return true
				})
				writeFile(t, filepath.Join(f.dir, "hold"), "")
				input := idleCompactionInput{At: time.Now(), Policy: &idleCompactPolicy, Source: &proto.MessageSource{Kind: proto.SourceFollowup}}
				go func() {
					_, err := f.n.assistantSend(context.WithValue(ctx, idleCompactionInputKey{}, input), id, cwd, launcher, "continue directly", nil, "", "", e)
					done <- err
				}()
				cliWait(t, "idle compaction", func() bool { return strings.Contains(f.file("stdin.jsonl"), `"/compact"`) })
			}
			// Leave the real CLI alive while its forwarder fails twice.
			for i := range 2 {
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, cacheBase(first)+"/v1/messages", strings.NewReader(cacheFixtureBody))
				if err != nil {
					t.Fatal(err)
				}
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				if resp.StatusCode != http.StatusBadGateway {
					t.Fatalf("failure %d: status %d", i+1, resp.StatusCode)
				}
				if i == 0 && first.CacheWarmTripped() {
					t.Fatal("one failure tripped the cache proxy")
				}
			}
			// The proxy runs in the conversation's runner, which reports the trip to the node as an event of its own:
			// the node knows it once that event is read, not when the CLI's request is answered.
			cliWait(t, "the node learns the second failure tripped the proxy", first.CacheWarmTripped)
			switch stage {
			case "result":
				f.n.readAssistant(first, strings.NewReader("{\"type\":\"result\",\"is_error\":true,\"result\":\"502 upstream request failed\"}\n"))
				select {
				case <-first.Exited():
				case <-ctx.Done():
					t.Fatal("the tripped CLI never exited")
				}
				f.n.mu.Lock()
				failure := f.n.exitErrors[id].text
				f.n.mu.Unlock()
				if failure != "502 upstream request failed" {
					t.Fatalf("turn failure at recycle = %q", failure)
				}
			case "next send":
				first.HoldTurn()
				if _, err := f.n.assistantSend(ctx, id, cwd, launcher, "wait for the turn", nil, "", "", e); refusalCode(err) != "busy" {
					t.Fatalf("send into a busy, tripped process returned %v", err)
				}
				if !first.Alive() || strings.Contains(f.file("stdin.jsonl"), "wait for the turn") {
					t.Fatal("the active turn was interrupted or the new message reached the tripped CLI")
				}
				first.ReleaseTurn()
			case "idle release":
				f.n.compactIdle(first)
				if first.Alive() || strings.Contains(f.file("stdin.jsonl"), `"/compact"`) {
					t.Fatal("idle release tried compacting with the tripped proxy")
				}
			}
			if done != nil {
				if err := os.Remove(filepath.Join(f.dir, "hold")); err != nil {
					t.Fatal(err)
				}
				idleCompactStream(f.n, first, `{"type":"system","subtype":"compact_boundary","compact_metadata":{"post_tokens":90000}}`, `{"type":"result","subtype":"success"}`)
				idleCompactAwait(t, done)
			} else if _, err := f.n.assistantSend(ctx, id, cwd, launcher, "continue directly", nil, "", "", e); err != nil {
				t.Fatal(err)
			}
			p := f.proc(id)
			if p == nil || p == first || first.Alive() || cacheBase(p) != "" || p.StartupCatalog() != "launch" {
				t.Fatal("next message did not replace the tripped CLI with a direct one")
			}
			settings, err := readLauncherSettings(filepath.Join(f.n.dir, "launcher-settings", "assistant-compact-"+id+".json"), cwd, f.n.home)
			if err != nil {
				t.Fatal(err)
			}
			env, _ := settings["env"].(map[string]any)
			if env["ANTHROPIC_BASE_URL"] != upstream || env[nodeassistant.PromptCaching1hEnv] != nil {
				t.Fatal("replacement CLI settings did not use the original upstream with the ordinary cache TTL")
			}
			if logs := f.log.String(); strings.Contains(logs, "private-provider-path") {
				t.Fatalf("the provider's private path reached the log: %q", logs)
			}
		})
	}
}

func TestManagedCacheWarmUsesKeptLoginShellEnv(t *testing.T) {
	fakeClaudeHomeBash(t, "exit 0\n")
	home := os.Getenv("HOME")
	for _, key := range nodeassistant.ProxyEnvKeys() {
		t.Setenv(key, "")
	}
	t.Setenv("HTTPS_PROXY", "http://daemon-proxy.example:8080")
	t.Setenv("NO_PROXY", "daemon-bypass.example")
	n := &Node{home: home, dir: filepath.Join(home, ".persona")}
	n.setManaged([]proto.ManagedLauncher{
		{Name: "follow", Kind: "api", NoProxy: "provider-bypass.example"},
		{Name: "own", Kind: "api", Proxy: "http://provider-proxy.example:8080", NoProxy: "provider-bypass.example"},
		{Name: "shell", Kind: "api"},
	})
	writeRC := func(lower string) {
		t.Helper()
		script := fmt.Sprintf("printf 'shell startup'\nunset HTTPS_PROXY\nexport NO_PROXY=upper-bypass.example no_proxy=%s\nprintf '.\\n' >> \"$HOME/proxy-shell-runs\"\n", shellQuote(lower))
		for _, name := range []string{".bashrc", ".zshrc"} {
			path := filepath.Join(home, name)
			writeFile(t, path, script)
			settled := time.Now().Add(-time.Minute)
			if err := os.Chtimes(path, settled, settled); err != nil {
				t.Fatal(err)
			}
		}
	}
	writeRC("lower-bypass.example")
	c := assistantCompaction{endpoint: "https://gateway.example", endpointKnown: true}
	for _, tc := range []struct{ launcher, proxy, upper, lower string }{
		{"follow", "", "provider-bypass.example,upper-bypass.example", "provider-bypass.example,lower-bypass.example"},
		{"own", "http://provider-proxy.example:8080", "provider-bypass.example", "provider-bypass.example"},
		{"shell", "", "upper-bypass.example", "lower-bypass.example"},
	} {
		got := n.claudeEffectiveProxyEnv(tc.launcher, "", "", "", c)
		if got["HTTPS_PROXY"] != tc.proxy || got["NO_PROXY"] != tc.upper || got["no_proxy"] != tc.lower {
			t.Fatalf("%s inherited wrong proxy or bypass settings: %v", tc.launcher, got)
		}
	}
	if got, err := os.ReadFile(filepath.Join(home, "proxy-shell-runs")); err != nil || string(got) != ".\n" {
		t.Fatalf("managed launchers did not share one shell probe: %q, %v", got, err)
	}
	writeRC("updated-bypass.example")
	if got := n.claudeEffectiveProxyEnv("shell", "", "", "", c)["no_proxy"]; got != "updated-bypass.example" {
		t.Fatalf("shell bypass after startup-file edit = %q", got)
	}
}
