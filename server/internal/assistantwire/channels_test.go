package assistantwire

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestChannelStartRequestKeepsFirstTurnWireFields(t *testing.T) {
	const wire = `{
		"epoch":"node-window","id":"first-turn","params":{
			"new_session_id":"conversation","client_msg_id":"channel-message",
			"launcher":"example","config_dir":"/profile","cwd":"/workspace","text":"Start here",
			"images":[{"mime":"image/png","data":"eA=="}],"skill_owner":"owner",
			"model":"example-model","effort":"medium","service_tier":"fast","model_fingerprint":"fingerprint",
			"model_source":{"role":"main","todo":"todo","routine":"routine","session":"conversation"},
			"permission_mode":"default","default_permission_mode":"default",
			"permission_mode_explicit":true,"origin":"channel","origin_known":true,"is_main":true,
			"main_compact_window":128000,"follows_setting":true,"public":true,"claude_interactive":true,
			"cache_keepalive":{"enabled":true,"interval_minutes":55,"max_requests":24},
			"message_source":{"kind":"conversation"},"supervision_instructions":""
		}
	}`
	var request ChannelStartRequest
	if err := json.Unmarshal([]byte(wire), &request); err != nil {
		t.Fatal(err)
	}
	payload := request.Params
	if payload == nil || payload.Text != "Start here" || !payload.OriginKnown ||
		payload.SupervisionInstructions == nil || *payload.SupervisionInstructions != "" {
		t.Fatalf("invalid typed first-turn payload: %#v", payload)
	}

	encoded, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	var got, want any
	if err := json.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(wire), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip changed the node payload: %s", encoded)
	}
}

// A tool hears "unreadable" of a card that is only put away; every other end keeps its status.
func TestReceiptToolStatus(t *testing.T) {
	for _, c := range []struct {
		receipt InteractionResolveReceipt
		want    string
	}{
		{InteractionResolveReceipt{Status: InteractionResolveStatusCancelled, Reason: InteractionResolveReasonUnreadable}, "unreadable"},
		{InteractionResolveReceipt{Status: InteractionResolveStatusCancelled}, "cancelled"},
		{InteractionResolveReceipt{Status: InteractionResolveStatusCancelled, Reason: InteractionResolveReasonCallerGone}, "cancelled"},
		{InteractionResolveReceipt{Status: InteractionResolveStatusResolved}, "resolved"},
	} {
		if got := c.receipt.ToolStatus(); got != c.want || !c.receipt.Reason.Valid() {
			t.Errorf("%+v: %q, want %q", c.receipt, got, c.want)
		}
	}
}
