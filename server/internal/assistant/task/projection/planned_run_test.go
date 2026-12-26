package projection

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/wireids"
	"pgregory.net/rapid"
)

func TestPlannedRunNamesAResolvedLaunchOnly(t *testing.T) {
	for _, tc := range []struct {
		name     string
		launch   *assistantwire.ResolvedLaunchWire
		want     *assistantwire.TaskPlannedRun
		wantKeys []string
		omitKeys []string
	}{
		{
			name:   "no launch",
			launch: nil,
			want:   nil,
		},
		{
			name:   "no computer",
			launch: &assistantwire.ResolvedLaunchWire{Runtime: "claude", Model: "example-model", Preset: "dev", Effort: "high"},
			want:   nil,
		},
		{
			name:   "whitespace computer",
			launch: &assistantwire.ResolvedLaunchWire{Machine: "   ", Runtime: "claude"},
			want:   nil,
		},
		{
			name:   "no engine",
			launch: &assistantwire.ResolvedLaunchWire{Machine: "example-computer", LegacyLauncher: "work", Preset: "dev", Effort: "medium"},
			want:   nil,
		},
		{
			name:   "whitespace engine",
			launch: &assistantwire.ResolvedLaunchWire{Machine: "example-computer", Runtime: " \t "},
			want:   nil,
		},
		{
			name:     "no optional fields",
			launch:   &assistantwire.ResolvedLaunchWire{Machine: "example-computer", Runtime: "codex"},
			want:     &assistantwire.TaskPlannedRun{MachineID: "example-computer", Runtime: "codex"},
			wantKeys: []string{"machine_id", "runtime"},
			omitKeys: []string{"model", "preset", "effort"},
		},
		{
			name: "launcher default model and effort omitted",
			launch: &assistantwire.ResolvedLaunchWire{
				Machine: "example-computer",
				Runtime: "claude",
				Model:   "example-model",
				Effort:  "medium",
				Sources: assistantwire.LaunchSourcesWire{Model: "launcher_default", Effort: "launcher_default"},
			},
			want:     &assistantwire.TaskPlannedRun{MachineID: "example-computer", Runtime: "claude"},
			wantKeys: []string{"machine_id", "runtime"},
			omitKeys: []string{"model", "preset", "effort"},
		},
		{
			name: "auto and default effort placeholders omitted",
			launch: &assistantwire.ResolvedLaunchWire{
				Machine: "example-computer",
				Runtime: "codex",
				Model:   "example-model",
				Effort:  " Auto ",
				Sources: assistantwire.LaunchSourcesWire{Model: "explicit", Effort: "explicit"},
			},
			want:     &assistantwire.TaskPlannedRun{MachineID: "example-computer", Runtime: "codex", Model: "example-model"},
			wantKeys: []string{"machine_id", "runtime", "model"},
			omitKeys: []string{"preset", "effort"},
		},
		{
			name: "default keyword effort omitted",
			launch: &assistantwire.ResolvedLaunchWire{
				Machine: "example-computer",
				Runtime: "codex",
				Effort:  "DEFAULT",
				Sources: assistantwire.LaunchSourcesWire{Effort: "model_config"},
			},
			want:     &assistantwire.TaskPlannedRun{MachineID: "example-computer", Runtime: "codex"},
			omitKeys: []string{"model", "preset", "effort"},
		},
		{
			name: "requested preset without resolved preset is not leaked",
			launch: &assistantwire.ResolvedLaunchWire{
				Machine:         "example-computer",
				Runtime:         "claude",
				Model:           "example-model",
				RequestedPreset: "core",
			},
			want:     &assistantwire.TaskPlannedRun{MachineID: "example-computer", Runtime: "claude", Model: "example-model"},
			omitKeys: []string{"preset", "effort"},
		},
		{
			name: "explicit preset and effort",
			launch: &assistantwire.ResolvedLaunchWire{
				Machine: "example-computer",
				Runtime: "codex",
				Model:   "example-model",
				Preset:  "dev",
				Effort:  "medium",
				Sources: assistantwire.LaunchSourcesWire{Model: "preset", Effort: "preset"},
			},
			want: &assistantwire.TaskPlannedRun{
				MachineID: "example-computer",
				Runtime:   "codex",
				Model:     "example-model",
				Preset:    "dev",
				Effort:    "medium",
			},
			wantKeys: []string{"machine_id", "runtime", "model", "preset", "effort"},
		},
		{
			name: "folded effort preserves canonical effort",
			launch: &assistantwire.ResolvedLaunchWire{
				Machine: "example-computer",
				Runtime: "agy",
				Model:   "example-model",
				Preset:  "review",
				Effort:  "high",
				Folded:  true,
				Sources: assistantwire.LaunchSourcesWire{Model: "preset", Effort: "explicit"},
			},
			want: &assistantwire.TaskPlannedRun{
				MachineID: "example-computer",
				Runtime:   "agy",
				Model:     "example-model",
				Preset:    "review",
				Effort:    "high",
			},
		},
		{
			name: "wire effort fallback when canonical effort is empty",
			launch: &assistantwire.ResolvedLaunchWire{
				Machine:    "example-computer",
				Runtime:    "codex",
				WireEffort: "xhigh",
				Sources:    assistantwire.LaunchSourcesWire{Effort: "space_default"},
			},
			want: &assistantwire.TaskPlannedRun{
				MachineID: "example-computer",
				Runtime:   "codex",
				Effort:    "xhigh",
			},
			omitKeys: []string{"model", "preset"},
		},
		{
			name: "explicit none effort preserved",
			launch: &assistantwire.ResolvedLaunchWire{
				Machine: "example-computer",
				Runtime: "codex",
				Preset:  "fast",
				Effort:  "none",
				Sources: assistantwire.LaunchSourcesWire{Effort: "preset"},
			},
			want: &assistantwire.TaskPlannedRun{
				MachineID: "example-computer",
				Runtime:   "codex",
				Preset:    "fast",
				Effort:    "none",
			},
		},
		{
			name: "whitespace normalization trims values and drops blanks",
			launch: &assistantwire.ResolvedLaunchWire{
				Machine: "  example-computer  ",
				Runtime: "\tclaude\n",
				Model:   "  example-model  ",
				Preset:  "  dev  ",
				Effort:  "  high  ",
			},
			want: &assistantwire.TaskPlannedRun{
				MachineID: "example-computer",
				Runtime:   "claude",
				Model:     "example-model",
				Preset:    "dev",
				Effort:    "high",
			},
		},
		{
			name: "whitespace-only optional fields omitted",
			launch: &assistantwire.ResolvedLaunchWire{
				Machine: "example-computer",
				Runtime: "claude",
				Model:   "   ",
				Preset:  "\t ",
				Effort:  " \n ",
			},
			want:     &assistantwire.TaskPlannedRun{MachineID: "example-computer", Runtime: "claude"},
			omitKeys: []string{"model", "preset", "effort"},
		},
		{
			name: "legacy three fields without preset or effort",
			launch: &assistantwire.ResolvedLaunchWire{
				Machine: "example-computer",
				Runtime: "claude",
				Model:   "example-model",
			},
			want:     &assistantwire.TaskPlannedRun{MachineID: "example-computer", Runtime: "claude", Model: "example-model"},
			wantKeys: []string{"machine_id", "runtime", "model"},
			omitKeys: []string{"preset", "effort"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := PlannedRun(tc.launch)
			if (got == nil) != (tc.want == nil) || got != nil && *got != *tc.want {
				t.Fatalf("PlannedRun = %+v, want %+v", got, tc.want)
			}
			if got == nil {
				return
			}
			raw, err := json.Marshal(got)
			if err != nil {
				t.Fatalf("marshal TaskPlannedRun: %v", err)
			}
			var fields map[string]string
			if err := json.Unmarshal(raw, &fields); err != nil {
				t.Fatalf("unmarshal TaskPlannedRun map: %v", err)
			}
			for _, key := range tc.wantKeys {
				if fields[key] == "" {
					t.Errorf("JSON %s missing expected key %q", raw, key)
				}
			}
			for _, key := range tc.omitKeys {
				if _, exists := fields[key]; exists {
					t.Errorf("JSON %s unexpectedly included key %q", raw, key)
				}
			}
		})
	}
}

