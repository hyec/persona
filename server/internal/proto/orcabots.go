package proto

import (
	"encoding/json"

	"github.com/nwverse/persona/server/internal/wireids"
)

// Orca bots (docs/integrations/orca.md "Bots found on a computer", #16891): the bots of the Orca app on one
// computer, as that computer's node reads them from Orca's local runtime socket (bots.roster, bots.chats,
// bots.items.list) and answers the manager's agentbot.roster and agentbot.items. Nothing here goes through Orca
// Cloud. Orca's own words (an item's status, a reply's label) are kept as Orca wrote them.

// OrcaRef is an identifier Orca gives one of its own things: a bot, a chat (an Orca structured session) or an item. It
// is opaque to Persona and never a Persona session or machine id: the Persona session of a chat is the Claude session
// its node lists it under.
type OrcaRef string

// OrcaBotRoster is what agentbot.roster answers: the bots of the computer's Orca. Running is false when Orca is not
// running there (no bots then, and nothing failed). Chats says that the node answers agentbot.chats, agentbot.chat.open
// and agentbot.chat.start now: it lists Orca's chats as sessions, so there is somewhere to go to. An older node leaves
// it out.
type OrcaBotRoster struct {
	Running bool      `json:"running"`
	Bots    []OrcaBot `json:"bots"`
	Chats   bool      `json:"chats,omitempty"`
}

// OrcaBot is one bot. BotID is Orca's id for it, the same for the bot's whole life (a new Home Chat keeps it).
// HomeSessionID is the Orca session of its open Home Chat, empty while it has none; every read and send of the bot
// resolves it again, so a bot that started a new Home Chat is followed there (bots.chats). Folder is the bot's home
// folder on the computer (where its Home Chat runs), empty while that chat is not listed. NeedsYou and Open count its
// items waiting on the owner and still open. An older node leaves out what follows Open.
type OrcaBot struct {
	BotID         OrcaRef `json:"bot_id"`
	Name          string  `json:"name"`
	Agent         string  `json:"agent,omitempty"`
	Paused        bool    `json:"paused,omitempty"`
	Specialty     string  `json:"specialty,omitempty"`
	HomeSessionID OrcaRef `json:"home_session_id,omitempty"`
	HomeTitle     string  `json:"home_title,omitempty"`
	LastActiveMs  int64   `json:"last_active_ms,omitempty"`
	Folder        string  `json:"folder,omitempty"`
	NeedsYou      int     `json:"needs_you,omitempty"`
	Open          int     `json:"open,omitempty"`
	// SessionID is the Persona session the computer lists the open Home Chat under; empty while no list has it.
	SessionID wireids.SessionID `json:"session_id,omitempty"`
	// AgentLabel names an Agent the apps do not know, as on the session's row (Session.agent_label).
	AgentLabel string `json:"agent_label,omitempty"`
	// State is what the bot's chats are doing: OrcaBotStateBlocked while one waits for an approval or an answer, else
	// OrcaBotStateWorking while one works, else OrcaBotStateIdle; OrcaBotStateUnknown ("", omitted on the wire) when
	// none of them is listed or an older node omits it.
	State OrcaBotState `json:"state,omitempty"`
	// LastSaid is the Home Chat's newest reply with words in it and Ask the newest question waiting on the owner, both as
	// Orca has them: cut short, with their Markdown.
	LastSaid string `json:"last_said,omitempty"`
	Ask      string `json:"ask,omitempty"`
	// Waiting is what waits on the owner and in which chat, newest activity first, at most OrcaBotWaitingMax: its items
	// that need them, and its chats that stand on an approval or an answer.
	Waiting []OrcaBotWaiting `json:"waiting,omitempty"`
}

// OrcaBotWaitingMax bounds OrcaBot.Waiting. NeedsYou counts the items it leaves out too.
const OrcaBotWaitingMax = 20

