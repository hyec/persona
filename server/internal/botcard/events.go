package botcard

import (
	"cmp"
	"encoding/json"
	"fmt"
	"github.com/nwverse/persona/server/internal/lazyre"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Envelope is an event or callback as delivered (schema 2.0).
type Envelope struct {
	Schema string `json:"schema"`
	Header struct {
		EventID    string `json:"event_id"`
		EventType  string `json:"event_type"`
		CreateTime string `json:"create_time"`
		AppID      string `json:"app_id"`
	} `json:"header"`
	Event json.RawMessage `json:"event"`
}

// Event types the hub handles.
const (
	EventMessage        = "im.message.receive_v1"
	EventCardAction     = "card.action.trigger"
	EventP2PEntered     = "im.chat.access_event.bot_p2p_chat_entered_v1"
	EventRecalled       = "im.message.recalled_v1"
	EventMeetingInvited = "vc.bot.meeting_invited_v1"
	EventMeetingEnded   = "vc.bot.meeting_ended_v1"
	// EventBotMenu is a press on the bot's menu (set up in the developer console, docs/extensions/bots.md "The menu").
	EventBotMenu = "application.bot.menu_v6"
)

// Recalled is im.message.recalled_v1: a message in a chat the bot is in was recalled (message_owner: by its sender).
type Recalled struct {
	MessageID  string `json:"message_id"`
	ChatID     string `json:"chat_id"`
	RecallType string `json:"recall_type"`
}

func ParseEnvelope(payload []byte) (*Envelope, error) {
	var e Envelope
	if err := json.Unmarshal(payload, &e); err != nil {
		return nil, err
	}
	if e.Header.EventType == "" {
		return nil, fmt.Errorf("feishubot: not a 2.0 event")
	}
	return &e, nil
}

// UserID is how Feishu names a user; the hub keys on the open id (per app).
type UserID struct {
	OpenID  string `json:"open_id"`
	UnionID string `json:"union_id"`
	UserID  string `json:"user_id"`
}

// MessageEvent is im.message.receive_v1.
type MessageEvent struct {
	Sender struct {
		SenderID   UserID `json:"sender_id"`
		SenderType string `json:"sender_type"` // user | app
	} `json:"sender"`
	Message struct {
		MessageID   string    `json:"message_id"`
		RootID      string    `json:"root_id"`
		ParentID    string    `json:"parent_id"`
		ThreadID    string    `json:"thread_id"`
		CreateTime  string    `json:"create_time"` // Unix milliseconds
		ChatID      string    `json:"chat_id"`
		ChatType    string    `json:"chat_type"` // p2p | group
		MessageType string    `json:"message_type"`
		Content     string    `json:"content"`
		Mentions    []Mention `json:"mentions"`
	} `json:"message"`
}

type Mention struct {
	Key  string `json:"key"` // @_user_1, as it stands in the text
	ID   UserID `json:"id"`
	Name string `json:"name"`
}

func (m *MessageEvent) At() time.Time { return MsTime(m.Message.CreateTime) }

// CardAction is card.action.trigger: a button pressed or a form submitted on a card the bot sent.
type CardAction struct {
	Operator struct {
		OpenID string `json:"open_id"`
	} `json:"operator"`
	Token  string `json:"token"`
	Action struct {
		Value      map[string]any `json:"value"`
		Tag        string         `json:"tag"`
		Name       string         `json:"name"`
		FormValue  map[string]any `json:"form_value"`
		InputValue string         `json:"input_value"`
		Option     string         `json:"option"`
	} `json:"action"`
	Context struct {
		MessageID string `json:"open_message_id"`
		ChatID    string `json:"open_chat_id"`
	} `json:"context"`
}

// Str is a string value of the action (its value map, then its form).
func (a *CardAction) Str(key string) string {
	if v, ok := a.Action.Value[key]; ok {
		return anyString(v)
	}
	if v, ok := a.Action.FormValue[key]; ok {
		return anyString(v)
	}
	return ""
}

// Form returns a form field: a string, or the picks of a multi-select joined with ", ".
func (a *CardAction) Form(key string) string { return anyString(a.Action.FormValue[key]) }

// AcceptInFlightKey is the dedup key for an accept/verification press: the accepted interaction id when present,
// else the card message. It lives with CardAction so the lark module's production line budget stays frozen.
func AcceptInFlightKey(a *CardAction) string {
	if a == nil {
		return ""
	}
	if id := strings.TrimSpace(a.Str("id")); id != "" {
		return "accept:id:" + id
	}
	if mid := strings.TrimSpace(a.Context.MessageID); mid != "" {
		return "accept:mid:" + mid
	}
	return ""
}

func anyString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []any:
		parts := make([]string, 0, len(x))
		for _, p := range x {
			parts = append(parts, anyString(p))
		}
		return strings.Join(parts, ", ")
	case nil:
		return ""
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	}
	return fmt.Sprint(v)
}

// CardResponse answers a card callback: a toast, and the card to show instead (raw card JSON).
type CardResponse struct {
	Toast *Toast       `json:"toast,omitempty"`
	Card  *CardPayload `json:"card,omitempty"`
}

type Toast struct {
	Type    string `json:"type"` // info | success | error | warning
	Content string `json:"content"`
}

type CardPayload struct {
	Type string `json:"type"` // raw
	Data any    `json:"data"`
}

// BotMenu is application.bot.menu_v6: who pressed which entry of the bot's menu (its event key). Who pressed it is
// event.operator.operator_id (open_id, union_id, user_id), beside operator.operator_name, as Lark documents the event
// (https://open.feishu.cn/document/client-docs/bot-v3/events/menu).
type BotMenu struct {
	Operator struct {
		OperatorID UserID `json:"operator_id"`
	} `json:"operator"`
	EventKey string `json:"event_key"`
}

// P2PEntered is the user opening the chat with the bot.
type P2PEntered struct {
	ChatID     string `json:"chat_id"`
	OperatorID UserID `json:"operator_id"`
}

