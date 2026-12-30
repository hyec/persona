package botguard_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/botcard"
	"github.com/nwverse/persona/server/internal/botport"
	"github.com/nwverse/persona/server/internal/extmgr/botguard"
	_ "github.com/nwverse/persona/server/internal/modules/all"
)

type wakeRequestFixture struct {
	assistantwire.FeishuMentionWake
	AppID            string `json:"app_id"`
	ChatID           string `json:"open_chat_id"`
	ChatName         string `json:"chat_name"`
	OwnerIsChatOwner bool   `json:"owner_is_chat_owner"`
	LocalID          string `json:"larkx_message_id"`
	AtMS             int64  `json:"create_time_ms"`
	Invitation       string `json:"invite_status"`
	Invited          bool   `json:"invited"`
}

func (w *wakeWorld) mentionWakeRequest(t *testing.T, chat, question, invitation string, at time.Time, options ...func(*wakeRequestFixture)) json.RawMessage {
	t.Helper()
	wake := wakeRequestFixture{
		AppID: "cli_test", ChatID: chat, LocalID: "7400000000000000001",
		AtMS: at.UnixMilli(), Invitation: invitation, Invited: invitation == "joined",
		FeishuMentionWake: assistantwire.FeishuMentionWake{
			LarkxChatID: "7200000000000000001", Question: question, Quote: "A quoted detail", Context: "Earlier history",
		},
	}
	for _, option := range options {
		option(&wake)
	}
	raw, err := json.Marshal(map[string]any{"wake": wake})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestBotMentionWakeCorrelatesEitherArrivalOrder(t *testing.T) {
	for _, c := range []struct {
		chat       string
		localFirst bool
	}{{askChat, false}, {askChat, true}, {"", false}, {"", true}} {
		t.Run(fmt.Sprintf("known-chat=%t/local-first=%t", c.chat != "", c.localFirst), func(t *testing.T) {
			w := newWakeWorld(t)
			at := time.Now()
			req := w.mentionWakeRequest(t, c.chat, "Check   this", "already_in_chat", at)
			event := askEvent("om_wake", "ou_me", "Check @_user_1 this", atBot, map[string]any{
				"create_time": strconv.FormatInt(at.UnixMilli(), 10), "thread_id": "omt_wake",
			})
			result := make(chan error, 1)
			if c.localFirst {
				waiting := make(chan struct{})
				var calls atomic.Int32
				w.clock = func() time.Time {
					if calls.Add(1) == 2 {
						close(waiting)
					}
					return time.Now()
				}
				go func() { result <- w.botWake(req) }()
				select {
				case <-waiting:
				case <-time.After(time.Second):
					t.Fatal("wake did not start waiting for the official event")
				}
				w.send(t, event)
			} else {
				w.send(t, event)
				result <- w.botWake(req)
			}
			if err := <-result; err != nil {
				t.Fatal(err)
			}
			if err := w.botWake(req); err != nil {
				t.Fatal(err)
			}
			w.send(t, event)
			w.checkWakeHandoff(t, "om_wake")
			if w.api.count("GET /open-apis/im/v1/chats ") != 0 {
				t.Fatal("official event did not bypass the chat list")
			}
			handed := w.messages[0]
			if handed.Wake == nil || handed.Wake.Context != "Earlier history" || handed.Wake.ThreadID != "omt_wake" {
				t.Fatalf("handover lost source context or thread: %+v", handed)
			}
		})
	}
}

func TestBotMentionWakeRequiresRegisteredConnectorAndActiveProcess(t *testing.T) {
	w := newWakeWorld(t)
	for _, caller := range []struct {
		extension, channel string
		active             bool
	}{
		{"another-connector", "larkx", true},
		{"larkx", "another-channel", true},
		{"larkx", "larkx", false},
	} {
		for _, method := range []string{"feishu_bot_identity", "feishu_bot_wake"} {
			_, handled, err := w.state.WakeChannelCall(w.wakeHost(), caller.extension, caller.channel, method,
				json.RawMessage(`{}`), func() bool { return caller.active })
			if !handled || err == nil {
				t.Fatalf("%s allowed caller %+v", method, caller)
			}
		}
	}
	if w.api.count("/open-apis/") != 0 || len(w.handed()) != 0 {
		t.Fatal("an unauthorized caller reached the paired bot")
	}
}

func TestBotMentionWakeLeavesNativeGroupRoutesInCharge(t *testing.T) {
	for _, c := range []struct{ name, chat, question, native string }{
		{"opted-in group", topicChat, "check", "@_user_1 check"},
		{"native read", askChat, "check", "@_user_1 /read check"},
	} {
		for _, localFirst := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/local-first=%t", c.name, localFirst), func(t *testing.T) {
				w := newWakeWorld(t)

				w.topic, w.read = true, true
				at := time.Now()
				req := w.mentionWakeRequest(t, c.chat, c.question, "already_in_chat", at)
				event := askEvent("om_native", "ou_me", c.native, atBot, map[string]any{
					"chat_id": c.chat, "create_time": strconv.FormatInt(at.UnixMilli(), 10),
				})
				result := make(chan error, 1)
				if localFirst {
					go func() { result <- w.botWake(req) }()
				}
				w.send(t, event)
				if !localFirst {
					result <- w.botWake(req)
				}
				if err := <-result; err != nil {
					t.Fatal(err)
				}
				if got := w.handed(); len(got) != 0 {
					t.Fatalf("native event created a paired-bot handoff: %v", got)
				}
			})
		}
	}
}

