package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/juanhuttemann/deep-research/internal/ui"
)

// runRecord is a question's one launch of drsh. The first is final, whatever
// came of it.
type runRecord struct {
	question
	Started time.Time `json:"started,omitzero"`
	// Finished is zero for a launch whose end the script did not see.
	Finished time.Time `json:"finished,omitzero"`
	ExitCode int       `json:"exit_code"`
	// Report is the saved run's .json, relative to the work directory.
	Report string `json:"report,omitempty"`
}

func (r runRecord) launched() bool { return !r.Started.IsZero() }

func recordPath(work, id string) string { return filepath.Join(work, "runs", id, "record.json") }

func loadRecord(work string, q question) (runRecord, error) {
	rec := runRecord{question: q}
	err := readJSON(recordPath(work, q.ID), &rec)
	if errors.Is(err, fs.ErrNotExist) {
		return rec, nil
	}
	if err == nil && rec.question != q {
		return rec, fmt.Errorf("%s was run as another question: the list changed after the runs began", q.ID)
	}
	return rec, err
}

// launch runs drsh on one question, saving into dir, and returns its exit code.
type launch func(ctx context.Context, q question, dir string) (int, error)

func runAll(ctx context.Context, work, drsh string) error {
	if drsh == "" {
		return errors.New("-drsh names the binary to measure")
	}
	drsh, err := filepath.Abs(drsh)
	if err != nil {
		return err
	}
	out, err := exec.CommandContext(ctx, drsh, "--version").Output()
	if err != nil {
		return fmt.Errorf("%s --version: %w", drsh, err)
	}
	if v := strings.TrimPrefix(strings.TrimSpace(string(out)), "drsh version "); strings.TrimPrefix(v, "v") != measuredVersion {
		return fmt.Errorf("%s is %s, not %s", drsh, v, measuredVersion)
	}
	key, err := cappedKey(ctx)
	if err != nil {
		return err
	}
	m, err := openMeter(work, key, http.DefaultTransport)
	if err != nil {
		return err
	}
	start, err := drshLauncher(work, drsh, m, openRouterURL)
	if err != nil {
		return err
	}
	return runQuestions(ctx, work, m, start)
}

// drshLauncher runs the binary on a configuration and history of its own, so
// neither the maintainer's settings nor their saved research is part of the
// measurement. Its model calls go through the meter on drsh's bridge settings
// (harness, upstream_endpoint), with which it treats the endpoint as the
// upstream one and not as a local model server. It never holds the key.
func drshLauncher(work, drsh string, m *meter, upstream string) (launch, error) {
	conf := filepath.Join(work, "config")
	if err := os.MkdirAll(conf, 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(conf, "config.yaml"), drshConfig, 0o600); err != nil {
		return nil, err
	}
	env := append(cleanEnv(os.Environ()),
		"DEEP_RESEARCH_CONFIG_DIR="+conf,
		"DEEP_RESEARCH_DATA_FILE="+filepath.Join(work, "history.jsonl"),
		"DEEP_RESEARCH_HARNESS=fact-check-eval",
		"DEEP_RESEARCH_UPSTREAM_ENDPOINT="+upstream,
		"OPENAI_API_KEY=held-by-the-meter",
		"OPENAI_MODEL="+measuredModel)
	return func(ctx context.Context, q question, dir string) (int, error) {
		log, err := os.Create(filepath.Join(dir, "drsh.log"))
		if err != nil {
			return 0, err
		}
		defer func() { _ = log.Close() }()
		b, err := m.bridge(q.ID, upstream)
		if err != nil {
			return 0, err
		}
		defer b.Close()
		cmd := exec.CommandContext(ctx, drsh, "--mode", "standard", "--clarify=off", "--silent", "--reports", dir, "-p", q.Question)
		// Not the repository: drsh reads a .env where it is started.
		cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = dir, append(slices.Clone(env), "OPENAI_BASE_URL="+b.url), log, log
		cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
		cmd.WaitDelay = time.Minute
		err = cmd.Run()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode(), nil
		}
		return 0, err
	}, nil
}

// cleanEnv is env without what would change a run's settings.
func cleanEnv(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		for _, p := range []string{"FACT_CHECK_EVAL_", "DEEP_RESEARCH_", "OPENAI_", "OPENROUTER_", "ANTHROPIC_", "SEARXNG_", "DEGOOG_", "OPENSERP_",
			"FIRECRAWL_", "EXA_", "TAVILY_", "BRAVE_"} {
			if strings.HasPrefix(name, p) {
				return true
			}
		}
		return false
	})
}

