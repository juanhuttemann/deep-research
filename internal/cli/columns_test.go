package cli

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/replay"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

func specOf(t *testing.T, base ui.ReportSpec, args ...string) (ui.ReportSpec, error) {
	t.Helper()
	cmd := New(func() (Deps, error) { return Deps{}, nil })
	if err := cmd.ParseFlags(args); err != nil {
		t.Fatal(err)
	}
	return reportSpec(cmd, base)
}

// --columns chooses the table format, over a configured one, and refuses a
// flag beside it that has no table.
func TestColumnsFlag(t *testing.T) {
	table := ui.ReportSpec{Format: "table", Columns: "Price,Top heat"}
	for name, tc := range map[string]struct {
		base ui.ReportSpec
		args []string
		want ui.ReportSpec
		err  string
	}{
		"alone":          {args: []string{"--columns", " Price, Top  heat,,price"}, want: table},
		"over config":    {base: ui.ReportSpec{Format: "brief", Tables: "none"}, args: []string{"--columns", "Price,Top heat"}, want: table},
		"with its own":   {args: []string{"--columns", "Price,Top heat", "--format", "table"}, want: table},
		"run's kept":     {base: table, args: []string{"--words", "0"}, want: table},
		"emptied":        {base: table, args: []string{"--columns", ""}, want: ui.ReportSpec{Format: "table"}},
		"other format":   {args: []string{"--columns", "Price", "--format", "brief"}, err: "--format table"},
		"named standard": {args: []string{"--columns", "Price", "--format", "standard"}, err: "--format table"},
		"no tables":      {args: []string{"--columns", "Price", "--tables", "none"}, err: "--tables none"},
		"too many":       {args: []string{"--columns", "a,b,c,d,e,f,g,h,i"}, err: "at most 8"},
		"too long":       {args: []string{"--columns", strings.Repeat("x", 61)}, err: "longer than 60"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := specOf(t, tc.base, tc.args...)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Errorf("err = %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Errorf("got %+v, %v; want %+v", got, err, tc.want)
			}
		})
	}
	// Another format keeps the columns and has no table.
	if cs := (ui.ReportSpec{Format: "brief", Columns: "Price"}).TableColumns(); cs != nil {
		t.Errorf("a brief report has columns %q", cs)
	}
}

func TestExportCommandWritesCSV(t *testing.T) {
	exportEnv(t)
	path, _, _ := checkedRun(t, func(m *ui.Meta) {
		m.ReportSpec = ui.ReportSpec{Format: "table"}
		m.Analysis.Claims = []agent.Claim{{ID: "c1", Text: "Acme is fast", Option: "Acme", Criterion: "Speed", Status: "supported", Sources: []string{"https://a.example/"}}}
	})
	file := filepath.Join(t.TempDir(), "out", "acme.csv")
	out, _, err := exportOn(t, path, "--csv", file)
	if err != nil || out != file+"\n" {
		t.Fatalf("stdout = %q, err = %v", out, err)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(strings.NewReader(string(data))).ReadAll()
	if err != nil || len(rows) != 2 || strings.Join(rows[1], "|") != "Acme|Acme is fast|supported|c1|https://a.example/" {
		t.Errorf("rows = %q, %v", rows, err)
	}
	if out, _, err := exportOn(t, path, "--csv="); err == nil || out != "" {
		t.Errorf("--csv=: stdout = %q, err = %v; want a refusal", out, err)
	}
	standard, _, _ := checkedRun(t, nil)
	if _, _, err := exportOn(t, standard, "--csv", file); err == nil || !strings.Contains(err.Error(), "--format table") {
		t.Errorf("a run in another format: %v", err)
	}
}

// tableCounter is the stub counting the calls that write a report or an answer.
type tableCounter struct {
	stub
	calls *int
}

func (c tableCounter) Answer(ctx context.Context, p string) (*agent.Summary, error) {
	*c.calls++
	return c.stub.Answer(ctx, p)
}

func (c tableCounter) Summarize(ctx context.Context, p string) (*agent.Summary, error) {
	*c.calls++
	return c.stub.Summarize(ctx, p)
}

func modeTrace(t *testing.T, dir, name string, instant bool) string {
	t.Helper()
	mode := "quick"
	if instant {
		mode = "instant"
	}
	tr := replay.Trace{Version: 1, Question: "q", Mode: mode, Sources: 1, Instant: instant, NoFollowUps: true, Plan: []agent.SubTopic{{ID: "1", Name: "q", Query: "q"}},
		Searches: []replay.Search{{Query: "q", Result: &agent.ResearchDetail{Findings: []agent.Finding{{Query: "q", Title: "T", URL: "https://a.example/", Content: "q", Status: "ok"}}}}}}
	data, err := json.Marshal(tr)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name+".trace.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// Replayed at another --mode, an instant run is still instant: its --columns
// were dropped without a word, and the answer call spent.
func TestColumnsNeedACheckedRun(t *testing.T) {
	dir := t.TempDir()
	instant, checked := modeTrace(t, dir, "instant", true), modeTrace(t, dir, "checked", false)
	for name, tc := range map[string]struct {
		args []string
		err  string
	}{
		"instant run":                   {[]string{"-p", "q", "--mode", "instant"}, "an instant run has no table"},
		"instant trace":                 {[]string{"--replay", instant}, "the replayed run is instant"},
		"instant trace at quick":        {[]string{"--replay", instant, "--mode", "quick"}, "the replayed run is instant"},
		"checked trace":                 {[]string{"--replay", checked}, ""},
		"checked trace at mode instant": {[]string{"--replay", checked, "--mode", "instant"}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			calls, out := 0, t.TempDir()
			_, err := runCLI(t, out, tableCounter{calls: &calls}, append(tc.args, "--columns", "Price", "--silent", "--reports", out)...)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) || calls != 0 {
					t.Errorf("err = %v after %d calls, want %q after none", err, calls, tc.err)
				}
				return
			}
			if err != nil || calls != 1 {
				t.Fatalf("%d calls, %v", calls, err)
			}
			assertPriceTable(t, out)
		})
	}
}

func assertPriceTable(t *testing.T, out string) {
	t.Helper()
	runs, _ := filepath.Glob(filepath.Join(out, "replay", "*.json"))
	if len(runs) != 1 {
		t.Fatalf("saved %q", runs)
	}
	if m, err := ui.LoadMeta(runs[0]); err != nil || m.Table == nil || !slices.Equal(m.Table.Columns, []string{"Price"}) || !strings.Contains(m.Report, "| Option | Price |") {
		t.Errorf("%v: %+v", err, m)
	}
}