// MsTime is a millisecond Unix timestamp as the open platform writes it; the zero time when it is not one.
func MsTime(s string) time.Time {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(n)
}

// --- message content ---

// Content is a message read into what Persona passes on: its text (Markdown-ish) and the media in it to download.
type Content struct {
	Text      string
	Media     []Media
	postLinks []postLink
	// post retains element boundaries and identities for command parsing.
	post *richPost
	// Forward: a merged forward; its messages are read with Client.Message.
	Forward bool
	// Sticker: a sticker carries no request; accept it silently instead of starting an Agent turn.
	Sticker bool
}

// A received post supplies a link's display text separately from its destination.
type postLink struct{ label, markdown string }

// CutPostLink recognizes a leading link rendered from a real rich-text element, including
// labels or destinations containing brackets and parentheses.
func (c Content) CutPostLink(text string) (label, rest string, found bool) {
	if !strings.HasPrefix(text, "[") {
		return "", text, false
	}
	for _, link := range c.postLinks {
		if rest, ok := strings.CutPrefix(text, link.markdown); ok {
			return link.label, rest, true
		}
	}
	return "", text, false
}

// Media is an image or file in a message.
type Media struct {
	Kind string // image | file
	Key  string
	Name string // files
}

// ParseContent reads a message's content by its type. mentions turn @_user_N back into names.
func ParseContent(msgType, content string, mentions []Mention) Content {
	var c Content
	switch msgType {
	case "text":
		var v struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal([]byte(content), &v)
		c.Text = v.Text
	case "post":
		c = parsePost(content, mentions)
	case "image":
		var v struct {
			ImageKey string `json:"image_key"`
		}
		_ = json.Unmarshal([]byte(content), &v)
		if v.ImageKey != "" {
			c.Media = append(c.Media, Media{Kind: "image", Key: v.ImageKey})
		}
	case "file", "audio", "media":
		var v struct {
			FileKey  string `json:"file_key"`
			FileName string `json:"file_name"`
		}
		_ = json.Unmarshal([]byte(content), &v)
		name := v.FileName
		if name == "" {
			name = map[string]string{"audio": "语音.opus", "media": "视频.mp4"}[msgType]
			if name == "" {
				name = "文件"
			}
		}
		if v.FileKey != "" {
			c.Media = append(c.Media, Media{Kind: "file", Key: v.FileKey, Name: name})
		}
		if msgType == "audio" {
			c.Text = "[语音消息]"
		}
	case "merge_forward":
		c.Forward = true
	case "sticker":
		c.Text = "[表情]"
		c.Sticker = true
	case "interactive":
		c.Text = cardText(content, mentions)
	case "share_chat":
		c.Text = "[分享了一个群]"
	case "share_user":
		c.Text = "[分享了一张名片]"
	case "location":
		var v struct {
			Name      string `json:"name"`
			Longitude string `json:"longitude"`
			Latitude  string `json:"latitude"`
		}
		_ = json.Unmarshal([]byte(content), &v)
		c.Text = strings.TrimSpace(fmt.Sprintf("[位置] %s %s,%s", v.Name, v.Latitude, v.Longitude))
	case "todo":
		c.Text = todoText(content, mentions)
	case "vote":
		c.Text = voteText(content)
	default:
		c.Text = "[" + msgType + " 消息]"
	}
	c.Text = strings.TrimSpace(nameMentionKeys(c.Text, mentions))
	return c
}

// BotMentionText removes only the named bot's structured AT elements, preserving other words and mentions.
func BotMentionText(msgType, content string, mentions []Mention, botOpenID string) string {
	var bot []Mention
	for _, m := range mentions {
		if m.ID.OpenID == botOpenID && botOpenID != "" {
			bot = append(bot, m)
		}
	}
	if len(bot) == 0 {
		return ""
	}
	switch msgType {
	case "text":
		var v struct {
			Text string `json:"text"`
		}
		if json.Unmarshal([]byte(content), &v) != nil {
			return ""
		}
		var b strings.Builder
		last := 0
		for _, span := range mentionKeyPattern.FindAllStringIndex(v.Text, -1) {
			token := v.Text[span[0]:span[1]]
			if slices.ContainsFunc(bot, func(m Mention) bool { return m.Key == token }) {
				b.WriteString(v.Text[last:span[0]])
				last = span[1]
			}
		}
		if last == 0 {
			return ""
		}
		b.WriteString(v.Text[last:])
		return strings.TrimSpace(nameMentionKeys(b.String(), mentions))
	case "post":
		c := parsePost(content, mentions)
		if c.post == nil {
			return ""
		}
		var lines []string
		removed := false
		for _, paragraph := range c.post.Content {
			remaining := slices.DeleteFunc(slices.Clone(paragraph), func(n richNode) bool {
				if n.Tag != "at" || n.UserID == "" {
					return false
				}
				found := slices.ContainsFunc(bot, func(m Mention) bool {
					return n.UserID == m.ID.OpenID || n.UserID == m.Key || n.UserID == m.ID.UserID || n.UserID == m.ID.UnionID
				})
				removed = removed || found
				return found
			})
			var b strings.Builder
			writeNodes(&b, remaining, mentions, nil)
			lines = append(lines, b.String())
		}
		if removed {
			return strings.TrimSpace(nameMentionKeys(strings.Join(lines, "\n"), mentions))
		}
	}
	return ""
}

var mentionKeyPattern = lazyre.New(`@_user_[0-9]+`)