// OrcaBotWaiting is one thing that waits on a bot's owner. ID tells it from the others, the same while it waits.
// SessionID is the Persona session whose chat has its card: the chat it was raised in, also while that one is closed, or
// the bot's open Home Chat when no list has it; empty when that has none either. ChatTitle is what the chat it was raised
// in is called and Ask the question, cut short, with its Markdown; both are empty when there is none. Closed: the
// session is of a chat Orca has closed. OnlyInOrca: only Orca's own apps take the answer.
type OrcaBotWaiting struct {
	ID           OrcaRef           `json:"id"`
	SessionID    wireids.SessionID `json:"session_id,omitempty"`
	ChatTitle    string            `json:"chat_title,omitempty"`
	Ask          string            `json:"ask,omitempty"`
	Closed       bool              `json:"closed,omitempty"`
	OnlyInOrca   bool              `json:"only_in_orca,omitempty"`
	LastActiveMs int64             `json:"last_active_ms,omitempty"`
	// RaisedIn is the Persona session of the chat it was raised in, whose title ChatTitle is, and RaisedFolder where that chat
	// runs. Each is left out while the computer does not know it, and both by an older node (Origin).
	RaisedIn     wireids.SessionID `json:"raised_in,omitempty"`
	RaisedFolder string            `json:"raised_folder,omitempty"`
}

// Origin is the chat w was raised in, by its Persona session and its folder, each "" while not known. home is the session of
// the bot's open Home Chat: a card goes there when no list has the chat it is from, so an older node's word that it is there
// does not say where it is from.
func (w OrcaBotWaiting) Origin(home wireids.SessionID) (session wireids.SessionID, folder string) {
	if w.RaisedIn != "" || w.RaisedFolder != "" || w.SessionID == home {
		return w.RaisedIn, w.RaisedFolder
	}
	return w.SessionID, ""
}

// OrcaBotChats is what agentbot.chats answers: all of one bot's chats, its open Home Chat first, then by their last
// activity. CanCreate says that this Orca starts a new chat of a bot (agentbot.chat.start).
type OrcaBotChats struct {
	BotID     OrcaRef       `json:"bot_id"`
	CanCreate bool          `json:"can_create,omitempty"`
	Chats     []OrcaBotChat `json:"chats"`
}

// OrcaBotChat is one chat of a bot. SessionID is the Persona session the computer lists it under, empty while no list
// has it. Home marks the bot's open Home Chat, Automatic a run the bot started by itself (Orca lists those apart, so
// ChatID is then its Persona session's), Closed one Orca has closed. CanOpen: agentbot.chat.open lists it. Empty:
// nobody has written in it yet.
type OrcaBotChat struct {
	ChatID       OrcaRef           `json:"chat_id"`
	SessionID    wireids.SessionID `json:"session_id,omitempty"`
	Title        string            `json:"title,omitempty"`
	Home         bool              `json:"home,omitempty"`
	Automatic    bool              `json:"automatic,omitempty"`
	Closed       bool              `json:"closed,omitempty"`
	CanOpen      bool              `json:"can_open,omitempty"`
	Empty        bool              `json:"empty,omitempty"`
	LastActiveMs int64             `json:"last_active_ms,omitempty"`
}

// OrcaBotChatRequest is what agentbot.chats (BotID alone), agentbot.chat.open (ChatID) and agentbot.chat.start take. A
// start is one operation (OperationID) however often it is asked for: Orca keeps no such id for a bot's owner, so Retry
// says that an earlier ask may have reached it, and Known are the chats the bot had before the first one.
type OrcaBotChatRequest struct {
	BotID       OrcaRef    `json:"bot_id"`
	ChatID      OrcaRef    `json:"chat_id,omitempty"`
	OperationID ClientOpID `json:"operation_id,omitempty"`
	Known       []OrcaRef  `json:"known,omitempty"`
	Retry       bool       `json:"retry,omitempty"`
}

// OrcaBotChatOpened is the chat an open or a start has led to, and the Persona session it is listed under.
type OrcaBotChatOpened struct {
	ChatID    OrcaRef           `json:"chat_id"`
	SessionID wireids.SessionID `json:"session_id"`
}

// EventOrcaBotsChanged (node → manager, no params) says that what the computer's agentbot.roster answers changed, so
// the manager reads it now instead of at its next look. An older manager and hub ignore it.
const EventOrcaBotsChanged = "agentbot.changed"

// OrcaBotState is what a bot's chats are doing on its computer (OrcaBot.State): a closed set, with OrcaBotStateUnknown
// ("", omitted on the wire) when none of them is listed or an older node omits it. A value this build does not know
// (from a newer node) decodes as OrcaBotStateUnknown.
type OrcaBotState string

// The four values OrcaBot.State carries on the wire: nothing known, idle, working or blocked.
const (
	OrcaBotStateUnknown OrcaBotState = ""
	OrcaBotStateIdle    OrcaBotState = "idle"
	OrcaBotStateWorking OrcaBotState = "working"
	OrcaBotStateBlocked OrcaBotState = "blocked"
)

