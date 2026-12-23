package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/config"
)

// doctor --pdf reads the one PDF and asks neither the model nor the search,
// prints the start of its text with nothing in it that drives a terminal,
// and fails when the PDF cannot be read.
func TestDoctorPDFReadsOnePDFAlone(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("doctor --pdf called %s", r.URL)
	}))
	defer other.Close()
	text := "\x1b[2JTitle\u202e\n\n \n" + strings.Repeat("é", 150) + strings.Repeat("\nline", 20)
	broken := false
	fc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if broken {
			http.Error(w, "no\x1b[2J", http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"markdown": text}})
	}))
	defer fc.Close()
	deps := Deps{Config: config.Config{Config: agent.Config{OpenAIAPIKey: "k", OpenAIBaseURL: other.URL, OpenAIModel: "m",
		SearXNGURL: other.URL, FirecrawlURL: fc.URL, ModelCallTimeout: time.Second}}}
	run := func(args ...string) (string, error) {
		cmd := New(func() (Deps, error) { return deps, nil })
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(io.Discard)
		cmd.SetArgs(append([]string{"doctor"}, args...))
		err := cmd.Execute()
		return out.String(), err
	}
	const u = "https://docs.example/widget.pdf"
	got, err := run("--pdf", u)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
	if len(lines) != 11 || !strings.HasPrefix(lines[0], "✓ pdf      firecrawl read it: ") || lines[1] != "  [2JTitle" ||
		lines[2] != "  "+strings.Repeat("é", 99)+"…" || lines[3] != "  line" {
		t.Errorf("doctor --pdf printed:\n%q", got)
	}
	broken = true
	if got, err = run("--pdf", u); err == nil || !strings.HasPrefix(got, "✗ pdf ") || strings.Contains(got, "\x1b") {
		t.Errorf("an unreadable PDF: err = %v, printed %q", err, got)
	}
	for _, args := range [][]string{
		{"--pdf", ""}, {"--pdf", "./widget.pdf"}, {"--pdf", "file:///widget.pdf"},
		{"--pdf", u, "--only", "search"}, {"--pdf", u, "--domains", "go.dev"},
	} {
		if got, err := run(args...); err == nil || strings.Contains(got, "pdf      ") {
			t.Errorf("%v: err = %v, printed %q", args, err, got)
		}
	}
}