// nameMentionKeys puts "@<name>" in place of each mention's key in text, in one pass and a key only as a whole:
// "@_user_1" is not the start of "@_user_10" (the key is not followed by another digit). A mention without a key is
// no placeholder, and one without a name leaves its key as it stands.
func nameMentionKeys(text string, mentions []Mention) string {
	var b strings.Builder
	done := 0 // text before this is in b
	for i := 0; i < len(text); i++ {
		for _, m := range mentions {
			if m.Key == "" || m.Name == "" || !strings.HasPrefix(text[i:], m.Key) {
				continue
			}
			if end := i + len(m.Key); end < len(text) && isDigit(text[end]) {
				continue
			}
			b.WriteString(text[done:i])
			b.WriteString("@" + m.Name)
			done = i + len(m.Key)
			i = done - 1
			break
		}
	}
	if done == 0 {
		return text
	}
	b.WriteString(text[done:])
	return b.String()
}

func isDigit(c byte) bool { return '0' <= c && c <= '9' }

// richNode is one element of rich text: of a post's paragraph, of a received card's row, of a to-do's summary.
type richNode struct {
	Tag         string     `json:"tag"`
	Text        string     `json:"text"`
	Href        string     `json:"href"`
	UserName    string     `json:"user_name"`
	UserID      string     `json:"user_id"`
	ImageKey    string     `json:"image_key"`
	FileKey     string     `json:"file_key"`
	Language    string     `json:"language"`
	Emoji       string     `json:"emoji_type"`
	Placeholder string     `json:"placeholder"` // a card's select menu
	Elements    []richNode `json:"elements"`    // a card's note
}

// writeNodes renders nodes onto b: text as it stands, links as Markdown links, at nodes as @name, code blocks fenced.
// Pictures and videos are a placeholder; a post also keeps their download references and its link labels. A card's note renders its
// elements, a button or a select menu its label. mentions give names for at nodes with only a user_id.
func writeNodes(b *strings.Builder, nodes []richNode, mentions []Mention, post *Content) {
	for _, n := range nodes {
		switch n.Tag {
		case "text", "md":
			b.WriteString(n.Text)
		case "a":
			markup := "[" + n.Text + "](" + n.Href + ")"
			b.WriteString(markup)
			if post != nil {
				post.postLinks = append(post.postLinks, postLink{nameMentionKeys(n.Text, mentions), nameMentionKeys(markup, mentions)})
			}
		case "at":
			switch {
			case n.UserName != "":
				b.WriteString("@" + n.UserName)
			case n.UserID == "all":
				b.WriteString("@所有人")
			case n.UserID != "":
				if name := mentionName(n.UserID, mentions); name != "" {
					b.WriteString("@" + name)
				} else {
					b.WriteString("@" + strings.TrimPrefix(n.UserID, "@")) // a mention key ("@_user_1") as it stands
				}
			default:
				b.WriteString("@某人")
			}
		case "img":
			if n.ImageKey != "" {
				if post != nil {
					post.Media = append(post.Media, Media{Kind: "image", Key: n.ImageKey})
				}
				b.WriteString("[图片]")
			}
		case "media":
			if n.FileKey != "" {
				if post != nil {
					post.Media = append(post.Media, Media{Kind: "file", Key: n.FileKey, Name: "视频.mp4"})
				}
				b.WriteString("[视频]")
			}
		case "code_block":
			// A literal fence in a Markdown document must stay inside this code block.
			fenceLen, run := 3, 0
			for i := 0; i < len(n.Text); i++ {
				if n.Text[i] == '`' {
					run++
					fenceLen = max(fenceLen, run+1)
				} else {
					run = 0
				}
			}
			fence := strings.Repeat("`", fenceLen)
			fmt.Fprintf(b, "\n%s%s\n%s\n%s\n", fence, strings.ToLower(n.Language), strings.TrimRight(n.Text, "\n"), fence)
		case "emotion":
			b.WriteString("[" + n.Emoji + "]")
		case "hr":
			b.WriteString("---")
		case "note":
			writeNodes(b, n.Elements, mentions, post)
		case "button", "select_static":
			label := cmp.Or(n.Text, n.Placeholder)
			if label == "" {
				continue
			}
			if s := b.String(); s != "" && !strings.HasSuffix(s, " ") {
				b.WriteByte(' ') // buttons in a row stay apart
			}
			b.WriteString(label)
		}
	}
}

type richPost struct {
	Title   string       `json:"title"`
	Content [][]richNode `json:"content"`
}

// parsePost flattens rich text: paragraphs become lines, links Markdown links, code blocks fenced; images are media.
// A received post is {"title","content":[[…]]}; one read back may be keyed by language ({"zh_cn":{…}}).
// mentions give names for at nodes that carry a user_id without a user_name.
func parsePost(content string, mentions []Mention) Content {
	var p richPost
	if err := json.Unmarshal([]byte(content), &p); err != nil || (p.Title == "" && p.Content == nil) {
		var byLang map[string]richPost
		if json.Unmarshal([]byte(content), &byLang) == nil {
			for _, k := range []string{"zh_cn", "en_us", "ja_jp"} {
				if v, ok := byLang[k]; ok {
					p = v
					break
				}
			}
			if p.Content == nil {
				for _, v := range byLang {
					p = v
					break
				}
			}
		}
	}
	return renderPost(p, mentions)
}

func renderPost(p richPost, mentions []Mention) Content {
	c := Content{post: &p}
	var lines []string
	if p.Title != "" {
		lines = append(lines, "**"+p.Title+"**")
	}
	for _, para := range p.Content {
		var b strings.Builder
		writeNodes(&b, para, mentions, &c)
		lines = append(lines, b.String())
	}
	c.Text = strings.Join(lines, "\n")
	return c
}

// mentionName resolves an at node's user_id through the event's mentions; the id may be an open_id,
// a user_id or a union_id depending on the tenant's id type, or the mention's own key ("@_user_1").
func mentionName(id string, mentions []Mention) string {
	for _, m := range mentions {
		if m.ID.OpenID == id || m.ID.UserID == id || m.ID.UnionID == id || m.Key != "" && m.Key == id {
			return m.Name
		}
	}
	return ""
}

