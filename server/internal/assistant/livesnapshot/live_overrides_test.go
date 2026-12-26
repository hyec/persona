package livesnapshot

import (
	"strings"
	"testing"

	sessionexec "github.com/nwverse/persona/server/internal/node/sessionexec/assistant"
	"github.com/nwverse/persona/server/internal/prompts"
)

func TestApplyLiveOverridesDedupAndPostRestartRetraction(t *testing.T) {
	for _, lang := range []struct {
		code       string
		notesClear string
		toneClear  string
	}{
		{"", "当前没有方向说明", "当前没有生效的语气卡"},
		{"English", "No direction notes are currently active", "No tone card is currently active"},
		{"日本語", "現在、方向のメモはありません", "現在有効なトーンカードはありません"},
	} {
		for _, direct := range []bool{false, true} {
			name := lang.code
			if name == "" {
				name = "zh-Hans"
			}
			if direct {
				name += "/direct"
			} else {
				name += "/standard"
			}
			t.Run(name, func(t *testing.T) {
				render := func(toneOwner string, toneOwnerCleared, directionsLoaded bool, notes string) string {
					c := prompts.AssistantContext{
						Leader:   true,
						Direct:   direct,
						Owner:    "Alex",
						Language: lang.code,
						Snapshot: "- 现在：2026-12-26 17:00",
					}
					d := prompts.DirectionNotes{Lang: "en", Name: "Infra", Notes: notes}
					ApplyLiveOverrides(&c, false, false, toneOwner, toneOwnerCleared, directionsLoaded, true, notes != "", d)
					return prompts.RenderAssistantContext(c)
				}

				cardV1 := prompts.RenderToneCard(prompts.ToneCard{Lang: "en", Name: "brief", Rules: "TONE-V1"})
				cardV2 := prompts.RenderToneCard(prompts.ToneCard{Lang: "en", Name: "brief", Rules: "TONE-V2"})

				// 1. Initial turn carries active tone card and active direction notes.
				s1 := render(cardV1, false, true, "RULE-V1")
				b1, seen, _ := sessionexec.DeliveryBlock(nil, "", s1)
				if !strings.Contains(b1, "TONE-V1") || !strings.Contains(b1, "RULE-V1") {
					t.Fatalf("turn 1 missing active overrides:\n%s", b1)
				}

				// 2. Unchanged turn deduplicates both sections.
				b2, seen, _ := sessionexec.DeliveryBlock(seen, "", s1)
				if strings.Contains(b2, "TONE-V1") || strings.Contains(b2, "RULE-V1") {
					t.Fatalf("unchanged turn repeated overrides:\n%s", b2)
				}

				// 3. Edit both -> next turn delivers updated sections.
				s2 := render(cardV2, false, true, "RULE-V2")
				b3, seen, _ := sessionexec.DeliveryBlock(seen, "", s2)
				if !strings.Contains(b3, "TONE-V2") || !strings.Contains(b3, "RULE-V2") {
					t.Fatalf("edited overrides not delivered:\n%s", b3)
				}

				// 4. Clear both -> next turn delivers explicit retraction notices under the same headings.
				s3 := render("", true, true, "")
				b4, seen, _ := sessionexec.DeliveryBlock(seen, "", s3)
				if strings.Contains(b4, "TONE-V2") || strings.Contains(b4, "RULE-V2") {
					t.Fatalf("cleared snapshot still carried old overrides:\n%s", b4)
				}
				if !strings.Contains(b4, lang.toneClear) || !strings.Contains(b4, lang.notesClear) {
					t.Fatalf("cleared snapshot missing retraction notices:\n%s", b4)
				}

				// 5. Unchanged cleared turn deduplicates both retractions.
				b5, _, _ := sessionexec.DeliveryBlock(seen, "", s3)
				if strings.Contains(b5, lang.toneClear) || strings.Contains(b5, lang.notesClear) {
					t.Fatalf("unchanged cleared turn repeated retraction notices:\n%s", b5)
				}

				// 6. Node restart resets seen baseline (seen == nil): retraction notices must reappear.
				bRestart, _, _ := sessionexec.DeliveryBlock(nil, "", s3)
				if !strings.Contains(bRestart, lang.toneClear) || !strings.Contains(bRestart, lang.notesClear) {
					t.Fatalf("post-restart turn missing retraction notices:\n%s", bRestart)
				}

				// 7. Non-owner / fallback tone (toneOwnerCleared=false) and unloaded directions (directionsLoaded=false) emit no retractions.
				sUnloaded := render("", false, false, "")
				if strings.Contains(sUnloaded, lang.toneClear) || strings.Contains(sUnloaded, lang.notesClear) {
					t.Fatalf("fallback tone or unloaded directions emitted retraction:\n%s", sUnloaded)
				}
			})
		}
	}
}
