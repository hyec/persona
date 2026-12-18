package assistantwire

import "github.com/nwverse/persona/server/internal/proto"

// AgentsGrouping is how the Agents list groups its Agents, the word GET / PUT /api/v1/agents/display-settings carries
// (#18750): repo, space, todo, state, machine, app, recent or direction; "" while nobody chose one.
type AgentsGrouping string

// AgentsSort is how the Agents list orders its Agents (#18750): priority, updated or structural; "" while nobody chose
// one.
type AgentsSort string

// AgentsOrder is a sort with what the older sort_by_activity switch reads for it: display-settings saves and answers
// both, so a client that knows only the switch and one that knows the sort agree.
type AgentsOrder struct {
	Sort           AgentsSort `json:"sort"`
	SortByActivity bool       `json:"sort_by_activity"`
}

// AgentsRowStyle is how the Agents list draws a row (#18851): avatar, compact, cards or list (the iPhone's words); ""
// while nobody chose one.
type AgentsRowStyle string

// AgentsDisplay is the answer of GET / PUT /api/v1/agents/display-settings (internal/assistant/agentprefs).
// SortByActivity and ShowFilter are the effective values: the saved choice, else manager.json's
// agents.sort_by_activity / agents.show_filter, else off. BotmuxOwnerUnionID is the BotMux Owner Union ID, "" for none
// (internal/assistant/botmuxowner); always sent, so a client knows this manager takes it. Grouping and Sort are the
// Agents list's (#18750), "" while nobody chose one; a saved Sort also decides SortByActivity (on for updated only),
// and without one Sort follows a saved or configured SortByActivity (updated on, the default priority off, #21940).
type AgentsDisplay struct {
	ShowBotmux         bool                     `json:"show_botmux"`
	Configured         bool                     `json:"configured"`
	UseHerdrTabName    bool                     `json:"use_herdr_tab_name"`
	SortByActivity     bool                     `json:"sort_by_activity"`
	ShowFilter         bool                     `json:"show_filter"`
	KeepSeenUnread     bool                     `json:"keep_seen_unread"`
	BotmuxOwnerUnionID proto.BotmuxOwnerUnionID `json:"botmux_owner_union_id"`
	Grouping           AgentsGrouping           `json:"grouping"`
	Sort               AgentsSort               `json:"sort"`
	RowStyle           AgentsRowStyle           `json:"row_style"`

	HideBackgroundUnread      bool `json:"hide_background_unread"`
	HideAgentIntroducedUnread bool `json:"hide_agent_introduced_unread"`
}