// cardLabel starts what a card reads as; a card with no text is the label alone.
const (
	cardLabel        = "[卡片]"
	maxCardWalkDepth = 12
	maxTableColumns  = 50
)

var (
	cardFontTagRe    = regexp.MustCompile(`(?i)<font\b[^<>]*>|</font\s*>`)
	cardAtTagRe      = regexp.MustCompile(`(?is)<at\b([^<>]*?)(?:/>|>(.*?)</at\s*>)`)
	cardAtAttrRe     = regexp.MustCompile(`(?i)\b([a-z_][a-z0-9_-]*)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>` + "`" + `/]+))`)
	cardMentionKeyRe = regexp.MustCompile(`@_user_\d+$`)
	cardLineBreakRe  = regexp.MustCompile(`[\r\n]+`)
)

// cardText reads a card someone sent or forwarded. Real-time events may wrap the authored card
// JSON inside a single "user_dsl" string. Received Format A cards ({"title","elements":[[node…]…]})
// render each row like a post; Card 1.0/2.0 cards walk header, body, elements, tables and links in
// deterministic reading order; any other JSON falls back to sorted-key text collection.
func cardText(content string, mentions []Mention) string {
	raw := content
	unwrappedDSL := false
	// Unwrap at most one user_dsl layer so nested user_dsl strings cannot recurse unboundedly.
	var dslWrap struct {
		UserDSL string `json:"user_dsl"`
	}
	if json.Unmarshal([]byte(raw), &dslWrap) == nil && strings.TrimSpace(dslWrap.UserDSL) != "" {
		var inner map[string]any
		if json.Unmarshal([]byte(dslWrap.UserDSL), &inner) == nil && len(inner) > 0 {
			raw = dslWrap.UserDSL
			unwrappedDSL = true
		}
	}

	// Format A received card fast-path: {"title","elements":[[richNode…]…]}.
	// Skip when structured Card 1.0/2.0 keys are present so header/body/schema are not bypassed.
	var card struct {
		Title        string          `json:"title"`
		Elements     [][]richNode    `json:"elements"`
		Schema       string          `json:"schema"`
		Header       json.RawMessage `json:"header"`
		Body         json.RawMessage `json:"body"`
		I18nElements json.RawMessage `json:"i18n_elements"`
		CardLink     json.RawMessage `json:"card_link"`
	}
	if json.Unmarshal([]byte(raw), &card) == nil &&
		(card.Title != "" || card.Elements != nil) &&
		card.Schema == "" &&
		!hasJSONObjectOrArray(card.Header) &&
		!hasJSONObjectOrArray(card.Body) &&
		!hasJSONObjectOrArray(card.I18nElements) &&
		!hasJSONObjectOrArray(card.CardLink) {
		var lines []string
		if t := strings.TrimSpace(cleanCardText(card.Title, mentions)); t != "" {
			lines = append(lines, t)
		}
		for _, row := range card.Elements {
			var b strings.Builder
			writeNodes(&b, row, mentions, nil)
			if line := strings.TrimSpace(cleanCardText(b.String(), mentions)); line != "" {
				lines = append(lines, line)
			}
		}
		return finalizeCardText(strings.Join(lines, "\n"))
	}

	var v any
	if json.Unmarshal([]byte(raw), &v) != nil {
		return cardLabel
	}
	if m, ok := v.(map[string]any); ok {
		if isStructuredCardMap(m) {
			var lines []string
			collectCardLines(m, &lines, mentions, 0)
			return finalizeCardText(strings.Join(lines, "\n"))
		}
		if unwrappedDSL {
			if _, hasNestedDSL := m["user_dsl"]; hasNestedDSL {
				return cardLabel
			}
		}
	}
	var parts []cardFallbackPart
	walkCardFallback(v, &parts, mentions, 0)
	return finalizeCardText(joinCardFallbackParts(parts))
}

func finalizeCardText(body string) string {
	body = strings.TrimSpace(stripCardFontTags(body))
	if body == "" {
		return cardLabel
	}
	return cardLabel + " " + body
}

func hasJSONObjectOrArray(raw json.RawMessage) bool {
	s := strings.TrimSpace(string(raw))
	return len(s) > 0 && (s[0] == '{' || s[0] == '[')
}

func isStructuredCardMap(m map[string]any) bool {
	if s, ok := m["schema"].(string); ok && strings.TrimSpace(s) != "" {
		return true
	}
	if _, ok := m["header"].(map[string]any); ok {
		return true
	}
	if _, ok := m["body"].(map[string]any); ok {
		return true
	}
	if _, ok := m["elements"].([]any); ok {
		return true
	}
	if _, ok := m["i18n_elements"].(map[string]any); ok {
		return true
	}
	if tag, ok := m["tag"].(string); ok && strings.TrimSpace(tag) != "" {
		return true
	}
	if _, ok := m["card_link"]; ok {
		return true
	}
	return false
}

