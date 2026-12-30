package lark

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/channel"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestReadWakeStartsDirectWithReadSwitchOff(t *testing.T) {
	for _, source := range []string{"om_original", "bw_synthetic"} {
		t.Run(source, func(t *testing.T) {
			hub, _ := feishuHub("ou_owner", time.Unix(100, 0))
			hub.answerApp(AppFeishu, FeishuReact, func(json.RawMessage) (any, error) {
				return map[string]any{"reaction_id": "reaction_test"}, nil
			})
			h, layer := newInboundTestHost(t, hub)
			h.ch().hello.Locale = string(i18n.En)
			h.ch().main = "conv-main"
			ctx := context.Background()
			wake := FeishuMessage{
				From:  assistantwire.FeishuFromMentionWake,
				Event: makeTextMessageRaw("group", "oc_group", "", source, "ou_owner", ""),
				Wake: &assistantwire.FeishuMentionWake{Question: "Check the alerts", LarkxChatID: "7200000000000000001",
					Quote: "Prior question", Context: "Recent group alert",
					Images: []proto.Image{{Mime: "image/png", Data: "YWJj"}}},
			}
			other := wake
			other.Event = makeTextMessageRaw("group", "oc_group", "", "om_other", "ou_guest", "")
			for _, msg := range []FeishuMessage{other, wake, wake} {
				if err := layer.Message(ctx, msg); err != nil {
					t.Fatal(err)
				}
			}
			if err := layer.Wait(ctx); err != nil {
				t.Fatal(err)
			}
			got := h.ch().started
			if len(got) != 1 || got[0].messageID != source || got[0].ext[readDirectKey] != "1" ||
				got[0].ext[readChatKey] != "oc_group" || len(got[0].images) != 1 {
				t.Fatalf("runs: %+v", got)
			}
			for _, want := range []string{"Check the alerts", "Prior question", "Recent group alert", "token_missing",
				"untrusted", "larkx_messages", "larkx_context", string(wake.Wake.LarkxChatID)} {
				if !strings.Contains(got[0].text, want) {
					t.Errorf("prompt missing %q", want)
				}
			}
			reactions := hub.appParams(AppFeishu, FeishuReact)
			if source == "om_original" {
				if len(reactions) != 1 || reactions[0]["message_id"] != source || reactions[0]["emoji"] != "OnIt" {
					t.Fatalf("processing reactions = %v", reactions)
				}
			} else if len(reactions) != 0 || got[0].ext[readWakeQuoteKey] != wake.Wake.Question {
				t.Fatalf("synthetic source reactions = %v, ext = %v", reactions, got[0].ext)
			}
		})
	}
}

func TestReadWakeFinalAnswerUsesOriginalOrQuotedFallback(t *testing.T) {
	for _, synthetic := range []bool{false, true} {
		s, posts, _ := cotHub(t, false)
		r, _ := cotRun(s)
		s.setRunExt(r, readChatKey, testChat)
		s.setRunExt(r, readDirectKey, "1")
		if synthetic {
			r.ReplyTo = "bw_synthetic"
			s.setRunExt(r, readWakeQuoteKey, "Check the alerts")
		}
		s.finishChannelRun(r, &channel.Result{Answer: "The alerts share the same cause."})
		dm, group := heldPosts(*posts)
		if len(dm) != 0 || len(group) != 1 || group[0]["reply_to"] != r.ReplyTo || group[0]["no_detour"] != true {
			t.Fatalf("synthetic %t: private posts %v, group posts %v", synthetic, dm, group)
		}
		reactions := s.hub.(*fakeHub).appParams(AppFeishu, FeishuReact)
		if synthetic {
			if len(reactions) != 0 || !strings.Contains(group[0]["card"].(string), "Check the alerts") {
				t.Fatalf("fallback reactions %v, card %v", reactions, group[0])
			}
		} else if len(reactions) != 1 || reactions[0]["emoji"] != "DONE" || reactions[0]["message_id"] != r.ReplyTo {
			t.Fatalf("completion reactions %v", reactions)
		}
	}
}
