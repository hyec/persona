package botguard

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/botcard"
	"github.com/nwverse/persona/server/internal/botport"
	"github.com/nwverse/persona/server/internal/extension"
	"github.com/nwverse/persona/server/internal/lazyre"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
	"github.com/nwverse/persona/server/internal/textfmt"
)

const (
	botWakeWindow = 15 * time.Second
	botWakeWait   = 1500 * time.Millisecond
	botWakeTTL    = 5 * time.Minute
	botWakeMost   = 1024
)

var (
	botWakeOpenChat = lazyre.New(`^oc_[A-Za-z0-9_-]{1,253}$`)
	botWakeOpenMsg  = lazyre.New(`^om_[A-Za-z0-9_-]{1,253}$`)
	botWakeLocalID  = lazyre.New(`^[1-9][0-9]{0,31}$`)
)

type wakeRequest struct {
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

type botWakeKey struct {
	app, owner, chat string
	pairedAt         time.Time
	question         [32]byte
}

func (key botWakeKey) samePair(other botWakeKey) bool {
	return key.app == other.app && key.owner == other.owner && key.pairedAt.Equal(other.pairedAt)
}

func (key botWakeKey) sameChat(other botWakeKey) bool {
	return key.samePair(other) && key.chat == other.chat
}

type botWakeAnchor struct {
	id, thread string
	at         time.Time
	native     bool
}

type botWakeEntry struct {
	key     botWakeKey
	localID string
	anchor  botWakeAnchor
	until   time.Time
}

// WakeState holds only identifiers, timestamps and digests. All decisions that transfer
// a source to one ingress run under the same lock.
type WakeState struct {
	mu      sync.Mutex
	entries []botWakeEntry
	chats   map[botWakePair]botWakeChatSnapshot
	changed chan struct{}
}

func (s *WakeState) prune(now time.Time) {
	s.entries = slices.DeleteFunc(s.entries, func(e botWakeEntry) bool { return !e.until.After(now) })
}

func (s *WakeState) add(entry botWakeEntry, now time.Time) {
	entry.until = now.Add(botWakeTTL)
	s.entries = append(s.entries, entry)
	if len(s.entries) > botWakeMost {
		s.entries = slices.Delete(s.entries, 0, 1)
	}
	if s.changed != nil {
		close(s.changed)
		s.changed = nil
	}
}

func (s *WakeState) start(key botWakeKey, id string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prune(now)
	for _, e := range s.entries {
		if e.localID == id && e.key.samePair(key) {
			return false
		}
	}
	s.add(botWakeEntry{key: key, localID: id}, now)
	return true
}

func (s *WakeState) claim(key botWakeKey, localID string, anchor botWakeAnchor, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prune(now)
	for _, e := range s.entries {
		if !e.key.sameChat(key) || e.anchor.id == "" {
			continue
		}
		if e.anchor.id == anchor.id && (e.anchor.native || e.localID != "") {
			return false
		}
		if e.anchor.native && e.key.question == key.question && assistantwire.FeishuMentionWakeSynthetic(anchor.id) &&
			e.anchor.at.Sub(anchor.at).Abs() <= botWakeWindow {
			return false
		}
	}
	s.add(botWakeEntry{key: key, localID: localID, anchor: anchor}, now)
	return true
}

func (s *WakeState) observe(key botWakeKey, anchor botWakeAnchor, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prune(now)
	for _, e := range s.entries {
		if e.localID == "" || e.anchor.id == "" {
			continue
		}
		if e.key.sameChat(key) && (e.anchor.id == anchor.id ||
			e.key.question == key.question && assistantwire.FeishuMentionWakeSynthetic(e.anchor.id) &&
				e.anchor.at.Sub(anchor.at).Abs() <= botWakeWindow) {
			return true
		}
	}
	for i := range s.entries {
		if e := &s.entries[i]; e.localID == "" && e.key == key && e.anchor.id == anchor.id {
			e.anchor.native = e.anchor.native || anchor.native
			return false
		}
	}
	s.add(botWakeEntry{key: key, anchor: anchor}, now)
	return false
}

func (s *WakeState) wait(ctx context.Context, key botWakeKey, at time.Time, clock func() time.Time) (string, botWakeAnchor, bool) {
	for {
		s.mu.Lock()
		s.prune(clock())
		var match botWakeAnchor
		chat := key.chat
		for _, e := range s.entries {
			if e.localID != "" {
				continue
			}
			if key.chat != "" {
				if e.key == key {
					match = nearerWakeAnchor(match, e.anchor, at)
				}
				continue
			}
			if !key.samePair(e.key) || e.key.question != key.question || !botWakeOpenChat.MatchString(e.key.chat) ||
				e.anchor.at.Sub(at).Abs() > botWakeWindow {
				continue
			}
			if match.id != "" && (chat != e.key.chat || match.id != e.anchor.id) {
				s.mu.Unlock()
				return "", botWakeAnchor{}, true
			}
			chat, match = e.key.chat, e.anchor
		}
		if match.id != "" || ctx.Err() != nil {
			s.mu.Unlock()
			return chat, match, false
		}
		if s.changed == nil {
			s.changed = make(chan struct{})
		}
		changed := s.changed
		s.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
		}
	}
}