var (
	cardHandledKeys = map[string]struct{}{
		"header":        {},
		"title":         {},
		"content":       {},
		"text":          {},
		"label":         {},
		"placeholder":   {},
		"alt":           {},
		"body":          {},
		"fields":        {},
		"elements":      {},
		"i18n_elements": {},
		"columns":       {},
		"actions":       {},
		"options":       {},
		"extra":         {},
		"confirm":       {},
	}

	// cardIgnoredMetadataKeys excludes non-prose technical metadata keys from
	// generic composite recursion so callback payloads, styling, icons, links,
	// and raw account IDs never leak into card text.
	cardIgnoredMetadataKeys = map[string]struct{}{
		"tag":                {},
		"type":               {},
		"name":               {},
		"value":              {},
		"color":              {},
		"width":              {},
		"height":             {},
		"config":             {},
		"style":              {},
		"behaviors":          {},
		"multi_url":          {},
		"card_link":          {},
		"icon":               {},
		"ud_icon":            {},
		"prefix_icon":        {},
		"suffix_icon":        {},
		"schema":             {},
		"border":             {},
		"header_style":       {},
		"checked_style":      {},
		"background_style":   {},
		"text_style":         {},
		"text_size":          {},
		"text_color":         {},
		"text_align":         {},
		"padding":            {},
		"margin":             {},
		"corner_radius":      {},
		"border_color":       {},
		"border_style":       {},
		"flex_mode":          {},
		"horizontal_spacing": {},
		"vertical_spacing":   {},
		"horizontal_align":   {},
		"vertical_align":     {},
		"direction":          {},
		"weight":             {},
		"size":               {},
		"mode":               {},
		"template":           {},
		"i18n":               {},
		"user_dsl":           {},
		"persons":            {},
		"user_ids":           {},
		"open_ids":           {},
		"union_ids":          {},
		"id":                 {},
		"element_id":         {},
		"user_id":            {},
		"open_id":            {},
		"union_id":           {},
		"mention_key":        {},
		"img_key":            {},
		"image_key":          {},
		"file_key":           {},
		"token":              {},
		"href":               {},
		"url":                {},
		"default_url":        {},
		"pc_url":             {},
		"android_url":        {},
		"ios_url":            {},
		"data_type":          {},
		"form_value":         {},
		"input_value":        {},
		"initial_option":     {},
		"initial_options":    {},
		"initial_value":      {},
		"default_value":      {},
	}
)

func isCardComposite(v any) bool {
	switch v.(type) {
	case map[string]any, []any:
		return true
	default:
		return false
	}
}

func isCardUnmodeledCompositeKey(key string, val any) bool {
	if !isCardComposite(val) {
		return false
	}
	if _, handled := cardHandledKeys[key]; handled {
		return false
	}
	if _, ignored := cardIgnoredMetadataKeys[strings.ToLower(key)]; ignored {
		return false
	}
	return true
}

func collectCardComposite(val any, lines *[]string, mentions []Mention, depth int) {
	switch c := val.(type) {
	case map[string]any:
		collectCardLines(c, lines, mentions, depth)
	case []any:
		for _, child := range c {
			collectCardLines(child, lines, mentions, depth)
		}
	}
}

func collectCardLines(node any, lines *[]string, mentions []Mention, depth int) {
	if depth > maxCardWalkDepth {
		return
	}
	switch n := node.(type) {
	case []any:
		collectCardInlineArray(n, lines, mentions, depth)
	case map[string]any:
		tag := strings.ToLower(strings.TrimSpace(cardString(n["tag"])))
		if tag == "table" {
			collectCardTableLines(n, lines, mentions)
			return
		}
		header, _ := n["header"].(map[string]any)
		var headerTitle string
		if header != nil {
			headerTitle = strings.TrimSpace(cleanCardText(cardTextValue(header["title"]), mentions))
		}
		title := firstNonEmptyTrimmed(
			strings.TrimSpace(cleanCardText(cardTextValue(n["title"]), mentions)),
			headerTitle,
		)
		if title != "" {
			*lines = append(*lines, title)
		}
		if header != nil {
			if subtitle := strings.TrimSpace(cleanCardText(cardTextValue(header["subtitle"]), mentions)); subtitle != "" {
				*lines = append(*lines, subtitle)
			}
			if tags, ok := header["text_tag_list"].([]any); ok {
				for _, rawTag := range tags {
					if tm, ok := rawTag.(map[string]any); ok {
						if txt := strings.TrimSpace(cleanCardText(cardTextValue(tm["text"]), mentions)); txt != "" {
							*lines = append(*lines, txt)
						}
					}
				}
			}
		}
		if direct := strings.TrimSpace(extractCardNodeText(n, mentions)); direct != "" {
			*lines = append(*lines, direct)
		}
		for _, key := range []string{"label", "placeholder", "alt"} {
			if val, ok := n[key]; ok {
				if txt := strings.TrimSpace(cleanCardText(cardTextValue(val), mentions)); txt != "" {
					*lines = append(*lines, txt)
				} else if isCardComposite(val) {
					collectCardComposite(val, lines, mentions, depth+1)
				}
			}
		}
		if body, ok := n["body"]; ok {
			collectCardComposite(body, lines, mentions, depth+1)
		}
		for _, key := range []string{"fields", "elements", "columns", "actions", "options"} {
			if val, ok := n[key]; ok && isCardComposite(val) {
				collectCardComposite(val, lines, mentions, depth+1)
			} else if key == "elements" {
				if i18nElems, ok := n["i18n_elements"].(map[string]any); ok {
					for _, child := range pickCardI18nSlice(i18nElems) {
						collectCardLines(child, lines, mentions, depth+1)
					}
				}
			}
		}
		if extra, ok := n["extra"]; ok {
			collectCardComposite(extra, lines, mentions, depth+1)
		}
		if confirm, ok := n["confirm"]; ok {
			if isCardComposite(confirm) {
				collectCardComposite(confirm, lines, mentions, depth+1)
			} else if txt := strings.TrimSpace(cleanCardText(cardTextValue(confirm), mentions)); txt != "" {
				*lines = append(*lines, txt)
			}
		}
		for _, key := range slices.Sorted(maps.Keys(n)) {
			val := n[key]
			if !isCardUnmodeledCompositeKey(key, val) {
				continue
			}
			collectCardComposite(val, lines, mentions, depth+1)
		}
	}
}

