package cli

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/auth"
	"github.com/juanhuttemann/deep-research/internal/catalog"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

// config cannot import ui, so it states the bound of fact_check_max_calls
// itself.
func TestFactCheckCallBoundIsTheChecks(t *testing.T) {
	if config.MaxFactCheckCalls != ui.MaxCheckCalls {
		t.Errorf("config takes up to %d calls, the check makes up to %d", config.MaxFactCheckCalls, ui.MaxCheckCalls)
	}
}

func TestDoctorBudgetCountsTheCapAndTheRecheck(t *testing.T) {
	recheck := []agent.PhaseModel{{Phase: agent.PhaseRecheck}}
	for name, c := range map[string]struct {
		cfg  config.Config
		want int
	}{
		"default":         {config.Config{}, ui.MaxRunCalls},
		"another phase":   {config.Config{PhaseModels: []agent.PhaseModel{{Phase: agent.PhasePlan}}}, ui.MaxRunCalls},
		"recheck":         {config.Config{PhaseModels: recheck}, ui.MaxRunCalls + 1},
		"cap":             {config.Config{FactCheckMaxCalls: 3}, ui.MaxRunCalls - 5},
		"cap and recheck": {config.Config{FactCheckMaxCalls: 3, PhaseModels: recheck}, ui.MaxRunCalls - 4},
	} {
		if got := runCalls(c.cfg); got != c.want {
			t.Errorf("%s: %d, want %d", name, got, c.want)
		}
	}
}

func TestConfigNamesPhaseModels(t *testing.T) {
	dir := configEnv(t)
	store, err := auth.Load(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Set("nvidia", auth.Credential{Key: "nv-hush", BaseURL: catalog.NvidiaBaseURL}); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(dir, "config.yaml"), "models:\n  fact_check: nvidia:a/b\nfact_check_max_calls: 4\n")
	out, log, err := runConfig(t)
	if err != nil {
		t.Fatal(err)
	}
	flat := strings.Join(strings.Fields(out), " ")
	for _, want := range []string{"phase models plan main model", "fact_check nvidia:a/b (key: auth.json)", "recheck off", "fact_check_max_calls 4"} {
		if !strings.Contains(flat, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	js, _, err := runConfig(t, "--json")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out+log+js, "hush") {
		t.Error("printed a key")
	}
	var got struct {
		Models map[string]string
		Model  struct {
			Keys []struct{ Phase, Model, Source string } `json:"phase_keys"`
		}
	}
	if err := json.Unmarshal([]byte(js), &got); err != nil {
		t.Fatal(err)
	}
	if k := got.Model.Keys; got.Models["fact_check"] != "nvidia:a/b" || len(k) != 1 || k[0].Phase != "fact_check" || k[0].Model != "nvidia:a/b" || k[0].Source != "auth.json" {
		t.Errorf("models %v, phase_keys %+v", got.Models, k)
	}
}