// openRouterURL is replaced in tests.
var openRouterURL = "https://openrouter.ai/api/v1"

// keyEnv holds the OpenRouter key made for this measurement. It is not the
// one drsh is set up with, which has other uses and no limit to rely on.
const keyEnv = "FACT_CHECK_EVAL_KEY"

// cappedKey is that key, once OpenRouter says it holds the key to the budget:
// a limit on all it ever spends, not one that starts again each day. This is
// what enforces the budget if the meter's own bounds are wrong. The key is
// never printed or written to the work directory.
func cappedKey(ctx context.Context) (string, error) {
	key := os.Getenv(keyEnv)
	if key == "" {
		return "", fmt.Errorf("%s must hold an OpenRouter key with a total credit limit of at most $%.0f (https://openrouter.ai/settings/keys)", keyEnv, budgetUSD)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, openRouterURL+"/key", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("OpenRouter does not accept %s: HTTP %d", keyEnv, resp.StatusCode)
	}
	var got struct {
		Data struct {
			Limit *float64 `json:"limit"`
			Reset *string  `json:"limit_reset"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		return "", fmt.Errorf("reading the key's limit: %w", err)
	}
	if l := got.Data.Limit; l == nil || *l > budgetUSD || got.Data.Reset != nil && *got.Data.Reset != "" {
		return "", fmt.Errorf("the key in %s needs a credit limit of at most $%.0f that never resets", keyEnv, budgetUSD)
	}
	return key, nil
}

// runQuestions launches every question not launched yet, in order. It stops
// after one that saved no report: with one launch each, a service that is down
// would use up the whole list. Started again, it goes on with the next.
func runQuestions(ctx context.Context, work string, m *meter, start launch) error {
	qs, err := questions()
	if err != nil {
		return err
	}
	for _, q := range qs {
		rec, err := loadRecord(work, q)
		if err != nil {
			return err
		}
		if rec.launched() {
			fmt.Printf("%s already launched\n", q.ID)
			continue
		}
		if err := runOne(ctx, work, &rec, m, start); err != nil {
			return err
		}
	}
	return nil
}

func runOne(ctx context.Context, work string, rec *runRecord, m *meter, start launch) error {
	if spent := m.spent(""); spent+runHeadroomUSD > meterUSD {
		return fmt.Errorf("stopped before %s: $%.2f is spent, and a run starts only with $%.0f left of $%.0f", rec.ID, spent, runHeadroomUSD, meterUSD)
	}
	if err := m.stopped(); err != nil {
		return fmt.Errorf("stopped before %s: %w", rec.ID, err)
	}
	dir := runDir(work, rec.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// Recorded first: a launch the script does not see the end of counts too.
	rec.Started = time.Now().UTC()
	if err := writeJSON(recordPath(work, rec.ID), rec); err != nil {
		return err
	}
	code, err := start(ctx, rec.question, dir)
	if err := errors.Join(err, ctx.Err()); err != nil {
		return fmt.Errorf("%s was interrupted and will not be launched again: %w", rec.ID, err)
	}
	rec.Finished, rec.ExitCode = time.Now().UTC(), code
	if err := findReport(work, rec); err != nil {
		return err
	}
	if err := writeJSON(recordPath(work, rec.ID), rec); err != nil {
		return err
	}
	fmt.Printf("%s exit %d, report %q, $%.4f\n", rec.ID, code, rec.Report, m.spent(rec.ID))
	if err := m.stopped(); err != nil {
		return fmt.Errorf("stopped after %s: %w", rec.ID, err)
	}
	if rec.Report == "" {
		return fmt.Errorf("%s saved no report, see %s: once the cause is dealt with, run again to go on with the next question", rec.ID, filepath.Join(dir, "drsh.log"))
	}
	return nil
}

func runDir(work, id string) string { return filepath.Join(work, "runs", id, "run") }

// findReport sets the report the launch left, if any.
func findReport(work string, rec *runRecord) error {
	err := filepath.WalkDir(runDir(work, rec.ID), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !isReport(path) {
			return err
		}
		var m ui.Meta
		if err := readJSON(path, &m); err != nil {
			return err
		}
		if m.Question != rec.Question {
			return nil
		}
		rel, err := filepath.Rel(work, path)
		rec.Report = filepath.ToSlash(rel)
		return err
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil // interrupted before its directory was made
	}
	return err
}

func isReport(path string) bool {
	return strings.HasSuffix(path, ".json") && !strings.HasSuffix(path, ".partial.json") && !strings.HasSuffix(path, ".trace.json")
}