func collectCardInlineArray(items []any, lines *[]string, mentions []Mention, depth int) {
	var row strings.Builder
	prevWasAt := false
	flush := func() {
		if s := strings.TrimSpace(row.String()); s != "" {
			*lines = append(*lines, s)
		}
		row.Reset()
		prevWasAt = false
	}
	for _, item := range items {
		switch sub := item.(type) {
		case map[string]any:
			if isCardContainerNode(sub) {
				flush()
				collectCardLines(sub, lines, mentions, depth+1)
				continue
			}
			part := extractCardNodeText(sub, mentions)
			if part == "" {
				continue
			}
			isAt := strings.EqualFold(strings.TrimSpace(cardString(sub["tag"])), "at")
			if row.Len() > 0 {
				cur := row.String()
				if (prevWasAt || cardMentionKeyRe.MatchString(cur)) && startsWithCardWordRune(part) {
					row.WriteByte(' ')
				}
			}
			row.WriteString(part)
			prevWasAt = isAt
		case []any:
			flush()
			collectCardLines(sub, lines, mentions, depth+1)
		}
	}
	flush()
}

func isCardContainerNode(m map[string]any) bool {
	if strings.EqualFold(strings.TrimSpace(cardString(m["tag"])), "table") {
		return true
	}
	for _, key := range []string{
		"header", "body", "fields", "elements", "i18n_elements",
		"columns", "actions", "options", "extra", "confirm",
		"label", "placeholder", "alt",
	} {
		if _, ok := m[key]; ok {
			return true
		}
	}
	for key, val := range m {
		if isCardUnmodeledCompositeKey(key, val) {
			return true
		}
	}
	return false
}

type cardTableColumn struct {
	name         string
	label        string
	dataType     string
	optionLabels map[string]string
}

func collectCardTableLines(table map[string]any, lines *[]string, mentions []Mention) {
	rawCols, okCols := table["columns"].([]any)
	rawRows, okRows := table["rows"].([]any)
	if !okCols || !okRows || len(rawCols) == 0 || len(rawRows) == 0 {
		return
	}
	if len(rawCols) > maxTableColumns {
		rawCols = rawCols[:maxTableColumns]
	}
	seen := make(map[string]struct{}, len(rawCols))
	cols := make([]cardTableColumn, 0, len(rawCols))
	hasAnyHeader := false
	for _, item := range rawCols {
		colMap, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name := cardString(colMap["name"])
		if name == "" {
			continue
		}
		if _, dup := seen[name]; dup {
			continue
		}
		dataType := strings.TrimSpace(cardString(colMap["data_type"]))
		// Person cells hold raw account IDs (open_id/union_id), not display names.
		if strings.EqualFold(dataType, "persons") {
			seen[name] = struct{}{}
			continue
		}
		seen[name] = struct{}{}
		label := cleanCardTableText(cardTextValue(colMap["display_name"]), mentions)
		if label != "" {
			hasAnyHeader = true
		}
		cols = append(cols, cardTableColumn{
			name:         name,
			label:        label,
			dataType:     dataType,
			optionLabels: parseCardTableOptions(colMap["options"], mentions),
		})
	}
	if len(cols) == 0 {
		return
	}
	headerEmitted := false
	for _, item := range rawRows {
		rowMap, ok := item.(map[string]any)
		if !ok {
			continue
		}
		cells := make([]string, len(cols))
		hasCell := false
		for i, col := range cols {
			cell := formatCardTableCell(rowMap[col.name], col.dataType, col.optionLabels, mentions, 0)
			cells[i] = cell
			if cell != "" {
				hasCell = true
			}
		}
		if !hasCell {
			continue
		}
		if !headerEmitted && hasAnyHeader {
			headers := make([]string, len(cols))
			for i, col := range cols {
				headers[i] = col.label
			}
			*lines = append(*lines, strings.Join(headers, " | "))
			headerEmitted = true
		}
		*lines = append(*lines, strings.Join(cells, " | "))
	}
}

func parseCardTableOptions(raw any, mentions []Mention) map[string]string {
	opts, ok := raw.([]any)
	if !ok || len(opts) == 0 {
		return nil
	}
	labels := make(map[string]string, len(opts))
	for _, item := range opts {
		optMap, ok := item.(map[string]any)
		if !ok {
			continue
		}
		label := cleanCardTableText(firstNonEmptyTrimmed(
			cardTextValue(optMap["text"]),
			cardTextValue(optMap["label"]),
		), mentions)
		if label == "" {
			continue
		}
		for _, keyField := range []string{"name", "value", "key", "id"} {
			if k := cardString(optMap[keyField]); k != "" {
				labels[k] = label
			}
		}
	}
	if len(labels) == 0 {
		return nil
	}
	return labels
}

func formatCardTableCell(val any, dataType string, optionLabels map[string]string, mentions []Mention, depth int) string {
	if depth > maxCardWalkDepth || val == nil {
		return ""
	}
	if strings.EqualFold(dataType, "options") {
		switch x := val.(type) {
		case string:
			if label, ok := optionLabels[x]; ok {
				return label
			}
			if label, ok := optionLabels[strings.TrimSpace(x)]; ok {
				return label
			}
			return cleanCardTableText(x, mentions)
		case map[string]any:
			if txt := firstNonEmptyTrimmed(
				cardTextValue(x["text"]),
				cardTextValue(x["label"]),
				cardTextValue(x["content"]),
			); txt != "" {
				return cleanCardTableText(txt, mentions)
			}
			for _, keyField := range []string{"name", "value", "key", "id"} {
				if k := cardString(x[keyField]); k != "" {
					if label, ok := optionLabels[k]; ok {
						return label
					}
				}
			}
			return ""
		case []any:
			out := make([]string, 0, len(x))
			for _, item := range x {
				if s := formatCardTableCell(item, dataType, optionLabels, mentions, depth+1); s != "" {
					out = append(out, s)
				}
			}
			return strings.Join(out, ", ")
		case float64:
			s := strconv.FormatFloat(x, 'f', -1, 64)
			if label, ok := optionLabels[s]; ok {
				return label
			}
			return s
		case bool:
			return strconv.FormatBool(x)
		default:
			return ""
		}
	}
	switch x := val.(type) {
	case string:
		return cleanCardTableText(x, mentions)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	case map[string]any:
		return cleanCardTableText(extractCardNodeText(x, mentions), mentions)
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			if s := formatCardTableCell(item, dataType, optionLabels, mentions, depth+1); s != "" {
				out = append(out, s)
			}
		}
		return strings.Join(out, ", ")
	default:
		return ""
	}
}

