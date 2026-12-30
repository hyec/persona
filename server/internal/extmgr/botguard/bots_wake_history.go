package botguard

import (
	"context"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/botcard"
	"github.com/nwverse/persona/server/internal/botport"
)

const botWakeReadbackMost = 3

type botWakeMatch struct {
	api                   botport.Client
	owner, app, bot, name string
	question              string
	at                    time.Time
	readbacks             map[string][]botcard.Item
}

func newBotWakeMatch(host WakeHost, api botport.Client, owner, question string, at time.Time) botWakeMatch {
	bot, name := host.botInfo(api)
	return botWakeMatch{
		api: api, owner: owner, app: api.AppID(), bot: bot, name: name,
		question: wakeQuestion(question), at: at, readbacks: make(map[string][]botcard.Item),
	}
}

func (m *botWakeMatch) candidate(item botcard.Item, chat string) bool {
	return (item.ChatID == "" || item.ChatID == chat) && !item.Deleted && item.UpperMessageID == "" &&
		botWakeOpenMsg.MatchString(item.MessageID) && item.At().Sub(m.at).Abs() <= botWakeWindow &&
		item.Sender.SenderType == "user" && item.Sender.ID == m.owner
}

func (m *botWakeMatch) mentions(item botcard.Item) []botcard.Mention {
	mentions := item.MentionList()
	for i, mention := range item.Mentions {
		if mention.IDType == "" && strings.HasPrefix(mention.ID, "ou_") {
			mentions[i].ID.OpenID = mention.ID
		}
		switch {
		case mention.ID == m.bot && (mention.IDType == "" || mention.IDType == "open_id"),
			m.app != "" && mention.ID == m.app && (mention.IDType == "" || mention.IDType == "app_id"),
			mention.ID == "" && m.name != "" && mention.Name == m.name && strings.HasPrefix(mention.Key, "@_user_"):
			mentions[i].ID.OpenID = m.bot
		}
	}
	return mentions
}

func (m *botWakeMatch) botWakeMention(item botcard.Item) botWakeAnchor {
	mentions := m.mentions(item)
	if !MentionsBot(mentions, m.bot) ||
		wakeQuestion(botcard.BotMentionText(item.MsgType, item.Body.Content, mentions, m.bot)) != m.question {
		return botWakeAnchor{}
	}
	return botWakeAnchor{id: item.MessageID, thread: item.ThreadID, at: item.At()}
}

func (m *botWakeMatch) anchor(ctx context.Context, item botcard.Item, chat string) botWakeAnchor {
	if anchor := m.botWakeMention(item); anchor.id != "" {
		return anchor
	}
	if len(item.Mentions) == 0 || ctx.Err() != nil {
		return botWakeAnchor{}
	}
	// The tenant read can have the bot's open ID when the owner list does not. Read each candidate
	// at most once across all rounds and only accept the message that was requested.
	items, read := m.readbacks[item.MessageID]
	if !read && len(m.readbacks) < botWakeReadbackMost {
		fetched, err := m.api.Message(ctx, item.MessageID)
		if err == nil {
			items = fetched
		}
		m.readbacks[item.MessageID] = items
	}
	for _, readback := range items {
		if readback.ChatID == "" {
			readback.ChatID = chat
		}
		if readback.MessageID == item.MessageID && m.candidate(readback, chat) {
			if anchor := m.botWakeMention(readback); anchor.id != "" {
				return anchor
			}
		}
	}
	return botWakeAnchor{}
}

type botWakeScan struct {
	chat              string
	anchor            botWakeAnchor
	items, ownerItems int
	available         bool
	hadFailure        bool
	ambiguous         bool
}

func (s *botWakeScan) read(ctx context.Context, r *botWakeReader, m *botWakeMatch, chat string, nearest bool) {
	items, available := r.messages(ctx, chat, m.at)
	s.available = s.available || available
	s.hadFailure = s.hadFailure || !available
	s.items += len(items)
	for _, item := range items {
		if !m.candidate(item, chat) {
			continue
		}
		s.ownerItems++
		found := m.anchor(ctx, item, chat)
		if found.id == "" {
			continue
		}
		if nearest {
			s.anchor = nearerWakeAnchor(s.anchor, found, m.at)
			continue
		}
		if s.chat != "" && (s.chat != chat || s.anchor.id != found.id) {
			s.ambiguous = true
			return
		}
		s.chat, s.anchor = chat, found
	}
}

func logBotWakeScan(host WakeHost, attempt, chats, newlyJoined, named, owned int, scan botWakeScan) {
	host.log("bots: mention wake history scan attempt=%d chats=%d new=%d named=%d owned=%d items=%d owner_items=%d",
		attempt+1, chats, newlyJoined, named, owned, scan.items, scan.ownerItems)
}
