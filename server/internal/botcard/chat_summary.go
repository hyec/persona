package botcard

// BotChatSummary is a group visible to the bot, projected from the chat list.
type BotChatSummary struct {
	chatID, name, ownerID string
}

func NewBotChatSummary(chatID, name, ownerID string) BotChatSummary {
	return BotChatSummary{chatID: chatID, name: name, ownerID: ownerID}
}

func (c BotChatSummary) ChatID() string  { return c.chatID }
func (c BotChatSummary) Name() string    { return c.name }
func (c BotChatSummary) OwnerID() string { return c.ownerID }
