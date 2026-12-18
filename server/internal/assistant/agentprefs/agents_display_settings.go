package agentprefs

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/nwverse/persona/server/internal/apierr"
	"github.com/nwverse/persona/server/internal/assistant/agentlistview/agentlistviewadapt"
	"github.com/nwverse/persona/server/internal/assistant/botmuxowner"
	"github.com/nwverse/persona/server/internal/assistant/platform"
	"github.com/nwverse/persona/server/internal/assistant/reqbody"
	"github.com/nwverse/persona/server/internal/assistant/requestrole"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
)

// The default manager keeps the paired hub's display preference, like navigation and
// triage. This never changes the devices' per-machine inventory or seeBotmux.
const agentsShowBotmuxKey = "agents.show_botmux"
const agentsUseHerdrTabNameKey = "agents.use_herdr_tab_name"
const agentsSortByActivityKey = "agents.sort_by_activity"
const agentsShowFilterKey = "agents.show_filter"

// Opt-in retention for read Unread / Just finished rows across Web page navigations (#19618): off by default.
const agentsKeepSeenUnreadKey = "agents.keep_seen_unread"

// The Agents list's grouping and sort (#18750): one choice every client follows, the words agentlistviewadapt knows.
const agentsGroupingKey = "agents.grouping"
const agentsSortKey = "agents.sort"

// The Agents list's row style (#18851), the same words as the iPhone's.
const agentsRowStyleKey = "agents.row_style"

// Quiet mode for Agent-introduced sessions in Unread (#19545): off by default until the user opts in.
const agentsHideAgentIntroducedUnreadKey = "agents.hide_agent_introduced_unread"

// A separate list-only preference. Turning it off restores the previous broad choice.
const agentsHideBackgroundUnreadKey = "agents.hide_background_unread"

// LoadBackgroundUnread warms the local choice before the first fleet publication.
// A secondary manager's own store must not displace the shared choice on reconnect.
func (c *Component) LoadBackgroundUnread(ctx context.Context) {
	if st := c.host.Store(); st != nil {
		c.backgroundMu.Lock()
		defer c.backgroundMu.Unlock()
		var on bool
		if _, err := st.Setting(ctx, agentsHideBackgroundUnreadKey, &on); err == nil {
			c.backgroundUnread.Store(on)
		}
	}
}

// HideBackgroundUnread reads no store and never issues an RPC under the list publisher's lock.
func (c *Component) HideBackgroundUnread() bool {
	if shared := c.sharedBackground.Load(); shared != nil {
		return *shared
	}
	return c.backgroundUnread.Load()
}

// The hub returns an empty object to the owner and the owner's settings to
// other managers. A failed read keeps the previous choice. Never mirror it to disk.
func (c *Component) applySharedBackground(on *bool) {
	c.backgroundMu.Lock()
	before := c.HideBackgroundUnread()
	c.sharedBackground.Store(on)
	changed := before != c.HideBackgroundUnread()
	c.backgroundMu.Unlock()
	if changed {
		c.host.UnreadChanged(true)
	}
}

func (c *Component) saveBackgroundUnread(ctx context.Context, st platform.Store, on bool) error {
	c.backgroundMu.Lock()
	err := st.PutSetting(ctx, agentsHideBackgroundUnreadKey, on)
	changed := err == nil && c.backgroundUnread.Swap(on) != on && c.sharedBackground.Load() == nil
	c.backgroundMu.Unlock()
	if changed {
		c.host.UnreadChanged(true)
	}
	return err
}

