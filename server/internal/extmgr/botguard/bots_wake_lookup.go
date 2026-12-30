package botguard

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/botcard"
	"github.com/nwverse/persona/server/internal/botport"
)

const (
	botWakeProbeMost       = 20
	botWakeChatSnapshotTTL = 45 * time.Second
)

var botWakeScopes = [...]string{"im:message.group_msg:get_as_user", "im:message:readonly"}

type botWakeChatLister interface {
	BotChats(context.Context) ([]botcard.BotChatSummary, error)
}

type botWakeHistory interface {
	GroupMessagesAsUser(context.Context, string, string, time.Time, time.Time) ([]botcard.Item, error)
}

// A lookup reuses the owner's grants across candidates, including a refreshed token.
type botWakeReader struct {
	history botWakeHistory
	grants  WakeGrants
	owner   string
	tokens  [len(botWakeScopes)]string
	checked [len(botWakeScopes)]bool
	failed  bool
}

func newBotWakeReader(host WakeHost, api botport.Client, owner string) *botWakeReader {
	history, _ := api.(botWakeHistory)
	grants := host.grants()
	return &botWakeReader{history: history, grants: grants, owner: owner}
}

func (r *botWakeReader) token(ctx context.Context, i int) string {
	if r.grants != nil && !r.checked[i] {
		r.checked[i] = true
		token, granted, err := r.grants.OwnerToken(ctx, r.owner, botWakeScopes[i], "")
		r.failed = r.failed || err != nil
		if err == nil && granted {
			r.tokens[i] = token
		}
	}
	return r.tokens[i]
}

func (r *botWakeReader) hasGrant(ctx context.Context) bool {
	for i := range botWakeScopes {
		if r.token(ctx, i) != "" {
			return true
		}
	}
	return false
}

func wakeUnauthorized(err error) bool {
	var status interface{ HTTPStatus() int }
	return errors.As(err, &status) && status.HTTPStatus() == http.StatusUnauthorized
}

func (r *botWakeReader) messages(ctx context.Context, chat string, at time.Time) ([]botcard.Item, bool) {
	start, end := at.Add(-botWakeWindow), at.Add(botWakeWindow)
	for i, scope := range botWakeScopes {
		token := r.token(ctx, i)
		if token == "" {
			continue
		}
		items, err := r.history.GroupMessagesAsUser(ctx, token, chat, start, end)
		code := botcard.ErrorCode(err)
		if botcard.TokenGone(code) || code == 99991668 || code == 99991677 || wakeUnauthorized(err) {
			fresh, granted, refreshErr := r.grants.OwnerToken(ctx, r.owner, scope, token)
			r.tokens[i] = ""
			if refreshErr != nil || !granted || fresh == "" {
				continue
			}
			r.tokens[i] = fresh
			items, err = r.history.GroupMessagesAsUser(ctx, fresh, chat, start, end)
		}
		if err == nil {
			return items, true
		}
	}
	return nil, false
}

type botWakePair struct {
	app, owner string
}

type botWakeChatSnapshot struct {
	at, pairedAt time.Time
	chats        map[string]bool
}

