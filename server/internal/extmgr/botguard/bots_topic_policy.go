package botguard

import (
	"encoding/json"
	"strings"

	"github.com/nwverse/persona/server/internal/botcard"
)

// ParseTopicsCommand reads the hub's topic commands after stripping leading mentions.
func ParseTopicsCommand(text string, mentions []botcard.Mention) (cmd, arg string, ok bool) {
	t := strings.TrimSpace(text)
	for stripped := true; stripped; {
		stripped = false
		for _, m := range mentions {
			for _, tok := range []string{m.Key, "@" + m.Name} {
				if tok != "" && tok != "@" && strings.HasPrefix(t, tok) {
					t, stripped = strings.TrimSpace(strings.TrimPrefix(t, tok)), true
				}
			}
		}
	}
	if after, found := strings.CutPrefix(t, "／"); found { // i18n-ignore: the full-width slash
		t = "/" + after
	}
	word, ok := strings.CutPrefix(t, "/")
	if !ok {
		return "", "", false
	}
	fields := strings.Fields(word)
	if len(fields) == 0 || len(fields) > 3 {
		return "", "", false
	}
	switch strings.ToLower(fields[0]) {
	case "topics", "话题群": // i18n-ignore: the command's own name
	default:
		return "", "", false
	}
	if len(fields) == 3 {
		switch strings.ToLower(fields[1]) {
		case "space", "空间": // i18n-ignore: the command's own words
			val := strings.TrimSpace(fields[2])
			switch strings.ToLower(val) {
			case "off", "none", "clear", "关", "关闭", "无": // i18n-ignore: the command's own words
				return "space", "", true
			}
			return "space", val, true
		}
		return "", "", false
	}
	switch a := strings.ToLower(strings.Join(fields[1:], "")); a {
	case "", "on", "开": // i18n-ignore: the command's own word
		return "on", "", true
	case "off", "关", "关闭": // i18n-ignore: the command's own words
		return "off", "", true
	case "home", "主群": // i18n-ignore: the command's own words
		return "home", "", true
	}
	return "", "", false
}

// TopicAnswerOnlyCandidate reports whether an unmentioned owner message in a require_owner_mention group may be
// forwarded solely to settle a waiting single-question card in its topic: it must be a plain text or rich-text reply
// inside an existing topic (not a top-level message or new topic root), non-forward, without attachments, without
// mentions of others, and not a slash command.
func TopicAnswerOnlyCandidate(ev botcard.MessageEvent) bool {
	msg := ev.Message
	if msg.ThreadID == "" {
		return false
	}
	hasReplyAnchor := (msg.RootID != "" && msg.RootID != msg.MessageID) || (msg.ParentID != "" && msg.ParentID != msg.MessageID)
	if !hasReplyAnchor {
		return false
	}
	if msg.MessageType != "text" && msg.MessageType != "post" {
		return false
	}
	if len(msg.Mentions) > 0 {
		return false
	}
	if msg.MessageType == "post" && postHasDisallowedAnswerTag(msg.Content) {
		return false
	}
	content := botcard.ParseContent(msg.MessageType, msg.Content, msg.Mentions)
	if content.Forward || len(content.Media) > 0 {
		return false
	}
	text := strings.TrimSpace(content.Text)
	if text == "" {
		return false
	}
	if strings.HasPrefix(text, "/") || strings.HasPrefix(text, "／") { // i18n-ignore: command slash
		return false
	}
	return true
}

// postHasDisallowedAnswerTag checks whether a rich-text post contains @-mentions or embedded attachments even when
// structured mentions are absent or keys are empty.
func postHasDisallowedAnswerTag(raw string) bool {
	type node struct {
		Tag      string `json:"tag"`
		Elements []node `json:"elements"`
	}
	type body struct {
		Content [][]node `json:"content"`
	}
	var walk func([]node) bool
	walk = func(nodes []node) bool {
		for _, n := range nodes {
			switch n.Tag {
			case "at", "img", "media", "file":
				return true
			}
			if walk(n.Elements) {
				return true
			}
		}
		return false
	}
	check := func(b body) bool {
		for _, para := range b.Content {
			if walk(para) {
				return true
			}
		}
		return false
	}
	var flat body
	if json.Unmarshal([]byte(raw), &flat) == nil && flat.Content != nil {
		return check(flat)
	}
	var byLang map[string]body
	if json.Unmarshal([]byte(raw), &byLang) == nil {
		for _, b := range byLang {
			if check(b) {
				return true
			}
		}
	}
	return false
}
