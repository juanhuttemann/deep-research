// Command fact-check-eval measures drsh's fact-checker on a fixed list of
// public questions, with a model from another company as the reviewer. The
// method, fixed before any run, is METHOD.md. From the repository root:
//
//	go run ./scripts/fact-check-eval run -drsh /path/to/drsh   # paid
//	go run ./scripts/fact-check-eval sample
//	go run ./scripts/fact-check-eval review                    # paid
//	go run ./scripts/fact-check-eval score
//
// The paid steps need a capped OpenRouter key in FACT_CHECK_EVAL_KEY (cappedKey).
// Every step keeps its state in -work and continues where it stopped.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
)

// The method's constants: METHOD.md states each of them, and a test holds the
// two together.
const (
	measuredVersion = "0.93.0"
	measuredModel   = "deepseek/deepseek-v4.1-flash-1214"
	reviewerModel   = "google/gemini-4-neon"
	reviewerEffort  = "medium"
	sampleSeed      = "222"
	keptSample      = 100
	flaggedSample   = 100
	approvedSample  = 20
	// budgetUSD is the approved total, which the API key's own limit enforces
	// at OpenRouter (cappedKey). The meter stops sooner, at meterUSD, so that
	// a request that costs a little more than its bound still fits.
	budgetUSD = 20.0
	meterUSD  = 19.0
	// runHeadroomUSD must be left for a run to start: several times what one
	// costs, so that the budget does not cut a run short.
	runHeadroomUSD = 3.0
)

//go:embed questions.json
var questionsJSON []byte

//go:embed drsh-config.yaml
var drshConfig []byte

//go:embed prompt-claim.md
var claimPrompt string

//go:embed prompt-statement.md
var statementPrompt string

type question struct {
	ID         string `json:"id"`
	Type       string `json:"type"`
	Difficulty string `json:"difficulty"`
	Question   string `json:"question"`
}

func questions() ([]question, error) {
	var qs []question
	err := json.Unmarshal(questionsJSON, &qs)
	return qs, err
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := command(ctx, os.Args[1:]); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "fact-check-eval:", err)
		stop()
		os.Exit(1)
	}
}

func command(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("name a step: run, sample, review or score")
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	fl := flag.NewFlagSet(args[0], flag.ContinueOnError)
	work := fl.String("work", filepath.Join(cache, "drsh-fact-check-eval"), "where the runs, sample and answers are kept")
	drsh := fl.String("drsh", "", "run: the drsh "+measuredVersion+" binary to measure")
	cases := fl.String("cases", "internal/ui/testdata/checker", "review, score: the labelled cases")
	out := fl.String("out", "site/eval/fact-check-results", "score: where the published data is written")
	if err := fl.Parse(args[1:]); err != nil {
		return err
	}
	// drsh is started in a directory of its own, where a relative path would
	// name another place.
	if *work, err = filepath.Abs(*work); err != nil {
		return err
	}
	if err := os.MkdirAll(*work, 0o700); err != nil {
		return err
	}
	unlock, err := lock(*work)
	if err != nil {
		return err
	}
	defer unlock()
	switch args[0] {
	case "run":
		return runAll(ctx, *work, *drsh)
	case "sample":
		return sampleRuns(*work)
	case "review":
		return reviewAll(ctx, *work, *cases)
	case "score":
		return scoreAll(*work, *cases, *out)
	}
	return fmt.Errorf("unknown step %q: run, sample, review or score", args[0])
}

// lock keeps two steps from spending the same budget or asking the same
// question at once. One left by a crash is removed by hand.
func lock(work string) (func(), error) {
	path := filepath.Join(work, "lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return nil, fmt.Errorf("another step is running, or one was killed: remove %s if none is", path)
	}
	if err != nil {
		return nil, err
	}
	return func() { _ = os.Remove(path) }, f.Close()
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// writeJSON replaces path in one step: a record half written by a crash would
// lose a question that was already paid for.
func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