// ReadDisplay returns this store's display settings. A shared quiet choice
// remains authoritative on a secondary manager. It fails without a store.
func (c *Component) ReadDisplay(ctx context.Context) (assistantwire.AgentsDisplay, error) {
	agents := c.host.Hello(ctx).Agents
	out := assistantwire.AgentsDisplay{ShowBotmux: true, SortByActivity: agents.SortByActivity != nil && *agents.SortByActivity,
		ShowFilter: agents.ShowFilter != nil && *agents.ShowFilter}
	st := c.host.Store()
	if st == nil {
		return out, errors.New("Agents display settings need a database")
	}
	var err error
	out.Configured, err = st.Setting(ctx, agentsShowBotmuxKey, &out.ShowBotmux)
	if err == nil {
		_, err = st.Setting(ctx, agentsUseHerdrTabNameKey, &out.UseHerdrTabName)
	}
	activitySaved := false
	if err == nil {
		activitySaved, err = st.Setting(ctx, agentsSortByActivityKey, &out.SortByActivity)
	}
	if err == nil {
		_, err = st.Setting(ctx, agentsShowFilterKey, &out.ShowFilter)
	}
	if err == nil {
		_, err = st.Setting(ctx, agentsKeepSeenUnreadKey, &out.KeepSeenUnread)
	}
	if err == nil {
		out.BotmuxOwnerUnionID, err = c.host.BotmuxOwner().Read(ctx)
	}
	if err == nil {
		_, err = st.Setting(ctx, agentsHideAgentIntroducedUnreadKey, &out.HideAgentIntroducedUnread)
	}
	if err == nil {
		_, err = st.Setting(ctx, agentsHideBackgroundUnreadKey, &out.HideBackgroundUnread)
	}
	if err == nil {
		c.setHideAgentIntroducedUnreadCached(out.HideAgentIntroducedUnread)
		err = readAgentsListView(ctx, st, &out, activitySaved || agents.SortByActivity != nil)
	}
	return out, err
}

// readAgentsListView fills out's Grouping and Sort from what was saved (#18750). A saved word this version does not know
// (written by a newer one) reads as unset. Without a saved sort, a saved or configured sort_by_activity (`activityKnown`)
// stands for one.
func readAgentsListView(ctx context.Context, st interface {
	Setting(context.Context, string, any) (bool, error)
}, out *assistantwire.AgentsDisplay, activityKnown bool) error {
	var grouping assistantwire.AgentsGrouping
	found, err := st.Setting(ctx, agentsGroupingKey, &grouping)
	if err != nil {
		return err
	}
	if found {
		out.Grouping, _ = agentlistviewadapt.Grouping(grouping)
	}
	var sort assistantwire.AgentsSort
	if found, err = st.Setting(ctx, agentsSortKey, &sort); err != nil {
		return err
	}
	if order, bad := agentlistviewadapt.Order(sort); found && bad == nil {
		out.Sort, out.SortByActivity = order.Sort, order.SortByActivity
	} else if activityKnown {
		out.Sort = agentlistviewadapt.OrderOfActivity(out.SortByActivity).Sort
	}
	var style assistantwire.AgentsRowStyle
	if found, err = st.Setting(ctx, agentsRowStyleKey, &style); err != nil {
		return err
	}
	if found {
		out.RowStyle, _ = agentlistviewadapt.RowStyle(style)
	}
	return nil
}

// UseHerdrTabName says whether Agent rows take the herdr tab's name: the default manager's choice while the assistant
// runs a fleet and the hub answers within 2 s, else the one in this manager's store; off when neither has one.
func (c *Component) UseHerdrTabName(ctx context.Context) bool {
	if c.host.FleetOn() {
		// An Agent's manager may differ from the one that stores this hub-wide choice.
		var shared struct {
			UseHerdrTabName *bool `json:"use_herdr_tab_name"`
		}
		readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		err := c.host.AppCall(readCtx, assistantwire.AppSettings, assistantwire.AgentsDisplayGet, nil, &shared)
		cancel()
		if err == nil && shared.UseHerdrTabName != nil {
			return *shared.UseHerdrTabName
		}
	}
	var on bool
	if st := c.host.Store(); st != nil {
		_, err := st.Setting(ctx, agentsUseHerdrTabNameKey, &on)
		return err == nil && on
	}
	return false
}