func nearerWakeAnchor(best, other botWakeAnchor, at time.Time) botWakeAnchor {
	distance := other.at.Sub(at).Abs()
	if distance > botWakeWindow {
		return best
	}
	if best.id == "" && best.at.IsZero() || distance < best.at.Sub(at).Abs() {
		return other
	}
	if other.id != best.id && distance == best.at.Sub(at).Abs() {
		best.id = "" // An ambiguous timestamp must not choose a reply target.
	}
	return best
}

func wakeQuestion(text string) string {
	if question, ok := botcard.ReadCommand(text); ok {
		text = question
	}
	return strings.Join(strings.Fields(text), " ")
}

func wakeKey(app string, owner wakeOwner, chat, question string) botWakeKey {
	return botWakeKey{app: app, owner: owner.openID, pairedAt: owner.at.UTC(), chat: chat, question: sha256.Sum256([]byte(wakeQuestion(question)))}
}

type wakeOwner struct {
	openID string
	chatID string
	at     time.Time
}

// WakeTarget supplies the bot client and group policy for one attempt.
type WakeTarget struct {
	api     botport.Client
	owner   wakeOwner
	blocked func(string) bool
	topic   func(string) bool
}

func NewWakeTarget(api botport.Client, openID, chatID string, pairedAt time.Time, blocked, topic func(string) bool) WakeTarget {
	return WakeTarget{api: api, owner: wakeOwner{openID: openID, chatID: chatID, at: pairedAt}, blocked: blocked, topic: topic}
}

type wakeNotice func(ctx context.Context, api botport.Client, ownerID, ownerChatID, chatID, status, uuid string)
type wakeAccept func(api botport.Client, ownerID string, pairedAt time.Time, event botcard.MessageEvent, message assistantwire.FeishuMessage, now time.Time) error

// WakeHost supplies the manager operations needed to validate and hand off a wake.
type WakeHost struct {
	target          func() WakeTarget
	clock           func() time.Time
	wait            func(context.Context, time.Duration) bool
	log             func(string, ...any)
	botInfo         func(botport.Client) (openID, name string)
	grants          func() WakeGrants
	notice          wakeNotice
	accept          wakeAccept
	maxRequestBytes int
}

func NewWakeHost(target func() WakeTarget, clock func() time.Time, wait func(context.Context, time.Duration) bool,
	log func(string, ...any), botInfo func(botport.Client) (string, string), grants func() WakeGrants,
	notice wakeNotice, accept wakeAccept, maxRequestBytes int,
) WakeHost {
	return WakeHost{target: target, clock: clock, wait: wait, log: log, botInfo: botInfo,
		grants: grants, notice: notice, accept: accept, maxRequestBytes: maxRequestBytes}
}

type WakeGrants interface {
	OwnerToken(context.Context, string, string, string) (token string, granted bool, err error)
}

// WakeChannelCall dispatches the private paired-bot handoff from a live connector.
func (s *WakeState) WakeChannelCall(host WakeHost, extensionID, channelID, method string, params json.RawMessage, active func() bool) (any, bool, error) {
	if method != "feishu_bot_identity" && method != "feishu_bot_wake" {
		return nil, false, nil
	}
	if !botport.AllowsWakeConnector(extensionID, channelID) || !active() {
		return nil, true, &rpc.Error{Code: extension.CodePermissionDenied, Message: "paired bot channel unavailable"}
	}
	target := host.target()
	if method == "feishu_bot_identity" {
		result, err := s.identity(host, target, params)
		return result, true, err
	}
	return struct{}{}, true, s.wake(host, target, params)
}