func TestRapidPlannedRunProjectionInvariants(t *testing.T) {
	pad := func(t *rapid.T, label, value string) string {
		if value == "" {
			return rapid.SampledFrom([]string{"", " ", "\t", " \n "}).Draw(t, label+"_blank")
		}
		prefix := rapid.SampledFrom([]string{"", " ", "\t", "  "}).Draw(t, label+"_pre")
		suffix := rapid.SampledFrom([]string{"", " ", "\n", "  "}).Draw(t, label+"_suf")
		return prefix + value + suffix
	}

	rapid.Check(t, func(t *rapid.T) {
		if rapid.Bool().Draw(t, "nilLaunch") {
			if got := PlannedRun(nil); got != nil {
				t.Fatalf("PlannedRun(nil) = %+v, want nil", got)
			}
			return
		}

		machineBase := rapid.SampledFrom([]string{"", "example-computer", "box-1", "node-a"}).Draw(t, "machine")
		runtimeBase := rapid.SampledFrom([]string{"", "claude", "codex", "agy"}).Draw(t, "runtime")
		modelBase := rapid.SampledFrom([]string{"", "example-model", "gpt-5.4", "claude-sonnet-4-5"}).Draw(t, "model")
		presetBase := rapid.SampledFrom([]string{"", "dev", "fast", "review", "core"}).Draw(t, "preset")
		reqPresetBase := rapid.SampledFrom([]string{"", "dev", "core", "review"}).Draw(t, "requestedPreset")
		effortBase := rapid.SampledFrom([]string{"", "none", "minimal", "low", "medium", "high", "xhigh", "max", "auto", "Auto", "default", "DEFAULT"}).Draw(t, "effort")
		wireEffortBase := rapid.SampledFrom([]string{"", "low", "medium", "high", "auto", "default"}).Draw(t, "wireEffort")
		modelSource := rapid.SampledFrom([]string{"", "explicit", "preset", "space_default", "model_config", "launcher_default"}).Draw(t, "modelSource")
		effortSource := rapid.SampledFrom([]string{"", "explicit", "preset", "space_default", "model_config", "launcher_default"}).Draw(t, "effortSource")

		launch := &assistantwire.ResolvedLaunchWire{
			Machine:         wireids.MachineID(pad(t, "machine", machineBase)),
			Runtime:         pad(t, "runtime", runtimeBase),
			Model:           pad(t, "model", modelBase),
			Preset:          pad(t, "preset", presetBase),
			RequestedPreset: pad(t, "requestedPreset", reqPresetBase),
			Effort:          pad(t, "effort", effortBase),
			WireEffort:      pad(t, "wireEffort", wireEffortBase),
			Folded:          rapid.Bool().Draw(t, "folded"),
			Sources: assistantwire.LaunchSourcesWire{
				Model:  modelSource,
				Effort: effortSource,
			},
		}

		got := PlannedRun(launch)
		got2 := PlannedRun(launch)
		if (got == nil) != (got2 == nil) || got != nil && *got != *got2 {
			t.Fatalf("PlannedRun not deterministic: %+v vs %+v", got, got2)
		}

		if machineBase == "" || runtimeBase == "" {
			if got != nil {
				t.Fatalf("expected nil when machine=%q runtime=%q, got %+v", machineBase, runtimeBase, got)
			}
			return
		}
		if got == nil {
			t.Fatalf("expected non-nil for machine=%q runtime=%q", machineBase, runtimeBase)
		}

		if string(got.MachineID) != machineBase {
			t.Fatalf("MachineID = %q, want %q", got.MachineID, machineBase)
		}
		if string(got.Runtime) != runtimeBase {
			t.Fatalf("Runtime = %q, want %q", got.Runtime, runtimeBase)
		}

		wantModel := modelBase
		if modelSource == "launcher_default" {
			wantModel = ""
		}
		if string(got.Model) != wantModel {
			t.Fatalf("Model = %q, want %q", got.Model, wantModel)
		}

		if string(got.Preset) != presetBase {
			t.Fatalf("Preset = %q, want %q (requested=%q)", got.Preset, presetBase, reqPresetBase)
		}

		wantEffort := ""
		if effortSource != "launcher_default" {
			cand := effortBase
			if cand == "" {
				cand = wireEffortBase
			}
			switch strings.ToLower(cand) {
			case "", "auto", "default":
				wantEffort = ""
			default:
				wantEffort = cand
			}
		}
		if string(got.Effort) != wantEffort {
			t.Fatalf("Effort = %q, want %q (effort=%q wire=%q src=%q)", got.Effort, wantEffort, effortBase, wireEffortBase, effortSource)
		}

		// Verify strict JSON round-trip and omitempty behavior.
		raw, err := json.Marshal(got)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		var wireMap map[string]any
		if err := json.Unmarshal(raw, &wireMap); err != nil {
			t.Fatalf("unmarshal map: %v", err)
		}
		for _, pair := range []struct {
			key string
			val string
		}{
			{"model", string(got.Model)},
			{"preset", string(got.Preset)},
			{"effort", string(got.Effort)},
		} {
			_, present := wireMap[pair.key]
			if present != (pair.val != "") {
				t.Fatalf("JSON key %q present=%v but value=%q (raw=%s)", pair.key, present, pair.val, raw)
			}
		}

		var decoded assistantwire.TaskPlannedRun
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&decoded); err != nil {
			t.Fatalf("strict decode: %v", err)
		}
		if decoded != *got {
			t.Fatalf("round-trip mismatch: got %+v, want %+v", decoded, *got)
		}
	})
}
