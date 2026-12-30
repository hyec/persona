package botguard

import (
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/botcard"
)

func TestBotMentionWakeChatSnapshotExpiresAndBelongsToPair(t *testing.T) {
	var state WakeState
	now := time.Now()
	owner := wakeOwner{openID: "ou_me", at: now.Add(-time.Hour)}
	state.rememberChats("cli_test", owner, []botcard.BotChatSummary{
		botcard.NewBotChatSummary("oc_ask", "", ""), botcard.NewBotChatSummary("invalid", "", ""),
	}, now)
	state.rememberChats("cli_test", owner, nil, now.Add(-time.Second))
	if chats := state.priorChats("cli_test", owner, now.Add(44*time.Second)); !chats["oc_ask"] || len(chats) != 1 {
		t.Fatalf("recent snapshot = %v", chats)
	}
	if chats := state.priorChats("cli_test", owner, now.Add(45*time.Second)); chats != nil {
		t.Fatalf("expired snapshot = %v", chats)
	}
	if chats := state.priorChats("cli_other", owner, now); chats != nil {
		t.Fatalf("snapshot belonging to a different app = %v", chats)
	}
	if chats := state.priorChats("cli_test", wakeOwner{openID: owner.openID, at: now}, now); chats != nil {
		t.Fatalf("snapshot from a previous pairing = %v", chats)
	}
}