func (s *WakeState) rememberChats(app string, owner wakeOwner, list []botcard.BotChatSummary, at time.Time) {
	chats := make(map[string]bool, len(list))
	for _, chat := range list {
		if id := chat.ChatID(); botWakeOpenChat.MatchString(id) {
			chats[id] = true
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for pair, snapshot := range s.chats {
		if at.Sub(snapshot.at) >= botWakeChatSnapshotTTL {
			delete(s.chats, pair)
		}
	}
	if s.chats == nil {
		s.chats = make(map[botWakePair]botWakeChatSnapshot)
	}
	pair := botWakePair{app: app, owner: owner.openID}
	if !s.chats[pair].at.After(at) {
		s.chats[pair] = botWakeChatSnapshot{at: at, pairedAt: owner.at, chats: chats}
	}
}

func (s *WakeState) priorChats(app string, owner wakeOwner, now time.Time) map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	pair := botWakePair{app: app, owner: owner.openID}
	snapshot := s.chats[pair]
	if !snapshot.pairedAt.Equal(owner.at) || now.Sub(snapshot.at) >= botWakeChatSnapshotTTL {
		return nil
	}
	return snapshot.chats // Snapshots are replaced under the lock and never mutated.
}

func botWakeDelays(invited bool) []time.Duration {
	if invited {
		return []time.Duration{0, 600 * time.Millisecond, 1500 * time.Millisecond, 3000 * time.Millisecond}
	}
	return []time.Duration{0}
}

func waitForWakeRetry(ctx context.Context, host WakeHost, delay time.Duration) bool {
	if delay == 0 || ctx.Err() != nil {
		return ctx.Err() == nil
	}
	if host.wait != nil {
		return host.wait(ctx, delay)
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// With a known chat, keep selecting the nearest message within the window.
func findBotWakeMessage(ctx context.Context, host WakeHost, target WakeTarget, w wakeRequest, at time.Time) (botWakeAnchor, bool) {
	r := newBotWakeReader(host, target.api, target.owner.openID)
	if r.history == nil || !r.hasGrant(ctx) {
		return botWakeAnchor{}, false
	}
	match := newBotWakeMatch(host, target.api, target.owner.openID, w.Question, at)
	if match.bot == "" {
		return botWakeAnchor{}, false
	}
	var available bool
	for attempt, delay := range botWakeDelays(w.Invited) {
		if !waitForWakeRetry(ctx, host, delay) {
			break
		}
		var scan botWakeScan
		scan.read(ctx, r, &match, w.ChatID, true)
		logBotWakeScan(host, attempt, 1, 0, 0, 0, scan)
		if scan.anchor.id == "" && !scan.anchor.at.IsZero() {
			host.log("bots: mention wake dropped: ambiguous owner history messages")
			return botWakeAnchor{}, true
		}
		if scan.anchor.id != "" {
			return scan.anchor, true
		}
		if scan.hadFailure {
			host.log("bots: mention wake owner history lookup incomplete")
		}
		available = available || scan.available
	}
	return botWakeAnchor{}, available || ctx.Err() != nil
}

type botWakeChats struct {
	total                            int
	newlyJoined, named, owned, other []botcard.BotChatSummary
}

func classifyBotWakeChats(list []botcard.BotChatSummary, before map[string]bool, target WakeTarget, name string) botWakeChats {
	seen := make(map[string]bool, len(list))
	chats := make([]botcard.BotChatSummary, 0, len(list))
	for _, chat := range list {
		id := chat.ChatID()
		if !botWakeOpenChat.MatchString(id) || target.blocked(id) || seen[id] {
			continue
		}
		seen[id] = true
		chats = append(chats, chat)
	}
	// The platform lists oldest first. Put recent memberships first within each priority.
	slices.Reverse(chats)
	tiers := botWakeChats{total: len(chats)}
	for _, chat := range chats {
		switch {
		case before != nil && !before[chat.ChatID()]:
			tiers.newlyJoined = append(tiers.newlyJoined, chat)
		case name != "" && chat.Name() == name:
			tiers.named = append(tiers.named, chat)
		case chat.OwnerID() == target.owner.openID:
			tiers.owned = append(tiers.owned, chat)
		default:
			tiers.other = append(tiers.other, chat)
		}
	}
	return tiers
}

func (c botWakeChats) scan(ctx context.Context, r *botWakeReader, m *botWakeMatch) botWakeScan {
	var scan botWakeScan
	var probed int
	for _, tier := range [][]botcard.BotChatSummary{c.newlyJoined, c.named, c.owned, c.other} {
		for _, chat := range tier {
			if probed == botWakeProbeMost || ctx.Err() != nil || scan.ambiguous {
				return scan
			}
			probed++
			scan.read(ctx, r, m, chat.ChatID(), false)
		}
	}
	return scan
}

func botWakeChatFallback(host WakeHost, chats botWakeChats, target WakeTarget, w wakeRequest) string {
	var joined, named []botcard.BotChatSummary
	for _, chat := range chats.newlyJoined {
		if !target.topic(chat.ChatID()) {
			joined = append(joined, chat)
		}
	}
	for _, chat := range chats.named {
		if !target.topic(chat.ChatID()) &&
			(!w.OwnerIsChatOwner || chat.OwnerID() == "" || chat.OwnerID() == target.owner.openID) {
			named = append(named, chat)
		}
	}
	var id string
	switch {
	case len(joined) == 1:
		id = joined[0].ChatID()
	case len(joined) == 0 && len(named) == 1:
		id = named[0].ChatID()
	case len(named) > 1 || len(joined) > 1:
		host.log("bots: mention wake dropped: ambiguous group without owner history")
	}
	if id != "" {
		if w.Invited {
			host.log("bots: mention wake resolved by unique post-join group without history match")
		} else {
			host.log("bots: mention wake resolved by chat name without owner history")
		}
	}
	return id
}

func (s *WakeState) resolveBotWakeChat(ctx context.Context, host WakeHost, target WakeTarget, w wakeRequest, at time.Time) (string, botWakeAnchor) {
	api := target.api
	lister, ok := api.(botWakeChatLister)
	if !ok {
		host.log("bots: mention wake chat list unavailable")
		return "", botWakeAnchor{}
	}
	var before map[string]bool
	if w.Invited {
		before = s.priorChats(api.AppID(), target.owner, host.clock())
	}
	r := newBotWakeReader(host, api, target.owner.openID)
	var match botWakeMatch
	hasGrant := r.hasGrant(ctx)
	if hasGrant && r.history != nil {
		match = newBotWakeMatch(host, api, r.owner, w.Question, at)
	}
	var chats botWakeChats
	for attempt, delay := range botWakeDelays(w.Invited) {
		if !waitForWakeRetry(ctx, host, delay) {
			break
		}
		list, err := lister.BotChats(ctx)
		if err != nil {
			host.log("bots: mention wake chat list failed")
			logBotWakeScan(host, attempt, 0, 0, 0, 0, botWakeScan{})
			continue
		}
		chats = classifyBotWakeChats(list, before, target, strings.TrimSpace(w.ChatName))
		var scan botWakeScan
		if match.bot != "" {
			scan = chats.scan(ctx, r, &match)
		}
		logBotWakeScan(host, attempt, chats.total, len(chats.newlyJoined), len(chats.named), len(chats.owned), scan)
		switch {
		case scan.ambiguous:
			host.log("bots: mention wake dropped: ambiguous owner history messages")
			return "", botWakeAnchor{}
		case scan.anchor.id != "":
			host.log("bots: mention wake resolved by owner history")
			return scan.chat, scan.anchor
		case scan.hadFailure:
			host.log("bots: mention wake owner history lookup incomplete")
		case match.bot != "":
			host.log("bots: mention wake owner history contained no matching message")
		}
	}
	if ctx.Err() == nil && (w.Invited || !hasGrant && !r.failed) {
		return botWakeChatFallback(host, chats, target, w), botWakeAnchor{}
	}
	return "", botWakeAnchor{}
}