type wakeOwnerGrant struct {
	calls      []string
	firstScope bool
}

func (g *wakeOwnerGrant) OwnerToken(_ context.Context, owner, scope, refused string) (string, bool, error) {
	g.calls = append(g.calls, owner+"/"+scope+"/"+refused)
	if scope == "im:message.group_msg:get_as_user" && !g.firstScope {
		return "", false, nil
	}
	if refused == "" {
		return "expired-test-grant", true, nil
	}
	return "fresh-test-grant", true, nil
}

func TestBotMentionWakeFindsPreJoinMessageUsingOwnerGrant(t *testing.T) {
	for _, firstScope := range []bool{true, false} {
		t.Run(fmt.Sprintf("first-scope=%t", firstScope), func(t *testing.T) {
			w := newWakeWorld(t)
			at := time.Now().Truncate(time.Millisecond)
			grant := &wakeOwnerGrant{firstScope: firstScope}
			w.grants = grant
			item := func(id, owner, text string, stamp time.Time) map[string]any {
				return map[string]any{
					"message_id": id, "msg_type": "text", "thread_id": "omt_wake",
					"create_time": strconv.FormatInt(stamp.UnixMilli(), 10),
					"sender":      map[string]any{"id": owner, "sender_type": "user"},
					"body":        map[string]any{"content": textContent(text)},
					"mentions":    []map[string]string{{"id": "ou_bot", "key": "@_user_1", "name": "Persona"}},
				}
			}
			w.api.mu.Lock()
			w.api.extra = func(out http.ResponseWriter, r *http.Request, _ []byte) bool {
				if r.Method != "GET" || r.URL.Path != "/open-apis/im/v1/messages" {
					return false
				}
				q := r.URL.Query()
				if q.Get("container_id") != askChat || q.Get("container_id_type") != "chat" || q.Get("user_id_type") != "open_id" ||
					q.Get("page_size") != "50" || q.Get("sort_type") != "ByCreateTimeDesc" ||
					q.Get("start_time") != strconv.FormatInt(at.Add(-botWakeWindow).Unix()-1, 10) ||
					q.Get("end_time") != strconv.FormatInt(at.Add(botWakeWindow).Unix()+1, 10) {
					t.Errorf("wrong history query: %v", q)
				}
				switch r.Header.Get("Authorization") {
				case "Bearer expired-test-grant":
					fmt.Fprint(out, `{"code":99991677}`)
				case "Bearer fresh-test-grant":
					data := map[string]any{}
					if q.Get("page_token") == "" {
						data["items"] = []any{
							item("om_wrong_sender", "ou_other", "@_user_1 check", at),
							item("om_wrong_question", "ou_me", "@_user_1 check elsewhere", at),
							item("om_plain", "ou_me", "@Persona check", at),
							item("om_old", "ou_me", "@_user_1 check", at.Add(-16*time.Second)),
							item("om_close", "ou_me", "@_user_1 check", at.Add(20*time.Millisecond)),
						}
						data["has_more"], data["page_token"] = true, "next"
					} else {
						data["items"] = []any{item("om_prejoin", "ou_me", "@_user_1 check", at)}
					}
					_ = json.NewEncoder(out).Encode(map[string]any{"code": 0, "data": data})
				default:
					t.Error("history did not use the owner grant")
					out.WriteHeader(http.StatusForbidden)
				}
				return true
			}
			w.api.mu.Unlock()
			if err := w.botWake(w.mentionWakeRequest(t, askChat, "check", "joined", at)); err != nil {
				t.Fatal(err)
			}
			w.checkWakeHandoff(t, "om_prejoin")
			if len(grant.calls) < 2 || grant.calls[0] != "ou_me/im:message.group_msg:get_as_user/" ||
				!strings.HasSuffix(grant.calls[len(grant.calls)-1], "/expired-test-grant") ||
				(!firstScope && !strings.Contains(grant.calls[1], "/im:message:readonly/")) {
				t.Fatalf("grant calls: %v", grant.calls)
			}
		})
	}
}

func TestBotMentionWakeInvitationNoticeOnlyInOwnerDM(t *testing.T) {
	for _, status := range []string{"pending_approval", "restricted"} {
		t.Run(status, func(t *testing.T) {
			w := newWakeWorld(t)

			req := w.mentionWakeRequest(t, "", "Private request text", status, time.Now())
			total := w.api.sendCount()
			for range 2 {
				if err := w.botWake(req); err != nil {
					t.Fatal(err)
				}
			}
			if w.api.sendCount()-total != 1 || len(w.handed()) != 0 || len(w.sources) != 0 {
				t.Fatalf("invitation triggered extra work: %s", w.api.sends())
			}
			if got := w.api.sends(); !strings.Contains(got, "oc_p2p") || strings.Contains(got, askChat) || strings.Contains(got, "Private request") {
				t.Fatalf("unexpected notice: %s", got)
			}
		})
	}
}