// Routes serves GET and PUT /api/v1/agents/display-settings; only a full device may PUT.
func (c *Component) Routes() {
	c.host.Handle("GET /api/v1/agents/display-settings", func(w http.ResponseWriter, r *http.Request) {
		out, err := c.ReadDisplay(r.Context())
		if err != nil {
			apierr.Write(w, http.StatusServiceUnavailable, err)
			return
		}
		apierr.WriteJSON(w, out)
	})
	c.host.Handle("PUT /api/v1/agents/display-settings", func(w http.ResponseWriter, r *http.Request) {
		if !requestrole.Full(r) {
			apierr.Write(w, http.StatusForbidden, errors.New("only full access may change Agents display settings"))
			return
		}
		var in struct {
			ShowBotmux                *bool `json:"show_botmux"`
			UseHerdrTabName           *bool `json:"use_herdr_tab_name"`
			SortByActivity            *bool `json:"sort_by_activity"`
			ShowFilter                *bool `json:"show_filter"`
			KeepSeenUnread            *bool `json:"keep_seen_unread"`
			HideBackgroundUnread      *bool `json:"hide_background_unread"`
			HideAgentIntroducedUnread *bool `json:"hide_agent_introduced_unread"`
			// BotmuxOwnerUnionID: a union_id (on_…, trimmed) or "" to clear it.
			BotmuxOwnerUnionID *string `json:"botmux_owner_union_id"`
			// Grouping and Sort: one of the words agentlistviewadapt knows (#18750); any other is a 400.
			Grouping    *assistantwire.AgentsGrouping `json:"grouping"`
			Sort        *assistantwire.AgentsSort     `json:"sort"`
			RowStyle    *assistantwire.AgentsRowStyle `json:"row_style"`
			OnlyIfUnset bool                          `json:"only_if_unset"`
		}
		err := reqbody.Decode(w, r, &in, 1<<16)
		sent := 0
		for _, p := range []*bool{in.ShowBotmux, in.UseHerdrTabName, in.SortByActivity, in.ShowFilter, in.KeepSeenUnread, in.HideAgentIntroducedUnread, in.HideBackgroundUnread} {
			if p != nil {
				sent++
			}
		}
		for _, set := range []bool{in.BotmuxOwnerUnionID != nil, in.Grouping != nil, in.Sort != nil, in.RowStyle != nil} {
			if set {
				sent++
			}
		}
		if err != nil || sent != 1 || in.OnlyIfUnset && in.ShowBotmux == nil {
			reqbody.WriteErr(w, err, errors.New("send one of show_botmux, use_herdr_tab_name, sort_by_activity, show_filter, keep_seen_unread, hide_agent_introduced_unread, hide_background_unread, botmux_owner_union_id, grouping, sort or row_style, with only_if_unset allowed for show_botmux"))
			return
		}
		var grouping assistantwire.AgentsGrouping
		if in.Grouping != nil {
			if grouping, err = agentlistviewadapt.Grouping(*in.Grouping); err != nil {
				apierr.Write(w, http.StatusBadRequest, err)
				return
			}
		}
		var style assistantwire.AgentsRowStyle
		if in.RowStyle != nil {
			if style, err = agentlistviewadapt.RowStyle(*in.RowStyle); err != nil {
				apierr.Write(w, http.StatusBadRequest, err)
				return
			}
		}
		// a sort and the older switch are saved together, the sort first: GET reads a saved sort before the switch
		var order assistantwire.AgentsOrder
		if in.Sort != nil {
			if order, err = agentlistviewadapt.Order(*in.Sort); err != nil {
				apierr.Write(w, http.StatusBadRequest, err)
				return
			}
		} else if in.SortByActivity != nil {
			order = agentlistviewadapt.OrderOfActivity(*in.SortByActivity)
		}
		var owner proto.BotmuxOwnerUnionID
		if in.BotmuxOwnerUnionID != nil {
			var ok bool
			if owner, ok = proto.ParseBotmuxOwnerUnionID(*in.BotmuxOwnerUnionID); !ok {
				apierr.Write(w, http.StatusBadRequest, botmuxowner.ErrUnionID)
				return
			}
		}
		st := c.host.Store()
		if st == nil {
			apierr.Write(w, http.StatusServiceUnavailable, errors.New("Agents display settings need a database"))
			return
		}
		if in.OnlyIfUnset {
			ifUnset, ok := st.(interface {
				PutSettingIfUnset(context.Context, string, any) error
			})
			if !ok {
				apierr.Write(w, http.StatusServiceUnavailable, errors.New("atomic settings migration unavailable"))
				return
			}
			err = ifUnset.PutSettingIfUnset(r.Context(), agentsShowBotmuxKey, *in.ShowBotmux)
		} else if in.ShowBotmux != nil {
			err = st.PutSetting(r.Context(), agentsShowBotmuxKey, *in.ShowBotmux)
		} else if in.UseHerdrTabName != nil {
			err = st.PutSetting(r.Context(), agentsUseHerdrTabNameKey, *in.UseHerdrTabName)
		} else if in.SortByActivity != nil || in.Sort != nil {
			if err = st.PutSetting(r.Context(), agentsSortKey, order.Sort); err == nil {
				err = st.PutSetting(r.Context(), agentsSortByActivityKey, order.SortByActivity)
			}
		} else if in.Grouping != nil {
			err = st.PutSetting(r.Context(), agentsGroupingKey, grouping)
		} else if in.RowStyle != nil {
			err = st.PutSetting(r.Context(), agentsRowStyleKey, style)
		} else if in.BotmuxOwnerUnionID != nil {
			err = c.host.BotmuxOwner().Save(r.Context(), owner)
		} else if in.KeepSeenUnread != nil {
			err = st.PutSetting(r.Context(), agentsKeepSeenUnreadKey, *in.KeepSeenUnread)
		} else if in.HideBackgroundUnread != nil {
			err = c.saveBackgroundUnread(r.Context(), st, *in.HideBackgroundUnread)
		} else if in.HideAgentIntroducedUnread != nil {
			err = st.PutSetting(r.Context(), agentsHideAgentIntroducedUnreadKey, *in.HideAgentIntroducedUnread)
		} else {
			err = st.PutSetting(r.Context(), agentsShowFilterKey, *in.ShowFilter)
		}
		if err != nil {
			apierr.Write(w, http.StatusServiceUnavailable, err)
			return
		}
		if in.BotmuxOwnerUnionID != nil {
			c.host.BotmuxOwner().SyncToNodes(r.Context())
		}
		if in.HideAgentIntroducedUnread != nil {
			c.setHideAgentIntroducedUnreadCached(*in.HideAgentIntroducedUnread)
			c.host.UnreadChanged(false)
		}
		out, err := c.ReadDisplay(r.Context())
		if err != nil {
			apierr.Write(w, http.StatusServiceUnavailable, err)
			return
		}
		apierr.WriteJSON(w, out)
	})
}