// ObserveBotMention records the official message even when its group has no native route.
func (s *WakeState) ObserveBotMention(target WakeTarget, ev botcard.MessageEvent, bot string, reads bool, now time.Time) bool {
	msg := ev.Message
	if len(msg.Mentions) == 0 || !botWakeOpenMsg.MatchString(msg.MessageID) || ev.At().IsZero() {
		return false
	}
	if !MentionsBot(msg.Mentions, bot) {
		return false
	}
	question := botcard.BotMentionText(msg.MessageType, msg.Content, msg.Mentions, bot)
	if wakeQuestion(question) == "" {
		return false
	}
	content := botcard.ParseContent(msg.MessageType, msg.Content, msg.Mentions)
	isBot := func(m botcard.Mention) bool { return m.ID.OpenID == bot }
	command := content.StripLeadingMentions(msg.Mentions, isBot)
	_, ai := botcard.AICommand(command)
	_, read := botcard.ReadCommand(command)
	topics := IsExecutableTopicsCommand(ev)
	native := target.topic(msg.ChatID) || topics || ai || read && reads
	return s.observe(wakeKey(target.api.AppID(), target.owner, msg.ChatID, question),
		botWakeAnchor{id: msg.MessageID, thread: msg.ThreadID, at: ev.At(), native: native}, now)
}