func TestBotMentionWakeResolvesMissingChatFromOwnerHistory(t *testing.T) {
	const name = "Private example group"
	for _, c := range []struct {
		name    string
		tier    string
		matches []string
		want    []string
		wantLog string
	}{
		{"priority hit", name, []string{askChat}, []string{askChat, "oc_same_owner", "oc_second"}, "resolved by owner history"},
		{"lower tier hit", "Other name", []string{askChat}, []string{"oc_second", "oc_same_owner", askChat}, "resolved by owner history"},
		{"cross-tier ambiguity", name, []string{askChat, "oc_second"}, []string{askChat, "oc_same_owner", "oc_second"}, "ambiguous owner history messages"},
		{"same-group ambiguity", name, []string{askChat, askChat}, []string{askChat}, "ambiguous owner history messages"},
		{"no matching message", "Missing name", nil, []string{"oc_same_owner", askChat, "oc_second"}, "owner history contained no matching message"},
		{"unreadable history", name, []string{askChat, "oc_error"}, []string{askChat, "oc_same_owner", "oc_same_owner", "oc_second"}, "resolved by owner history"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var log wakeTestLog
			w := newLoggedWakeWorld(t, &log)
			w.wait = instantBotWakeWait

			w.blocked = "oc_blocked"
			at := time.Now().Truncate(time.Millisecond)
			grant := &wakeOwnerGrant{firstScope: true}
			w.grants = grant
			var mu sync.Mutex
			var queries []string
			w.api.mu.Lock()
			w.api.extra = func(out http.ResponseWriter, r *http.Request, _ []byte) bool {
				switch r.URL.Path {
				case "/open-apis/im/v1/chats":
					if r.Method != http.MethodGet || r.URL.Query().Get("user_id_type") != "open_id" ||
						r.URL.Query().Get("page_size") != "100" || r.Header.Get("Authorization") != "Bearer t-cli_test" {
						t.Error("chat list must use the tenant token and query open IDs")
					}
					chats := []map[string]string{
						{"chat_id": "oc_second", "name": "Other name", "owner_id": "ou_other"},
						{"chat_id": "oc_blocked", "name": name, "owner_id": "ou_me"},
						{"chat_id": "bad_id", "name": name, "owner_id": "ou_me"},
						{"chat_id": askChat, "name": name, "owner_id": "ou_other"},
						{"chat_id": "oc_same_owner", "name": "Another name", "owner_id": "ou_me"},
						{"chat_id": askChat, "name": name, "owner_id": "ou_other"},
					}
					_ = json.NewEncoder(out).Encode(map[string]any{"code": 0, "data": map[string]any{"items": chats}})
					return true
				case "/open-apis/im/v1/messages":
					if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer expired-test-grant" {
						t.Error("history must use the owner token")
					}
					chat := r.URL.Query().Get("container_id")
					mu.Lock()
					queries = append(queries, chat)
					mu.Unlock()
					if chat == "oc_same_owner" && slices.Contains(c.matches, "oc_error") {
						fmt.Fprint(out, `{"code":403,"msg":"Private example group and expired-test-grant"}`)
						return true
					}
					item := func(id, owner, text string, stamp time.Time) map[string]any {
						return map[string]any{
							"message_id": id, "chat_id": chat, "msg_type": "text",
							"create_time": strconv.FormatInt(stamp.UnixMilli(), 10),
							"sender":      map[string]any{"id": owner, "sender_type": "user"},
							"body":        map[string]any{"content": textContent(text)},
							"mentions":    []map[string]string{{"id": "ou_bot", "key": "@_user_1"}},
						}
					}
					items := []map[string]any{
						item("om_wrong_sender", "ou_other", "@_user_1 /read Private request", at),
						item("om_wrong_text", "ou_me", "@_user_1 Different text", at),
						item("om_plain_text", "ou_me", "@Persona Private request", at),
						item("om_too_late", "ou_me", "@_user_1 Private request", at.Add(botWakeWindow+time.Millisecond)),
					}
					for i, matched := range c.matches {
						if chat == matched {
							items = append(items, item(fmt.Sprintf("om_found_%d", i), "ou_me", "@_user_1 /read Private request", at.Add(time.Duration(i)*time.Second)))
						}
					}
					_ = json.NewEncoder(out).Encode(map[string]any{"code": 0, "data": map[string]any{"items": items}})
					return true
				}
				return false
			}
			w.api.mu.Unlock()
			raw := w.mentionWakeRequest(t, "", "Private   request", "joined", at, func(w *wakeRequestFixture) {
				w.ChatName = c.tier
			})
			if err := w.botWake(raw); err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			want := c.want
			if len(c.matches) == 0 {
				want = slices.Concat(want, want, want, want)
			}
			if !slices.Equal(queries, want) {
				t.Errorf("probed %v, want %v", queries, want)
			}
			mu.Unlock()
			if len(c.matches) == 1 || slices.Contains(c.matches, "oc_error") {
				w.checkWakeHandoff(t, "om_found_0")
			} else if len(w.handed()) != 0 || len(w.sources) != 0 {
				t.Fatal("woke the assistant without an unambiguous history match")
			}
			checkBotWakeLogs(t, &log, c.wantLog)
		})
	}
}

