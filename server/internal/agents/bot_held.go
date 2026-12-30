package agents

import (
	"maps"
	"slices"
	"sync"

	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/wireids"
)

// HeldBots keeps the bots as their computers' rosters last had them, for the manager's sources to make their rows from
// (BotLookup): a list asks no computer. The zero value keeps none.
type HeldBots struct {
	mu    sync.Mutex
	bots  map[heldBotRef]heldBot
	keeps KeepsChatTitle // nil: every title is kept back
}

// KeepsChatTitle is the title policy, the one that decides about the title of a card (#50636): whether the title of the chat
// that is session on machine is kept back from what is said of it, or it cannot be told. folder is where that chat runs, for
// one no list has. Either is empty while it is not known; with neither known it cannot be told.
type KeepsChatTitle func(machine, session, folder string) bool

// UseTitles has the rows made from now on ask keeps, and answers how the sources look the rows up.
func (h *HeldBots) UseTitles(keeps KeepsChatTitle) BotLookup {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.keeps = keeps
	return h.Row
}

// heldBotRef is one bot on one computer.
type heldBotRef struct {
	machine string
	bot     proto.OrcaRef
}

// heldBot is a bot as last read and what its row says of it. away: at the last look its computer was offline, its Orca
// did not run, or Orca no longer had it. chats: its node lists, opens and starts its chats (proto.OrcaBotRoster.Chats).
// sources are the names of its sources, on the computer called machineName.
type heldBot struct {
	bot         proto.OrcaBot
	away, chats bool
	machineName string
	sources     []string
	row         BotRow
}

// Hold keeps roster as machine's last read and answers the sources whose rows changed. sources are the names of those of
// each of machine's bots; a bot without any is not kept. complete: the roster is all that can be reached there now, so
// any other bot kept of it is away, and what it says of the chats holds for all of them.
func (h *HeldBots) Hold(machine, machineName string, roster proto.OrcaBotRoster, complete bool, sources map[proto.OrcaRef][]string) (changed []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.bots == nil {
		h.bots = map[heldBotRef]heldBot{}
	}
	for bot, names := range sources {
		ref := heldBotRef{machine, bot}
		old, known := h.bots[ref]
		now := old
		if i := slices.IndexFunc(roster.Bots, func(b proto.OrcaBot) bool { return b.BotID == bot }); i >= 0 {
			now = heldBot{bot: roster.Bots[i], chats: roster.Chats || !complete && old.chats}
		} else if !known {
			continue // registered by hand and never read: its source asks the computer, as before
		} else if complete {
			now.away = true
		}
		now.machineName, now.sources = machineName, names
		now.row = h.rowOf(machine, now)
		if h.bots[ref] = now; !known || !now.row.Same(old.row) {
			changed = append(changed, names...) // one found just now has no source yet: adding it tells the apps
		}
	}
	maps.DeleteFunc(h.bots, func(ref heldBotRef, _ heldBot) bool { return ref.machine == machine && sources[ref.bot] == nil })
	slices.Sort(changed)
	return changed
}

// rowOf is the row of held on machine, with the titles of the chats that the title policy lets it have: asked of the chat a
// title is of, which is not always the one that has the card.
func (h *HeldBots) rowOf(machine string, held heldBot) BotRow {
	row := RowOfBot(wireids.MachineID(machine), held.machineName, held.bot, !held.away).WithChats(held.chats && !held.away)
	for i, w := range held.bot.Waiting { // the row has one for each, its own
		session, folder := w.Origin(held.bot.SessionID)
		if h.keeps == nil || h.keeps(machine, session.String(), folder) {
			row.bot.Waiting[i].ChatTitle = ""
		}
	}
	return row
}

// Retitle asks the title policy again for the bots kept of machine, whose computer is not asked, and answers the sources
// whose rows changed.
func (h *HeldBots) Retitle(machine string) (changed []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ref, held := range h.bots {
		if ref.machine != machine {
			continue
		}
		if row := h.rowOf(machine, held); !row.Same(held.row) {
			held.row = row
			h.bots[ref] = held
			changed = append(changed, held.sources...)
		}
	}
	slices.Sort(changed)
	return changed
}

// Keep forgets the bots of every computer but those keep says.
func (h *HeldBots) Keep(keep func(machine string) bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	maps.DeleteFunc(h.bots, func(ref heldBotRef, _ heldBot) bool { return !keep(ref.machine) })
}

// Row is the row of a bot as last read (BotLookup).
func (h *HeldBots) Row(machineID, botID string) (BotRow, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	held, ok := h.bots[heldBotRef{machineID, proto.OrcaRef(botID)}]
	return held.row, ok
}

// Len is how many bots are kept.
func (h *HeldBots) Len() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.bots)
}
