package assistantwire

import (
	"strings"
	"testing"

	"pgregory.net/rapid"
)

func TestResolvedLaunchEffectiveEffort(t *testing.T) {
	for _, tc := range []struct {
		name   string
		launch ResolvedLaunchWire
		want   string
	}{
		{"empty", ResolvedLaunchWire{}, ""},
		{"explicit effort", ResolvedLaunchWire{Effort: "medium", Sources: LaunchSourcesWire{Effort: "explicit"}}, "medium"},
		{"preset effort", ResolvedLaunchWire{Effort: "high", Sources: LaunchSourcesWire{Effort: "preset"}}, "high"},
		{"space default effort", ResolvedLaunchWire{Effort: "low", Sources: LaunchSourcesWire{Effort: "space_default"}}, "low"},
		{"model config effort", ResolvedLaunchWire{Effort: "xhigh", Sources: LaunchSourcesWire{Effort: "model_config"}}, "xhigh"},
		{"untagged legacy effort", ResolvedLaunchWire{Effort: "medium"}, "medium"},
		{"launcher default omitted", ResolvedLaunchWire{Effort: "medium", WireEffort: "medium", Sources: LaunchSourcesWire{Effort: "launcher_default"}}, ""},
		{"auto placeholder omitted", ResolvedLaunchWire{Effort: " Auto ", Sources: LaunchSourcesWire{Effort: "explicit"}}, ""},
		{"default placeholder omitted", ResolvedLaunchWire{Effort: "DEFAULT", Sources: LaunchSourcesWire{Effort: "preset"}}, ""},
		{"wire effort fallback", ResolvedLaunchWire{Effort: "  ", WireEffort: " high ", Sources: LaunchSourcesWire{Effort: "explicit"}}, "high"},
		{"folded keeps canonical effort", ResolvedLaunchWire{Effort: "high", Folded: true, Sources: LaunchSourcesWire{Effort: "explicit"}}, "high"},
		{"explicit none preserved", ResolvedLaunchWire{Effort: "none", Sources: LaunchSourcesWire{Effort: "preset"}}, "none"},
		{"trimmed spaces", ResolvedLaunchWire{Effort: "\tmedium\n"}, "medium"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.launch.EffectiveEffort(); got != tc.want {
				t.Fatalf("EffectiveEffort() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRapidResolvedLaunchEffectiveEffort(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		src := rapid.SampledFrom([]string{"", "explicit", "preset", "space_default", "model_config", "launcher_default"}).Draw(rt, "source")
		rawEffort := rapid.SampledFrom([]string{"", " ", "none", "low", "medium", "high", "xhigh", "max", "auto", "Auto", "default", "Default"}).Draw(rt, "effort")
		rawWire := rapid.SampledFrom([]string{"", " ", "low", "medium", "high", "auto", "default"}).Draw(rt, "wireEffort")
		pad := rapid.SampledFrom([]string{"", " ", "\t"}).Draw(rt, "pad")
		launch := ResolvedLaunchWire{
			Effort:     pad + rawEffort + pad,
			WireEffort: pad + rawWire + pad,
			Sources:    LaunchSourcesWire{Effort: src},
		}
		got := launch.EffectiveEffort()
		if strings.TrimSpace(got) != got {
			rt.Fatalf("EffectiveEffort() left whitespace: %q", got)
		}
		if src == "launcher_default" && got != "" {
			rt.Fatalf("launcher_default effort must be empty, got %q", got)
		}
		lower := strings.ToLower(got)
		if lower == "auto" || lower == "default" {
			rt.Fatalf("placeholder effort must be omitted, got %q", got)
		}
	})
}