func checkBotWakeLogs(t *testing.T, log *wakeTestLog, want string) {
	t.Helper()
	lines := log.got()
	if !strings.Contains(lines, want) {
		t.Fatalf("missing %q in logs: %s", want, lines)
	}
	for _, line := range strings.Split(lines, ",") {
		if !strings.HasPrefix(line, "bots: mention wake") {
			continue
		}
		for _, secret := range []string{"Private example group", "Private request", "7400000000000000001",
			"ou_me", "om_found_", askChat, "expired-test-grant", "s3cret"} {
			if strings.Contains(line, secret) {
				t.Errorf("wake log leaked a private value: %s", line)
			}
		}
	}
}

func TestBotMentionWakeMissingChatWithoutGrant(t *testing.T) {
	const name = "Private example group"
	for _, c := range []struct {
		name, hint, owner, want string
		duplicate               bool
	}{
		{"owner match", name, "ou_me", "resolved by unique post-join group without history match", false},
		{"known wrong owner", name, "ou_other", "could not resolve open_chat_id", false},
		{"empty name", "", "ou_me", "could not resolve open_chat_id", false},
		{"nonunique name", name, "", "ambiguous group without owner history", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			var log wakeTestLog
			w := newLoggedWakeWorld(t, &log)
			w.wait = instantBotWakeWait

			w.topic = true
			w.api.mu.Lock()
			w.api.extra = func(out http.ResponseWriter, r *http.Request, _ []byte) bool {
				if r.URL.Path != "/open-apis/im/v1/chats" {
					return false
				}
				chats := []map[string]string{
					{"chat_id": askChat, "name": name, "owner_id": c.owner},
					{"chat_id": topicChat, "name": name, "owner_id": "ou_me"},
				}
				if c.duplicate {
					chats = append(chats, map[string]string{"chat_id": "oc_duplicate", "name": name, "owner_id": "ou_me"})
				}
				_ = json.NewEncoder(out).Encode(map[string]any{"code": 0, "data": map[string]any{"items": chats}})
				return true
			}
			w.api.mu.Unlock()
			raw := w.mentionWakeRequest(t, "", "Private request", "joined", time.Now(), func(w *wakeRequestFixture) {
				w.ChatName, w.OwnerIsChatOwner = c.hint, true
			})
			if err := w.botWake(raw); err != nil {
				t.Fatal(err)
			}
			checkBotWakeLogs(t, &log, c.want)
			ids := w.handed()
			if c.name == "owner match" {
				if len(ids) != 1 || !assistantwire.FeishuMentionWakeSynthetic(ids[0]) {
					t.Fatalf("expected a synthetic source, got %v", ids)
				}
			} else if len(ids) != 0 || len(w.sources) != 0 {
				t.Fatal("resolved an unreliable chat name")
			}
		})
	}
}

func TestBotMentionWakeDropsAmbiguousOfficialEvents(t *testing.T) {
	var log wakeTestLog
	w := newLoggedWakeWorld(t, &log)

	at := time.Now()
	for _, chat := range []string{askChat, "oc_other"} {
		w.send(t, askEvent("om_in_window", "ou_me", "@_user_1 Private request", atBot, map[string]any{
			"chat_id": chat, "create_time": strconv.FormatInt(at.UnixMilli(), 10),
		}))
	}
	raw := w.mentionWakeRequest(t, "", "Private request", "already_in_chat", at)
	if err := w.botWake(raw); err != nil {
		t.Fatal(err)
	}
	checkBotWakeLogs(t, &log, "ambiguous official events")
	if len(w.handed()) != 0 || w.api.count("GET /open-apis/im/v1/chats ") != 0 {
		t.Fatal("ambiguous events must not pick a group or hand off")
	}
}

func TestBotMentionWakeRejectedRequestsLogWithoutPayloads(t *testing.T) {
	var log wakeTestLog
	w := newLoggedWakeWorld(t, &log)
	w.wait = instantBotWakeWait

	w.blocked = askChat
	at := time.Now()
	for _, c := range []struct {
		chat, status, want string
	}{
		{"7000000000000000001", "joined", "invalid message"},
		{"", "unknown", "invalid invitation status"},
		{askChat, "joined", "group blocked"},
	} {
		if err := w.botWake(w.mentionWakeRequest(t, c.chat, "Private request", c.status, at)); err == nil {
			t.Error("invalid or blocked wake was accepted")
		}
		checkBotWakeLogs(t, &log, "bots: mention wake rejected: "+c.want)
	}
	w.api.mu.Lock()
	w.api.extra = func(out http.ResponseWriter, r *http.Request, _ []byte) bool {
		if r.URL.Path != "/open-apis/im/v1/chats" {
			return false
		}
		fmt.Fprint(out, `{"code":403,"msg":"Private example group and expired-test-grant"}`)
		return true
	}
	w.api.mu.Unlock()
	if err := w.botWake(w.mentionWakeRequest(t, "", "Private request", "joined", at)); err != nil {
		t.Fatal(err)
	}
	checkBotWakeLogs(t, &log, "bots: mention wake chat list failed")
	checkBotWakeLogs(t, &log, "bots: mention wake dropped: could not resolve open_chat_id")
	if len(w.handed()) != 0 || len(w.sources) != 0 {
		t.Fatal("a rejected request took a source")
	}
}

func instantBotWakeWait(ctx context.Context, _ time.Duration) bool {
	return ctx.Err() == nil
}

func grantBotWakeHistory(w *wakeWorld) {
	w.grants = &wakeOwnerGrant{firstScope: true}
}

