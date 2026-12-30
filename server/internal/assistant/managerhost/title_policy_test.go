package managerhost

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/nwverse/persona/server/internal/devices"
	"github.com/nwverse/persona/server/internal/proto"
)

type fixedPolicy struct{ known, kept bool }

func (p fixedPolicy) TitlePolicy(string, string, string) (proto.Session, bool, bool, bool) {
	return proto.Session{}, false, p.known, p.kept
}

// The name of a bot's chat is kept back where the title policy says so, and where it cannot tell: it knows no directory, or
// the computer's folder rules cannot be read.
func TestBotChatTitlesAreKeptBackUnlessThePolicyLetsThem(t *testing.T) {
	for name, tc := range map[string]struct {
		policy fixedPolicy
		rules  error
		want   bool
	}{
		"let":                   {policy: fixedPolicy{known: true}},
		"kept back":             {policy: fixedPolicy{known: true, kept: true}, want: true},
		"not known":             {want: true},
		"rules cannot be read":  {policy: fixedPolicy{known: true}, rules: errors.New("no store"), want: true},
		"kept back and unknown": {policy: fixedPolicy{kept: true}, want: true},
	} {
		read := ""
		keeps := keepsChatTitle(tc.policy, func(ctx context.Context, machine string) ([]proto.HiddenAgentDir, string, error) {
			if _, bounded := ctx.Deadline(); !bounded {
				t.Errorf("%s: the read of the rules has no end", name)
			}
			read = machine
			return nil, "", tc.rules
		})
		if got := keeps("studio", "side", "/bots/helper"); got != tc.want || read != "studio" {
			t.Errorf("%s: %t with the rules of %q read, want %t", name, got, read, tc.want)
		}
	}
}

type toldHost struct {
	devicePorts
	ready bool
	told  []string
}

func (h *toldHost) Available() bool { return h.ready }
func (h *toldHost) NodeEvent(machine, event string, _ json.RawMessage) bool {
	h.told = append(h.told, machine+" "+event)
	return true
}

// A change of a computer's folder rules reaches the assistant first, and then the bots' rows, once there are any.
func TestFolderRulesReachTheBotsRows(t *testing.T) {
	var peers Peers
	host := &toldHost{}
	opts := peers.devices(devices.Options{HiddenAgentDirsChanged: func(machine string) { host.told = append(host.told, "assistant "+machine) }})
	opts.HiddenAgentDirsChanged("studio")
	peers.host.Store(&generation{devicePorts: host})
	opts.HiddenAgentDirsChanged("studio")
	host.ready = true
	opts.HiddenAgentDirsChanged("studio")
	if want := []string{"assistant studio", "assistant studio", "assistant studio", "studio " + proto.EventOrcaBotsChanged}; !slices.Equal(host.told, want) {
		t.Errorf("told %q, want %q", host.told, want)
	}
	opts = (&Peers{}).devices(devices.Options{})
	opts.HiddenAgentDirsChanged("studio") // nobody to tell
}

// listedPolicy knows the chat "side" of no folder: its list has it, and the list says neither where it runs nor its space.
type listedPolicy struct{}

func (listedPolicy) TitlePolicy(_, session, cwd string) (proto.Session, bool, bool, bool) {
	return proto.Session{SessionID: session}, session == "side", cwd != "", cwd == ""
}

// A chat that a list has is judged as its card is, by what the list says of it (#50712): one whose folder the list does not
// know has no title, whatever else is known. The folder told with it is for a chat that no list has.
func TestAListedChatIsJudgedAsItsCardIs(t *testing.T) {
	keeps := keepsChatTitle(listedPolicy{}, func(context.Context, string) ([]proto.HiddenAgentDir, string, error) { return nil, "", nil })
	for _, tc := range []struct {
		session, folder string
		want            bool
	}{{"side", "/bots/helper", true}, {"side", "", true}, {"gone", "/bots/helper", false}, {"gone", "", true}, {"", "/bots/helper", false}, {"", "", true}} {
		if got := keeps("studio", tc.session, tc.folder); got != tc.want {
			t.Errorf("%q in %q is kept back: %t, want %t", tc.session, tc.folder, got, tc.want)
		}
	}
}