// Valid reports whether s is one of the four OrcaBotState values (OrcaBotStateUnknown included).
func (s OrcaBotState) Valid() bool {
	switch s {
	case OrcaBotStateUnknown, OrcaBotStateIdle, OrcaBotStateWorking, OrcaBotStateBlocked:
		return true
	}
	return false
}

// UnmarshalJSON decodes a wire state, collapsing any value this build does not know to OrcaBotStateUnknown.
func (s *OrcaBotState) UnmarshalJSON(b []byte) error {
	var raw string
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	if v := OrcaBotState(raw); v.Valid() {
		*s = v
	} else {
		*s = OrcaBotStateUnknown
	}
	return nil
}

// BotStatus is what a bot is doing, as its Agents → Bots row says it: a closed set the manager decides, never a client.
type BotStatus string

// The bots' statuses, the first that holds: its computer or its Orca cannot be reached, or it has no chat open; it waits
// on the owner; one of its chats works; it is paused; none of these.
const (
	BotUnavailable BotStatus = "unavailable"
	BotNeedsYou    BotStatus = "needs_you"
	BotWorking     BotStatus = "working"
	BotPaused      BotStatus = "paused"
	BotIdle        BotStatus = "idle"
)

// SessionBot is the `bot` of a personal Agent's row whose source is an Orca bot (docs/protocol/protocol.md "Personal
// Agent source status"), in that API's camelCase. SessionID is the Persona session of its open Home Chat on MachineID,
// which a client opens as any Agent's; left out while no list has it. Purpose and Ask are one plain line each. BotID is
// the id its chats' sessions on MachineID carry (Session.bot.id). ChatsAvailable: the bot's chats can be read (`GET
// …/chats`). Waiting is what waits on the owner and where, newest activity first.
type SessionBot struct {
	BotID       OrcaRef           `json:"botId,omitempty"`
	MachineID   wireids.MachineID `json:"machineId"`
	MachineName string            `json:"machineName,omitempty"`
	SessionID   wireids.SessionID `json:"sessionId,omitempty"`
	Agent       string            `json:"agent"`
	AgentLabel  string            `json:"agentLabel,omitempty"`
	Purpose     string            `json:"purpose,omitempty"`
	Status      BotStatus         `json:"status"`
	NeedsYou    int               `json:"needsYou"`
	OpenItems   int               `json:"openItems"`
	Ask         string            `json:"ask,omitempty"`

	ChatsAvailable bool                `json:"chatsAvailable,omitempty"`
	Waiting        []SessionBotWaiting `json:"waiting,omitempty"`
}

// SessionBotWaiting is one thing that waits on a bot's owner, as a client gets it (OrcaBotWaiting): a client opens
// SessionID on the bot's computer to see its card. Ask is one plain line. TerminalOnly: answered in Orca, not here.
type SessionBotWaiting struct {
	ID           OrcaRef           `json:"id"`
	SessionID    wireids.SessionID `json:"sessionId,omitempty"`
	ChatTitle    string            `json:"chatTitle,omitempty"`
	Ask          string            `json:"ask,omitempty"`
	Closed       bool              `json:"closed,omitempty"`
	TerminalOnly bool              `json:"terminalOnly,omitempty"`
}

// SessionBotChatsMax bounds SessionBotChats.Chats.
const SessionBotChatsMax = 200

// SessionBotChats answers `GET /api/v1/agents/sessions/{id}/chats`: the first SessionBotChatsMax chats of the bot BotID on
// MachineID (OrcaBotChats). CanCreate: whoever asked may start a new one there.
type SessionBotChats struct {
	MachineID wireids.MachineID `json:"machineId"`
	BotID     OrcaRef           `json:"botId"`
	CanCreate bool              `json:"canCreate"`
	Chats     []SessionBotChat  `json:"chats"`
}

// SessionBotChat is one chat of SessionBotChats (OrcaBotChat).
type SessionBotChat struct {
	ChatID       OrcaRef           `json:"chatId"`
	SessionID    wireids.SessionID `json:"sessionId,omitempty"`
	Title        string            `json:"title,omitempty"`
	Home         bool              `json:"home,omitempty"`
	Automatic    bool              `json:"automatic,omitempty"`
	Closed       bool              `json:"closed,omitempty"`
	CanOpen      bool              `json:"canOpen,omitempty"`
	LastActiveMs int64             `json:"lastActiveMs,omitempty"`
}