func wakeHistoryItem(id, content string, at time.Time, mentions ...map[string]string) map[string]any {
	return map[string]any{
		"message_id": id, "msg_type": "text", "create_time": strconv.FormatInt(at.UnixMilli(), 10),
		"sender": map[string]string{"id": "ou_me", "sender_type": "user"},
		"body":   map[string]string{"content": textContent(content)}, "mentions": mentions,
	}
}

func writeWakeItems(out http.ResponseWriter, items any) {
	_ = json.NewEncoder(out).Encode(map[string]any{"code": 0, "data": map[string]any{"items": items}})
}

func TestBotMentionWakeRetriesAfterJoining(t *testing.T) {
	for _, known := range []bool{false, true} {
		t.Run(fmt.Sprintf("known-chat=%t", known), func(t *testing.T) {
			var log wakeTestLog
			w := newLoggedWakeWorld(t, &log)

			grantBotWakeHistory(w)
			at := time.Now().Truncate(time.Second).Add(816 * time.Millisecond)
			var lists, histories atomic.Int32
			var waits []time.Duration
			w.wait = func(ctx context.Context, delay time.Duration) bool {
				waits = append(waits, delay)
				return instantBotWakeWait(ctx, delay)
			}
			w.api.mu.Lock()
			w.api.extra = func(out http.ResponseWriter, r *http.Request, _ []byte) bool {
				switch r.URL.Path {
				case "/open-apis/im/v1/chats":
					var chats []map[string]string
					if lists.Add(1) > 1 {
						chats = append(chats, map[string]string{"chat_id": askChat})
					}
					writeWakeItems(out, chats)
				case "/open-apis/im/v1/messages":
					var items []map[string]any
					if histories.Add(1) > 1 || !known {
						items = append(items, wakeHistoryItem("om_delayed", "@_user_1 check", at.Add(-botWakeWindow),
							map[string]string{"id": "ou_bot", "key": "@_user_1"}))
					}
					writeWakeItems(out, items)
				default:
					return false
				}
				return true
			}
			w.api.mu.Unlock()
			var chat string
			if known {
				chat = askChat
			}
			if err := w.botWake(w.mentionWakeRequest(t, chat, "check", "joined", at)); err != nil {
				t.Fatal(err)
			}
			w.checkWakeHandoff(t, "om_delayed")
			if !slices.Equal(waits, []time.Duration{600 * time.Millisecond}) {
				t.Fatalf("retry delays = %v", waits)
			}
			if known && (lists.Load() != 0 || histories.Load() != 2) ||
				!known && (lists.Load() != 2 || histories.Load() != 1) {
				t.Fatalf("chat lists = %d, histories = %d", lists.Load(), histories.Load())
			}
			checkBotWakeLogs(t, &log, "history scan attempt=2 chats=1 new=0 named=0 owned=0 items=1 owner_items=1")
		})
	}
}

func TestBotMentionWakePrefersNewlyJoinedChat(t *testing.T) {
	for _, useSnapshot := range []bool{false, true} {
		t.Run(fmt.Sprintf("snapshot=%t", useSnapshot), func(t *testing.T) {
			var log wakeTestLog
			w := newLoggedWakeWorld(t, &log)
			w.wait = instantBotWakeWait

			grantBotWakeHistory(w)
			at := time.Now().Truncate(time.Millisecond)
			var afterJoin atomic.Bool
			var mu sync.Mutex
			var probed []string
			w.api.mu.Lock()
			w.api.extra = func(out http.ResponseWriter, r *http.Request, _ []byte) bool {
				switch r.URL.Path {
				case "/open-apis/im/v1/chats":
					var chats []map[string]string
					for i := range botWakeProbeMost + 5 {
						chat := map[string]string{"chat_id": fmt.Sprintf("oc_old_%d", i)}
						if useSnapshot {
							chat["name"], chat["owner_id"] = "Example group", "ou_me"
						}
						chats = append(chats, chat)
					}
					if afterJoin.Load() {
						chats = append(chats, map[string]string{"chat_id": askChat})
					}
					writeWakeItems(out, chats)
				case "/open-apis/im/v1/messages":
					chat := r.URL.Query().Get("container_id")
					mu.Lock()
					probed = append(probed, chat)
					mu.Unlock()
					var items []map[string]any
					if chat == "oc_old_24" {
						fmt.Fprint(out, `{"code":403}`)
						return true
					}
					if chat == askChat {
						items = append(items, wakeHistoryItem("om_new_chat", "@_user_1 check", at,
							map[string]string{"id": "cli_test", "id_type": "app_id", "key": "@_user_1"}))
					}
					writeWakeItems(out, items)
				default:
					return false
				}
				return true
			}
			w.api.mu.Unlock()
			if useSnapshot {
				identity, err := w.botWakeIdentity(json.RawMessage(`{}`))
				if err != nil || identity["app_id"] != "cli_test" {
					t.Fatalf("identity = %v, %v", identity, err)
				}
			}
			afterJoin.Store(true)
			if err := w.botWake(w.mentionWakeRequest(t, "", "check", "joined", at, func(w *wakeRequestFixture) {
				w.ChatName = "Example group"
			})); err != nil {
				t.Fatal(err)
			}
			w.checkWakeHandoff(t, "om_new_chat")
			mu.Lock()
			defer mu.Unlock()
			if got := slices.Compact(slices.Clone(probed)); len(got) != botWakeProbeMost || got[0] != askChat || got[1] != "oc_old_24" {
				t.Fatalf("unexpected probe order or limit: %v", probed)
			}
			newCount, named := 0, 0
			if useSnapshot {
				newCount, named = 1, botWakeProbeMost+5
			}
			checkBotWakeLogs(t, &log, fmt.Sprintf("history scan attempt=1 chats=26 new=%d named=%d owned=0 items=1 owner_items=1", newCount, named))
		})
	}
}