func cleanCardTableText(s string, mentions []Mention) string {
	s = cleanCardText(s, mentions)
	s = nameMentionKeys(s, mentions)
	s = stripCardFontTags(s)
	s = cardLineBreakRe.ReplaceAllString(s, " ")
	s = strings.ReplaceAll(s, "|", `\|`)
	return strings.TrimSpace(s)
}

func extractCardNodeText(rec map[string]any, mentions []Mention) string {
	tag := strings.ToLower(strings.TrimSpace(cardString(rec["tag"])))
	if tag == "at" {
		return formatCardAtNode(rec, mentions)
	}
	text := firstNonEmptyRaw(
		cardString(rec["content"]),
		cardString(rec["text"]),
		cardTextValue(rec["text"]),
		cardTextValue(rec["content"]),
	)
	text = cleanCardText(text, mentions)
	return cardTextWithAddress(text, cardLinkHref(rec, tag))
}

func cardLinkHref(rec map[string]any, tag string) string {
	switch tag {
	case "a":
		return strings.TrimSpace(cardString(rec["href"]))
	case "button":
		if behaviors, ok := rec["behaviors"].([]any); ok {
			for _, raw := range behaviors {
				bm, ok := raw.(map[string]any)
				if !ok || !strings.EqualFold(strings.TrimSpace(cardString(bm["type"])), "open_url") {
					continue
				}
				if u := firstNonEmptyTrimmed(
					cardString(bm["default_url"]),
					cardString(bm["url"]),
					cardString(bm["pc_url"]),
					cardString(bm["android_url"]),
					cardString(bm["ios_url"]),
				); u != "" {
					return u
				}
			}
		}
		if u := strings.TrimSpace(cardString(rec["url"])); u != "" {
			return u
		}
		if multi, ok := rec["multi_url"].(map[string]any); ok {
			return firstNonEmptyTrimmed(
				cardString(multi["default_url"]),
				cardString(multi["url"]),
				cardString(multi["pc_url"]),
				cardString(multi["android_url"]),
				cardString(multi["ios_url"]),
			)
		}
	}
	return ""
}

func cardTextWithAddress(text, href string) string {
	href = strings.TrimSpace(href)
	if href == "" {
		return text
	}
	label := strings.TrimSpace(text)
	if label == "" {
		return href
	}
	if label == href || strings.Contains(label, href) {
		return text
	}
	return strings.Replace(text, label, label+" ("+href+")", 1)
}

func formatCardAtNode(rec map[string]any, mentions []Mention) string {
	if name := strings.TrimSpace(cardString(rec["user_name"])); name != "" {
		return "@" + strings.TrimPrefix(name, "@")
	}
	mentionKey := strings.TrimSpace(cardString(rec["mention_key"]))
	if mentionKey != "" {
		if name := mentionName(mentionKey, mentions); name != "" {
			return "@" + strings.TrimPrefix(name, "@")
		}
	}
	for _, field := range []string{"user_id", "open_id", "union_id", "id"} {
		id := strings.TrimSpace(cardString(rec[field]))
		if id == "" {
			continue
		}
		if strings.EqualFold(id, "all") {
			return "@所有人" // i18n-ignore: existing Feishu at-all rendering
		}
		if name := mentionName(id, mentions); name != "" {
			return "@" + strings.TrimPrefix(name, "@")
		}
		if mentionKey == "" {
			mentionKey = id
		}
	}
	if mentionKey != "" {
		return "@" + strings.TrimPrefix(mentionKey, "@")
	}
	if text := strings.TrimSpace(cleanCardText(firstNonEmptyRaw(cardString(rec["content"]), cardString(rec["text"])), mentions)); text != "" {
		return "@" + strings.TrimPrefix(text, "@")
	}
	return ""
}

func cleanCardText(s string, mentions []Mention) string {
	s = stripCardFontTags(s)
	s = replaceCardAtTags(s, mentions)
	return stripCardFontTags(s)
}

func stripCardFontTags(s string) string {
	if !strings.Contains(s, "<") {
		return s
	}
	for {
		next := cardFontTagRe.ReplaceAllString(s, "")
		if next == s {
			return s
		}
		s = next
	}
}

func replaceCardAtTags(s string, mentions []Mention) string {
	if !strings.Contains(s, "<") {
		return s
	}
	locs := cardAtTagRe.FindAllStringSubmatchIndex(s, -1)
	if len(locs) == 0 {
		return s
	}
	var b strings.Builder
	pos := 0
	for _, loc := range locs {
		matchStart, matchEnd := loc[0], loc[1]
		b.WriteString(s[pos:matchStart])
		attrs := parseCardAtAttrs(s[loc[2]:loc[3]])
		var inner string
		if loc[4] >= 0 && loc[5] >= 0 {
			inner = s[loc[4]:loc[5]]
		}
		rep := formatCardAtTag(attrs, inner, mentions)
		if rep != "" {
			if b.Len() > 0 && endsWithCardWordRune(b.String()) {
				b.WriteByte(' ')
			}
			b.WriteString(rep)
			if matchEnd < len(s) && startsWithCardWordRune(s[matchEnd:]) {
				b.WriteByte(' ')
			}
		}
		pos = matchEnd
	}
	b.WriteString(s[pos:])
	return b.String()
}

func parseCardAtAttrs(raw string) map[string]string {
	matches := cardAtAttrRe.FindAllStringSubmatch(raw, -1)
	if len(matches) == 0 {
		return nil
	}
	attrs := make(map[string]string, len(matches))
	for _, m := range matches {
		key := strings.ToLower(m[1])
		val := firstNonEmptyRaw(m[2], m[3], m[4])
		attrs[key] = val
	}
	return attrs
}

