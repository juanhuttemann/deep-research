package cli

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestDemoMatchesSampleReport pins that the embedded sample stays identical
// to the checked-in mixture-of-experts example.
func TestDemoMatchesSampleReport(t *testing.T) {
	got, err := demoBytes()
	if err != nil {
		t.Fatalf("demoBytes: %v", err)
	}
	want, err := os.ReadFile(filepath.Join("..", "..", "site", "examples", "moe", "report.json"))
	if err != nil {
		t.Fatalf("read sample: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("internal/cli/demo.json.gz differs from site/examples/moe/report.json; regenerate with gzip -n -9 -c site/examples/moe/report.json > internal/cli/demo.json.gz")
	}
}

func TestDemoPrintsReportOffline(t *testing.T) {
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", t.TempDir())
	root := New(func() (Deps, error) {
		t.Fatal("demo must not load configuration")
		return Deps{}, nil
	})
	var out, errBuf bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errBuf)
	root.SetArgs([]string{"demo", "--no-color"})
	if err := root.Execute(); err != nil {
		t.Fatalf("demo: %v", err)
	}
	got := out.String()
	for _, want := range []string{
		"# Mixture-of-Experts Inference Cost and Quantization",
		"## Answer",
		"Fact-check:",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("demo output missing %q", want)
		}
	}
}

func TestDemoAuditOffline(t *testing.T) {
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", t.TempDir())
	root := New(func() (Deps, error) {
		t.Fatal("demo --audit must not load configuration")
		return Deps{}, nil
	})
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"demo", "--audit", "--no-color", "--claims", "supported", "--sources", "cited"})
	if err := root.Execute(); err != nil {
		t.Fatalf("demo --audit: %v", err)
	}
	got := out.String()
	for _, want := range []string{
		"AUDIT",
		"Mixture-of-Experts Inference Cost and Quantization",
		"33/33 claims supported",
		"CLAIMS",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("demo --audit output missing %q", want)
		}
	}
}

func TestDemoFlagValidation(t *testing.T) {
	cases := [][]string{
		{"demo", "--audit", "--serve"},
		{"demo", "--claims", "unconfirmed"},
		{"demo", "--sources", "unread"},
		{"demo", "--addr", "127.0.0.1:0"},
		{"demo", "--no-open"},
		{"demo", "extra"},
	}
	for _, args := range cases {
		root := New(func() (Deps, error) { return Deps{}, nil })
		root.SetOut(&bytes.Buffer{})
		root.SetErr(&bytes.Buffer{})
		root.SetArgs(args)
		if err := root.Execute(); err == nil {
			t.Errorf("args %v: expected error, got nil", args)
		}
	}
}

func TestDemoServeOffline(t *testing.T) {
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	root := New(func() (Deps, error) {
		t.Fatal("demo --serve must not load configuration")
		return Deps{}, nil
	})
	var errBuf lockedBuffer
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&errBuf)
	root.SetArgs([]string{"demo", "--serve", "--addr", "127.0.0.1:0", "--no-open", "--no-color"})

	done := make(chan error, 1)
	go func() {
		done <- root.ExecuteContext(ctx)
	}()

	var base string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for line := range strings.SplitSeq(errBuf.String(), "\n") {
			if _, after, ok := strings.Cut(line, "http://localhost:"); ok {
				if url, _, ok := strings.Cut(after, "/?"); ok {
					base = "http://localhost:" + url
					break
				}
			}
		}
		if base != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if base == "" {
		cancel()
		t.Fatalf("demo --serve never printed URL; stderr:\n%s", errBuf.String())
	}

	resp, err := http.Get(base + "/api/runs")
	if err != nil {
		cancel()
		t.Fatalf("GET /api/runs: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		cancel()
		t.Fatalf("GET /api/runs status = %d", resp.StatusCode)
	}
	var body bytes.Buffer
	_, _ = body.ReadFrom(resp.Body)
	if !strings.Contains(body.String(), "mixture-of-experts") {
		cancel()
		t.Fatalf("GET /api/runs = %s, want mixture-of-experts", body.String())
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("demo --serve exit: %v", err)
	}
}