func TestBotMentionWakeValidatesStructuredMentionsAndReadbacks(t *testing.T) {
	for _, c := range []struct {
		name, text        string
		mention, readback map[string]string
		readbackID        string
		wantReads         int
		want              bool
	}{
		{name: "app ID without type", text: "@_user_1 check", mention: map[string]string{"key": "@_user_1", "id": "cli_test"}, want: true},
		{name: "name and missing ID", text: "@_user_1 check", mention: map[string]string{"key": "@_user_1", "name": "Persona"}, want: true},
		{name: "name and invalid key", text: "@custom check", mention: map[string]string{"key": "@custom", "name": "Persona"}, wantReads: 1},
		{name: "human with the same name", text: "@_user_1 check", mention: map[string]string{"key": "@_user_1", "id": "ou_human", "name": "Persona"}, wantReads: 1},
		{name: "plain text", text: "@Persona check"},
		{name: "bot readback", text: "@_user_1 check", mention: map[string]string{"key": "@_user_1", "name": "Old name"},
			readback: map[string]string{"key": "@_user_1", "id": "ou_bot"}, readbackID: "om_candidate", wantReads: 1, want: true},
		{name: "different message in readback", text: "@_user_1 check", mention: map[string]string{"key": "@_user_1", "name": "Old name"},
			readback: map[string]string{"key": "@_user_1", "id": "ou_bot"}, readbackID: "om_different", wantReads: 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWakeWorld(t)
			w.wait = instantBotWakeWait

			grantBotWakeHistory(w)
			at := time.Now().Truncate(time.Millisecond)
			var mentions []map[string]string
			if c.mention != nil {
				mentions = append(mentions, c.mention)
			}
			w.api.mu.Lock()
			if c.readback != nil {
				w.api.read["om_candidate"] = []any{wakeHistoryItem(c.readbackID, "@_user_1 check", at, c.readback)}
			}
			w.api.extra = func(out http.ResponseWriter, r *http.Request, _ []byte) bool {
				if r.URL.Path != "/open-apis/im/v1/messages" {
					return false
				}
				writeWakeItems(out, []any{wakeHistoryItem("om_candidate", c.text, at, mentions...)})
				return true
			}
			w.api.mu.Unlock()
			if err := w.botWake(w.mentionWakeRequest(t, askChat, "check", "joined", at)); err != nil {
				t.Fatal(err)
			}
			if got := w.api.count("GET /open-apis/im/v1/messages/om_candidate "); got != c.wantReads {
				t.Fatalf("single-message reads = %d, want %d", got, c.wantReads)
			}
			if c.want {
				w.checkWakeHandoff(t, "om_candidate")
			} else if len(w.handed()) != 0 {
				t.Fatal("invalid mention was handed to the assistant")
			}
		})
	}
}

func TestBotMentionWakeFallsBackOnlyToUniqueGroupAfterRetries(t *testing.T) {
	const name = "Example group"
	for _, c := range []struct {
		name      string
		before    []string
		added     []string
		named     []string
		wantReply bool
	}{
		{name: "one newly joined", before: []string{"oc_old"}, added: []string{askChat}, named: []string{"oc_old"}, wantReply: true},
		{name: "one matching name", before: []string{askChat, "oc_old"}, named: []string{askChat, topicChat}, wantReply: true},
		{name: "multiple newly joined", before: []string{"oc_old"}, added: []string{"oc_new", askChat}, named: []string{askChat}},
		{name: "multiple matching names", before: []string{"oc_old", askChat}, named: []string{"oc_old", askChat}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var log wakeTestLog
			w := newLoggedWakeWorld(t, &log)

			w.topic = true
			grantBotWakeHistory(w)
			var delays []time.Duration
			w.wait = func(ctx context.Context, delay time.Duration) bool {
				delays = append(delays, delay)
				return instantBotWakeWait(ctx, delay)
			}
			var afterInvite atomic.Bool
			w.api.mu.Lock()
			w.api.extra = func(out http.ResponseWriter, r *http.Request, _ []byte) bool {
				switch r.URL.Path {
				case "/open-apis/im/v1/chats":
					var chats []map[string]string
					ids := slices.Concat(c.before, []string{topicChat})
					if afterInvite.Load() {
						ids = append(ids, c.added...)
					}
					for _, id := range ids {
						row := map[string]string{"chat_id": id, "owner_id": "ou_me"}
						if slices.Contains(c.named, id) {
							row["name"] = name
						}
						chats = append(chats, row)
					}
					writeWakeItems(out, chats)
				case "/open-apis/im/v1/messages":
					writeWakeItems(out, []any{})
				default:
					return false
				}
				return true
			}
			w.api.mu.Unlock()
			if identity, err := w.botWakeIdentity(json.RawMessage(`{}`)); err != nil || identity["app_id"] != "cli_test" {
				t.Fatalf("identity = %v, %v", identity, err)
			}
			afterInvite.Store(true)
			req := w.mentionWakeRequest(t, "", "check", "joined", time.Now(), func(w *wakeRequestFixture) {
				w.ChatName, w.OwnerIsChatOwner = name, true
			})
			if err := w.botWake(req); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(delays, []time.Duration{600 * time.Millisecond, 1500 * time.Millisecond, 3 * time.Second}) {
				t.Fatalf("retry delays = %v", delays)
			}
			ids := w.handed()
			if !c.wantReply {
				checkBotWakeLogs(t, &log, "ambiguous group without owner history")
				if len(ids) != 0 {
					t.Fatalf("ambiguous groups produced a handoff: %v", ids)
				}
				return
			}
			checkBotWakeLogs(t, &log, "resolved by unique post-join group without history match")
			if len(ids) != 1 || !assistantwire.FeishuMentionWakeSynthetic(ids[0]) {
				t.Fatalf("expected one synthetic source, got %v", ids)
			}
		})
	}
}