func (s *WakeState) identity(host WakeHost, target WakeTarget, raw json.RawMessage) (map[string]string, error) {
	var in struct {
		ChatID string `json:"open_chat_id"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		host.log("bots: mention wake identity rejected: invalid request")
		return nil, err
	}
	api, owner := target.api, target.owner
	if api == nil || owner.openID == "" || owner.chatID == "" {
		host.log("bots: mention wake identity rejected: paired bot unavailable")
		return map[string]string{}, nil
	}
	if in.ChatID != "" && (!botWakeOpenChat.MatchString(in.ChatID) || target.blocked(in.ChatID)) {
		host.log("bots: mention wake identity rejected: invalid or blocked group")
		return map[string]string{}, nil
	}
	app := api.AppID()
	if lister, ok := api.(botWakeChatLister); in.ChatID == "" && ok {
		started := host.clock()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if list, err := lister.BotChats(ctx); err == nil && ctx.Err() == nil {
			s.rememberChats(app, owner, list, started)
		}
	}
	return map[string]string{"app_id": app}, nil
}

func (s *WakeState) wake(host WakeHost, target WakeTarget, raw json.RawMessage) error {
	var envelope struct {
		Wake wakeRequest `json:"wake"`
	}
	if len(raw) > host.maxRequestBytes || json.Unmarshal(raw, &envelope) != nil {
		host.log("bots: mention wake rejected: invalid request")
		return errors.New("feishu mention wake: invalid request")
	}
	w := envelope.Wake
	now := host.clock()
	at := time.UnixMilli(w.AtMS)
	if (w.ChatID != "" && !botWakeOpenChat.MatchString(w.ChatID)) || !botWakeLocalID.MatchString(w.LocalID) ||
		!botWakeLocalID.MatchString(string(w.LarkxChatID)) || wakeQuestion(w.Question) == "" || len(w.Question) > 20000 ||
		at.Before(now.Add(-botWakeTTL)) || at.After(now.Add(botWakeWindow)) ||
		w.Invited != (w.Invitation == "joined") {
		host.log("bots: mention wake rejected: invalid message")
		return errors.New("feishu mention wake: invalid message")
	}
	switch w.Invitation {
	case "already_in_chat", "joined", "pending_approval", "restricted":
	default:
		host.log("bots: mention wake rejected: invalid invitation status")
		return errors.New("feishu mention wake: invalid invitation status")
	}
	api, owner := target.api, target.owner
	if api == nil || w.AppID != api.AppID() ||
		owner.openID == "" || owner.chatID == "" {
		host.log("bots: mention wake rejected: paired bot unavailable")
		return errors.New("feishu mention wake: paired bot unavailable")
	}
	if target.blocked(w.ChatID) {
		host.log("bots: mention wake rejected: group blocked")
		return errors.New("feishu mention wake: paired bot unavailable")
	}
	key := wakeKey(api.AppID(), owner, w.ChatID, w.Question)
	if !s.start(key, w.LocalID, now) {
		host.log("bots: mention wake dropped: duplicate local message")
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if w.Invitation == "pending_approval" || w.Invitation == "restricted" {
		host.notice(ctx, api, owner.openID, owner.chatID, w.ChatID, w.Invitation, wakeDigest(key, w.LocalID))
		return nil
	}
	if target.topic(w.ChatID) {
		host.log("bots: mention wake dropped: group uses the native topic route")
		return nil
	}

	var anchor botWakeAnchor
	if !w.Invited {
		wait, stop := context.WithTimeout(ctx, botWakeWait)
		var ambiguous bool
		w.ChatID, anchor, ambiguous = s.wait(wait, key, at, host.clock)
		stop()
		if ambiguous {
			host.log("bots: mention wake dropped: ambiguous official events")
			return nil
		}
		if anchor.id != "" {
			host.log("bots: mention wake matched official event")
		}
	}
	if w.ChatID == "" {
		w.ChatID, anchor = s.resolveBotWakeChat(ctx, host, target, w, at)
		if w.ChatID == "" {
			host.log("bots: mention wake dropped: could not resolve open_chat_id")
			return nil
		}
	}
	if target.blocked(w.ChatID) || target.topic(w.ChatID) {
		host.log("bots: mention wake dropped: resolved group blocked or uses the native topic route")
		return nil
	}
	if anchor.native {
		host.log("bots: mention wake dropped: official event uses a native route")
		return nil
	}
	if anchor.id == "" && key.chat != "" {
		var found bool
		anchor, found = findBotWakeMessage(ctx, host, target, w, at)
		if anchor.id == "" && found {
			// The owner grant worked, but the request was absent, recalled, or ambiguous.
			host.log("bots: mention wake dropped: no unambiguous owner history message")
			return nil
		}
	}
	key = wakeKey(api.AppID(), owner, w.ChatID, w.Question)
	if anchor.id == "" {
		host.log("bots: mention wake using synthetic source")
		anchor = botWakeAnchor{id: "bw_" + wakeDigest(key, w.LocalID), at: at}
	}
	if !s.claim(key, w.LocalID, anchor, host.clock()) {
		host.log("bots: mention wake dropped: duplicate source")
		return nil
	}
	var ev botcard.MessageEvent
	ev.Sender.SenderType, ev.Sender.SenderID.OpenID = "user", owner.openID
	ev.Message.ChatID, ev.Message.ChatType, ev.Message.MessageType = w.ChatID, "group", "text"
	// Keep the thread in the additive wake payload. An older assistant sees a group event
	// without a thread or top-level admission, so it cannot start an ordinary topic run.
	ev.Message.MessageID, w.ThreadID = anchor.id, assistantwire.FeishuThreadID(anchor.thread)
	ev.Message.CreateTime = strconv.FormatInt(anchor.at.UnixMilli(), 10)
	event, _ := json.Marshal(ev)
	w.Question, w.Quote, w.Context = textfmt.Clip(w.Question, 5000), textfmt.Clip(w.Quote, 4000), textfmt.Clip(w.Context, 12000)
	w.Images = slices.DeleteFunc(w.Images, func(image proto.Image) bool {
		return !strings.HasPrefix(image.Mime, "image/") || image.Data == "" || len(image.Data) > 4<<20
	})
	w.Images = w.Images[:min(4, len(w.Images))]
	for i := range w.Images {
		w.Images[i] = proto.Image{Mime: w.Images[i].Mime, Data: w.Images[i].Data}
	}
	return host.accept(api, owner.openID, owner.at, ev, assistantwire.FeishuMessage{
		Event: event, From: assistantwire.FeishuFromMentionWake, Wake: &w.FeishuMentionWake,
	}, now)
}

func wakeDigest(key botWakeKey, localID string) string {
	sum := sha256.Sum256([]byte(key.app + "|" + key.owner + "|" + localID))
	return hex.EncodeToString(sum[:16])
}
