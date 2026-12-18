package lark

import (
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/i18n"
)

const visualChartAnswer = `复利的核心是利滚利。

` + "```persona-view" + `
{"title":"复利对比","fallback":"十年后复利 21589 元，单利 18000 元。","sections":[{"items":[{"type":"chart","kind":"line","series":[{"name":"复利","points":[{"label":"1","value":10800},{"label":"10","value":21589}]}]}]}]}
` + "```" + `

结论：复利多出约 3589 元。`

func TestAnswerCardsNativePersonaView(t *testing.T) {
	cards := answerCards(i18n.ZhHans, nil, visualChartAnswer, false, nil, "FOOT-MARK")
	if len(cards) < 2 {
		t.Fatalf("expected prose + visual cards, got %d", len(cards))
	}
	var visual *botAnswerCard
	for i := range cards {
		_, js := cardTags(t, cards[i])
		if strings.Contains(js, `"tag":"chart"`) {
			visual = &cards[i]
		}
	}
	if visual == nil {
		t.Fatalf("no native chart card among %d cards", len(cards))
	}
	if !strings.Contains(visual.fallback, "21589") {
		t.Fatalf("visual card fallback should carry the view fallback: %q", visual.fallback)
	}
	last := cards[len(cards)-1]
	if last.card.JSON() != visual.card.JSON() {
		// visual card must be last (it carries the foot)
		t.Fatalf("visual card should be the final card")
	}
	if !strings.Contains(last.card.JSON(), "FOOT-MARK") {
		t.Fatalf("foot should move to the final visual card: %s", last.card.JSON())
	}
	// The prose still carries the plain-text fallback and the conclusion.
	prose := cards[0]
	if !strings.Contains(prose.fallback, "21589") {
		t.Fatalf("prose fallback lost the view summary: %q", prose.fallback)
	}
}

func TestAnswerCardsPersonaCardStaysText(t *testing.T) {
	answer := "```persona-card\n" + `{"type":"line","title":"趋势","unit":"元","points":[{"label":"1","value":1},{"label":"2","value":3}]}` + "\n```\n正文"
	cards := answerCards(i18n.ZhHans, nil, answer, false, nil, "")
	for _, c := range cards {
		if strings.Contains(c.card.JSON(), `"tag":"chart"`) {
			t.Fatalf("legacy persona-card must stay text in this slice: %s", c.card.JSON())
		}
	}
}

func TestAnswerCardsInvalidViewKeepsTextOnly(t *testing.T) {
	answer := "```persona-view\n{not json}\n```\n正文"
	cards := answerCards(i18n.ZhHans, nil, answer, false, nil, "FOOT")
	if len(cards) != 1 {
		t.Fatalf("invalid view should add no card, got %d", len(cards))
	}
	if !strings.Contains(cards[len(cards)-1].card.JSON(), "FOOT") {
		t.Fatal("foot stays on the only prose card")
	}
}