func TestBotMentionWakeCapsReadbacksAcrossRetries(t *testing.T) {
	w := newWakeWorld(t)
	w.wait = instantBotWakeWait

	grantBotWakeHistory(w)
	at := time.Now().Truncate(time.Millisecond)
	var items []map[string]any
	for i := range botWakeReadbackMost + 2 {
		items = append(items, wakeHistoryItem(fmt.Sprintf("om_budget_%d", i), "@_user_1 check", at,
			map[string]string{"key": "@_user_1", "id": "ou_human", "name": "Persona"}))
	}
	w.api.mu.Lock()
	w.api.extra = func(out http.ResponseWriter, r *http.Request, _ []byte) bool {
		if r.URL.Path != "/open-apis/im/v1/messages" {
			return false
		}
		writeWakeItems(out, items)
		return true
	}
	w.api.mu.Unlock()
	if err := w.botWake(w.mentionWakeRequest(t, askChat, "check", "joined", at)); err != nil {
		t.Fatal(err)
	}
	if got := w.api.count("GET /open-apis/im/v1/messages/om_budget_"); got != botWakeReadbackMost {
		t.Fatalf("single-message reads = %d, want %d", got, botWakeReadbackMost)
	}
	if len(w.handed()) != 0 {
		t.Fatal("readback of a different mention must not wake the assistant")
	}
}

const (
	botWakeWindow       = 15 * time.Second
	botWakeProbeMost    = 20
	botWakeReadbackMost = 3
)

const (
	askChat   = "oc_ask"
	topicChat = "oc_topic"
)

var atBot = []botcard.Mention{{Key: "@_user_1", Name: "Persona", ID: botcard.UserID{OpenID: "ou_bot"}}}

type wakeTestLog struct {
	mu    sync.Mutex
	lines []string
}

func (l *wakeTestLog) log(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *wakeTestLog) got() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, ",")
}

type wakeTestAPI struct {
	mu    sync.Mutex
	calls []string
	extra func(http.ResponseWriter, *http.Request, []byte) bool
	read  map[string]any
}

func newWakeTestAPI(t *testing.T) (*wakeTestAPI, botport.Client) {
	t.Helper()
	f := &wakeTestAPI{read: make(map[string]any)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.calls = append(f.calls, r.Method+" "+r.URL.Path+" "+string(body))
		extra, items := f.extra, f.read[strings.TrimPrefix(r.URL.Path, "/open-apis/im/v1/messages/")]
		f.mu.Unlock()
		if extra != nil && extra(w, r, body) {
			return
		}
		switch {
		case r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal":
			fmt.Fprint(w, `{"code":0,"tenant_access_token":"t-cli_test","expire":7200}`)
		case strings.HasPrefix(r.URL.Path, "/open-apis/im/v1/messages/") && r.Method == http.MethodGet:
			writeWakeItems(w, items)
		case r.URL.Path == "/open-apis/im/v1/messages" && r.Method == http.MethodPost:
			fmt.Fprint(w, `{"code":0,"data":{"message_id":"om_notice","chat_id":"oc_p2p"}}`)
		default:
			fmt.Fprint(w, `{"code":404}`)
		}
	}))
	t.Cleanup(srv.Close)
	api := botport.New("cli_test", "s3cret", srv.URL)
	if api == nil {
		t.Skip("requires the Lark module")
	}
	return f, api
}

func (f *wakeTestAPI) count(fragment string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	var count int
	for _, call := range f.calls {
		if strings.Contains(call, fragment) {
			count++
		}
	}
	return count
}

func (f *wakeTestAPI) sendCount() int {
	return f.count("POST /open-apis/im/v1/messages ")
}

func (f *wakeTestAPI) sends() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var sends []string
	for _, call := range f.calls {
		if strings.HasPrefix(call, "POST /open-apis/im/v1/messages ") {
			sends = append(sends, call)
		}
	}
	return strings.Join(sends, "\n")
}

