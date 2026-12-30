package feishubot

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/botcard"
)

// GroupMessagesAsUser reads one bounded window using the paired owner's own grant.
func (c *Client) GroupMessagesAsUser(ctx context.Context, token, chatID string, start, end time.Time) ([]botcard.Item, error) {
	query := url.Values{
		"container_id_type": {"chat"},
		"container_id":      {chatID},
		"user_id_type":      {"open_id"},
		"sort_type":         {"ByCreateTimeDesc"},
		"page_size":         {"50"},
		"start_time":        {strconv.FormatInt(start.Unix()-1, 10)},
		"end_time":          {strconv.FormatInt(end.Unix()+1, 10)},
	}
	var items []botcard.Item
	for range 3 {
		var out struct {
			Items     []botcard.Item `json:"items"`
			HasMore   bool           `json:"has_more"`
			PageToken string         `json:"page_token"`
		}
		if err := c.callAsUser(ctx, token, "read owner group messages", http.MethodGet,
			"/open-apis/im/v1/messages?"+query.Encode(), nil, &out); err != nil {
			return nil, err
		}
		items = append(items, out.Items...)
		if !out.HasMore {
			return normalizeGroupMessages(items, chatID), nil
		}
		if out.PageToken == "" || out.PageToken == query.Get("page_token") {
			break
		}
		query.Set("page_token", out.PageToken)
	}
	return nil, errors.New("read owner group messages: incomplete window")
}

// The list API can omit the container ID and the mention ID type, even with user_id_type=open_id.
func normalizeGroupMessages(items []botcard.Item, chatID string) []botcard.Item {
	for i := range items {
		if items[i].ChatID == "" {
			items[i].ChatID = chatID
		}
		for j := range items[i].Mentions {
			m := &items[i].Mentions[j]
			if m.IDType == "" && strings.HasPrefix(m.ID, "ou_") {
				m.IDType = "open_id"
			}
		}
	}
	return items
}