const hideAgentIntroSharedTTL = 30 * time.Second

func (c *Component) updateHideAgentIntro(cur uint64, force, on bool) bool {
	code := uint64(1)
	if on {
		code = 2
	}
	for {
		if force {
			cur = c.hideAgentIntro.Load()
		}
		if c.hideAgentIntro.CompareAndSwap(cur, ((cur>>2)+1)<<2|code) {
			// A local display read is not a refresh from the default manager.
			if !force {
				c.hideAgentIntroAt.Store(time.Now().UnixNano())
			}
			return on
		}
		if !force {
			return on
		}
	}
}

// A local read (including Highlights) can update the owner's cache. A
// secondary manager already using the shared display settings must keep
// the hub value paired with its refresh time, even if its store differs.
func (c *Component) setHideAgentIntroducedUnreadCached(on bool) {
	c.backgroundMu.Lock()
	defer c.backgroundMu.Unlock()
	if c.sharedBackground.Load() == nil {
		c.updateHideAgentIntro(0, true, on)
	}
}

// HideAgentIntroducedUnread reports whether quiet mode for Agent-introduced Unread is enabled (#19545).
func (c *Component) HideAgentIntroducedUnread(ctx context.Context) bool {
	cur := c.hideAgentIntro.Load()
	if state := cur & 3; state != 0 && (!c.host.FleetOn() || time.Since(time.Unix(0, c.hideAgentIntroAt.Load())) < hideAgentIntroSharedTTL) {
		return state == 2
	}
	if c.host.FleetOn() {
		var shared struct {
			HideBackgroundUnread      bool  `json:"hide_background_unread"`
			HideAgentIntroducedUnread *bool `json:"hide_agent_introduced_unread"`
		}
		readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		err := c.host.AppCall(readCtx, assistantwire.AppSettings, assistantwire.AgentsDisplayGet, nil, &shared)
		cancel()
		if err == nil {
			if shared.HideAgentIntroducedUnread != nil {
				c.applySharedBackground(&shared.HideBackgroundUnread)
				return c.updateHideAgentIntro(cur, false, *shared.HideAgentIntroducedUnread)
			}
			c.applySharedBackground(nil)
		}
	}
	if st := c.host.Store(); st != nil {
		var on bool
		if _, err := st.Setting(ctx, agentsHideAgentIntroducedUnreadKey, &on); err == nil {
			return c.updateHideAgentIntro(cur, false, on)
		}
	}
	return cur&3 == 2
}