type wakeWorld struct {
	log      func(string, ...any)
	notice   func(context.Context, botport.Client, string, string, string, string, string)
	clock    func() time.Time
	wait     func(context.Context, time.Duration) bool
	target   botguard.WakeTarget
	state    botguard.WakeState
	api      *wakeTestAPI
	grants   botguard.WakeGrants
	mu       sync.Mutex
	messages []assistantwire.FeishuMessage
	sources  []botcard.MessageEvent
	blocked  string
	topic    bool
	read     bool
}

func newWakeWorld(t *testing.T) *wakeWorld {
	t.Helper()
	return newLoggedWakeWorld(t, &wakeTestLog{})
}

func newLoggedWakeWorld(t *testing.T, log *wakeTestLog) *wakeWorld {
	t.Helper()
	api, client := newWakeTestAPI(t)
	w := &wakeWorld{api: api, clock: time.Now, log: log.log}
	w.target = botguard.NewWakeTarget(client, "ou_me", "oc_p2p", time.Now(),
		func(chat string) bool { return chat != "" && chat == w.blocked },
		func(chat string) bool { return chat == topicChat && w.topic },
	)
	w.notice = func(ctx context.Context, api botport.Client, _, ownerChat, _, _, uuid string) {
		if _, err := api.Send(ctx, "chat_id", ownerChat, botcard.TypeText, botcard.TextContent("Invitation status"), uuid); err != nil {
			t.Error(err)
		}
	}
	return w
}

func (w *wakeWorld) wakeHost() botguard.WakeHost {
	return botguard.NewWakeHost(
		func() botguard.WakeTarget { return w.target }, w.clock, w.wait, w.log,
		func(botport.Client) (string, string) { return "ou_bot", "Persona" },
		func() botguard.WakeGrants { return w.grants }, w.notice,
		func(_ botport.Client, _ string, _ time.Time, ev botcard.MessageEvent, message assistantwire.FeishuMessage, _ time.Time) error {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.sources = append(w.sources, ev)
			w.messages = append(w.messages, message)
			return nil
		}, 16<<20,
	)
}

func (w *wakeWorld) botWake(raw json.RawMessage) error {
	_, _, err := w.state.WakeChannelCall(w.wakeHost(), "larkx", "larkx", "feishu_bot_wake", raw, func() bool { return true })
	return err
}

func (w *wakeWorld) botWakeIdentity(raw json.RawMessage) (map[string]string, error) {
	result, _, err := w.state.WakeChannelCall(w.wakeHost(), "larkx", "larkx", "feishu_bot_identity", raw, func() bool { return true })
	if err != nil {
		return nil, err
	}
	return result.(map[string]string), nil
}

func (w *wakeWorld) handed() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var ids []string
	for _, source := range w.sources {
		ids = append(ids, source.Message.MessageID)
	}
	return ids
}

func (w *wakeWorld) checkWakeHandoff(t *testing.T, id string) {
	t.Helper()
	if got := w.handed(); !slices.Equal(got, []string{id}) {
		t.Fatalf("handoff = %v, want %s", got, id)
	}
	if source := w.sources[0].Message; source.ChatID != askChat || source.MessageID != id {
		t.Fatalf("wrong source: %+v", source)
	}
	if w.messages[0].From != assistantwire.FeishuFromMentionWake {
		t.Fatalf("wrong ingress: %s", w.messages[0].From)
	}
}

func textContent(text string) string {
	data, _ := json.Marshal(map[string]string{"text": text})
	return string(data)
}

func askEvent(id, from, text string, mentions []botcard.Mention, fields map[string]any) botcard.MessageEvent {
	var ev botcard.MessageEvent
	ev.Sender.SenderType, ev.Sender.SenderID.OpenID = "user", from
	ev.Message.ChatID = askChat
	if chat, ok := fields["chat_id"].(string); ok {
		ev.Message.ChatID = chat
	}
	ev.Message.MessageID, ev.Message.ChatType, ev.Message.MessageType = id, "group", "text"
	ev.Message.Content, ev.Message.Mentions = textContent(text), mentions
	ev.Message.CreateTime, _ = fields["create_time"].(string)
	ev.Message.ThreadID, _ = fields["thread_id"].(string)
	return ev
}

func (w *wakeWorld) send(t *testing.T, ev botcard.MessageEvent) {
	t.Helper()
	w.state.ObserveBotMention(w.target, ev, "ou_bot", w.read, time.Now())
}

func TestTopicsCommandText(t *testing.T) {
	bot := []botcard.Mention{{Key: "@_user_1", Name: "Persona"}}
	for _, c := range []struct {
		text     string
		on, isIt bool
	}{
		{"/topics", true, true}, {"/Topics on", true, true}, {"  /topics off ", false, true}, {"／topics", true, true},
		{"/话题群", true, true}, {"/话题群 关", false, true}, {"@_user_1 /topics", true, true}, {"@Persona /topics off", false, true},
		{"/topics now", false, false}, {"/topics off now", false, false}, {"/topicsoff", false, false}, {"topics", false, false},
		{"@_user_1 请 /topics", false, false}, {"/new", false, false}, {"", false, false},
	} {
		cmd, _, isIt := botguard.ParseTopicsCommand(c.text, bot)
		if on := cmd == "on" || cmd == "home"; on != c.on || isIt != c.isIt { // "home" is on too
			t.Errorf("topicsCmd(%q) on = %v, %v; want %v, %v", c.text, on, isIt, c.on, c.isIt)
		}
	}
}