// SessionBotChatRequest is the body of `POST …/chats` (ClientID: a UUID, one per new chat the user asked for) and of
// `POST …/chats/open` (ChatID). MachineID and BotID name the bot the client shows: a row that is another bot's by now
// refuses it.
type SessionBotChatRequest struct {
	MachineID wireids.MachineID `json:"machineId"`
	BotID     OrcaRef           `json:"botId"`
	ClientID  ClientOpID        `json:"clientId,omitempty"`
	ChatID    OrcaRef           `json:"chatId,omitempty"`
}

// SessionBotChatReceipt answers both: the chat, and the session a client opens on MachineID.
type SessionBotChatReceipt struct {
	MachineID wireids.MachineID `json:"machineId"`
	BotID     OrcaRef           `json:"botId"`
	ChatID    OrcaRef           `json:"chatId"`
	SessionID wireids.SessionID `json:"sessionId"`
}

// OrcaBotItems is what agentbot.items answers: one bot's open items, newest activity first. Open counts all of them,
// also those the page or the statuses asked for leave out.
type OrcaBotItems struct {
	BotID OrcaRef       `json:"bot_id"`
	Name  string        `json:"name"`
	Items []OrcaBotItem `json:"items"`
	Open  int           `json:"open,omitempty"`
}

// OrcaItemStatus is an item's status in Orca's words. Waiting waits on something outside the bot and its owner;
// needs_you waits on the owner. A status this side does not know keeps its raw string and is not Valid.
type OrcaItemStatus string

// Orca's item statuses (Orca's BOT_ITEM_STATUSES).
const (
	OrcaItemPlanned  OrcaItemStatus = "planned"
	OrcaItemWorking  OrcaItemStatus = "working"
	OrcaItemWaiting  OrcaItemStatus = "waiting"
	OrcaItemNeedsYou OrcaItemStatus = "needs_you"
	OrcaItemDone     OrcaItemStatus = "done"
	OrcaItemCanceled OrcaItemStatus = "canceled"
)

// Valid reports whether s is one of Orca's item statuses.
func (s OrcaItemStatus) Valid() bool {
	switch s {
	case OrcaItemPlanned, OrcaItemWorking, OrcaItemWaiting, OrcaItemNeedsYou, OrcaItemDone, OrcaItemCanceled:
		return true
	}
	return false
}

// OrcaBotItem is one item: what the bot keeps track of for its owner. ChatSessionID is the Orca session of the chat it
// was raised in. Question is the bot's open question to the owner, set while the item needs them.
type OrcaBotItem struct {
	ItemID        OrcaRef           `json:"item_id"`
	Number        int               `json:"number,omitempty"`
	Title         string            `json:"title"`
	DoneMeans     string            `json:"done_means,omitempty"`
	Status        OrcaItemStatus    `json:"status"`
	ChatSessionID OrcaRef           `json:"chat_session_id,omitempty"`
	ChatTitle     string            `json:"chat_title,omitempty"`
	LastActiveMs  int64             `json:"last_active_ms,omitempty"`
	Question      *OrcaItemQuestion `json:"question,omitempty"`
	// SnoozedUntilMs is until when its owner put it off; 0 when they did not.
	SnoozedUntilMs int64 `json:"snoozed_until_ms,omitempty"`
}

// OrcaItemQuestion is a bot's question on an item: its event (EventID, what an answer names), a one-line Gist, the
// whole Text (Markdown) and the decisions it offers quick replies for. An answer to a single decision is the reply's
// label; with several, one line per decision, "<question line> → <label>" (Orca's own format).
type OrcaItemQuestion struct {
	EventID   OrcaRef            `json:"event_id"`
	Gist      string             `json:"gist,omitempty"`
	Text      string             `json:"text,omitempty"`
	Decisions []OrcaItemDecision `json:"decisions,omitempty"`
}

// OrcaItemDecision is one question of an ask with its quick replies; Multi when several may be picked.
type OrcaItemDecision struct {
	Question string          `json:"question"`
	Multi    bool            `json:"multi,omitempty"`
	Replies  []OrcaItemReply `json:"replies"`
}

// OrcaItemReply is one quick reply: its label (what answering with it posts), what it means, and whether the bot
// recommends it.
type OrcaItemReply struct {
	Label       string `json:"label"`
	Detail      string `json:"detail,omitempty"`
	Recommended bool   `json:"recommended,omitempty"`
}