func formatCardAtTag(attrs map[string]string, inner string, mentions []Mention) string {
	inner = strings.TrimSpace(inner)
	mentionKey := strings.TrimSpace(attrs["mention_key"])
	if mentionKey != "" {
		if name := mentionName(mentionKey, mentions); name != "" {
			return "@" + strings.TrimPrefix(name, "@")
		}
	}
	var fallbackID string
	for _, key := range []string{"id", "user_id", "open_id", "union_id"} {
		id := strings.TrimSpace(attrs[key])
		if id == "" {
			continue
		}
		if strings.EqualFold(id, "all") {
			return "@所有人" // i18n-ignore: existing Feishu at-all rendering
		}
		if name := mentionName(id, mentions); name != "" {
			return "@" + strings.TrimPrefix(name, "@")
		}
		if fallbackID == "" {
			fallbackID = id
		}
	}
	if inner != "" {
		return "@" + strings.TrimPrefix(inner, "@")
	}
	if mentionKey != "" {
		return "@" + strings.TrimPrefix(mentionKey, "@")
	}
	if fallbackID != "" {
		return "@" + strings.TrimPrefix(fallbackID, "@")
	}
	if email := strings.TrimSpace(attrs["email"]); email != "" {
		return "@" + strings.TrimPrefix(email, "@")
	}
	return ""
}

func isCardWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

func startsWithCardWordRune(s string) bool {
	r, size := utf8.DecodeRuneInString(s)
	return size > 0 && isCardWordRune(r)
}

func endsWithCardWordRune(s string) bool {
	r, size := utf8.DecodeLastRuneInString(s)
	return size > 0 && isCardWordRune(r)
}

func cardString(v any) string {
	s, _ := v.(string)
	return s
}

func cardTextValue(v any) string {
	return cardTextValueDepth(v, 0)
}

func cardTextValueDepth(v any, depth int) string {
	if depth > 4 || v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return x
	case map[string]any:
		if s := firstNonEmptyRaw(cardString(x["content"]), cardString(x["text"])); s != "" {
			return s
		}
		if sub, ok := x["text"].(map[string]any); ok {
			if s := cardTextValueDepth(sub, depth+1); s != "" {
				return s
			}
		}
		if sub, ok := x["content"].(map[string]any); ok {
			if s := cardTextValueDepth(sub, depth+1); s != "" {
				return s
			}
		}
		if i18nMap, ok := x["i18n"].(map[string]any); ok {
			for _, pref := range []string{"zh_cn", "en_us", "ja_jp"} {
				if s := cardTextValueDepth(i18nMap[pref], depth+1); s != "" {
					return s
				}
			}
			for _, k := range slices.Sorted(maps.Keys(i18nMap)) {
				if s := cardTextValueDepth(i18nMap[k], depth+1); s != "" {
					return s
				}
			}
		}
	}
	return ""
}

func pickCardI18nSlice(m map[string]any) []any {
	for _, pref := range []string{"zh_cn", "en_us", "ja_jp"} {
		if elems, ok := m[pref].([]any); ok && len(elems) > 0 {
			return elems
		}
	}
	for _, k := range slices.Sorted(maps.Keys(m)) {
		if elems, ok := m[k].([]any); ok && len(elems) > 0 {
			return elems
		}
	}
	return nil
}

func firstNonEmptyRaw(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func firstNonEmptyTrimmed(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

type cardFallbackPart struct {
	text  string
	block bool
}

func joinCardFallbackParts(parts []cardFallbackPart) string {
	if len(parts) == 0 {
		return ""
	}
	var b strings.Builder
	for i, p := range parts {
		if i > 0 {
			if parts[i-1].block || p.block || strings.Contains(parts[i-1].text, "\n") || strings.Contains(p.text, "\n") {
				b.WriteByte('\n')
			} else {
				b.WriteByte(' ')
			}
		}
		b.WriteString(p.text)
	}
	return b.String()
}

func walkCardFallback(x any, parts *[]cardFallbackPart, mentions []Mention, depth int) {
	if depth > maxCardWalkDepth {
		return
	}
	switch t := x.(type) {
	case map[string]any:
		if strings.EqualFold(strings.TrimSpace(cardString(t["tag"])), "table") {
			var tableLines []string
			collectCardTableLines(t, &tableLines, mentions)
			if len(tableLines) > 0 {
				*parts = append(*parts, cardFallbackPart{
					text:  strings.Join(tableLines, "\n"),
					block: true,
				})
			}
			return
		}
		for _, k := range []string{"title", "content", "text"} {
			if s, ok := t[k].(string); ok {
				if cleaned := strings.TrimSpace(cleanCardText(s, mentions)); cleaned != "" {
					*parts = append(*parts, cardFallbackPart{text: cleaned})
				}
			}
		}
		for _, k := range slices.Sorted(maps.Keys(t)) {
			if _, isStr := t[k].(string); isStr && (k == "title" || k == "content" || k == "text") {
				continue
			}
			walkCardFallback(t[k], parts, mentions, depth+1)
		}
	case []any:
		for _, sub := range t {
			walkCardFallback(sub, parts, mentions, depth+1)
		}
	}
}

// todoText reads a to-do: its summary is a post and reads as one (its pictures are not downloaded).
func todoText(content string, mentions []Mention) string {
	var v struct {
		Summary json.RawMessage `json:"summary"`
	}
	_ = json.Unmarshal([]byte(content), &v)
	return "[任务] " + parsePost(string(v.Summary), mentions).Text
}

// voteText reads a vote: its topic, then its options.
func voteText(content string) string {
	var v struct {
		Topic   string   `json:"topic"`
		Options []string `json:"options"`
	}
	_ = json.Unmarshal([]byte(content), &v)
	text := strings.Join(v.Options, " / ")
	switch {
	case v.Topic == "":
	case text == "":
		text = v.Topic
	default:
		text = v.Topic + ": " + text
	}
	return "[投票] " + text
}
