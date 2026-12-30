package main

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The built binary speaks MCP on its real stdin and stdout, with nothing else
// written there, and ends when its client closes stdin or signals it, though
// a read of stdin is still out.
func TestMCPOverStdio(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "drsh")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	for _, how := range []string{"disconnect", "signal"} {
		t.Run(how, func(t *testing.T) {
			if how == "signal" && runtime.GOOS == "windows" {
				t.Skip("Windows has no SIGTERM to send")
			}
			cmd, stdin, stderr, s := startMCP(t, bin)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			tools, err := s.ListTools(ctx, nil)
			if err != nil || len(tools.Tools) != 8 {
				t.Fatalf("tools = %+v, %v", tools, err)
			}
			res, err := s.CallTool(ctx, &mcp.CallToolParams{Name: "research_list", Arguments: map[string]any{}})
			if err != nil || res.IsError {
				t.Fatalf("research_list with no runs yet: %+v, %v", res, err)
			}
			if how == "disconnect" {
				_ = stdin.Close()
			} else if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
			// The signal is the exit status, as for any run it stops.
			if err := waitFor(t, cmd); how == "disconnect" && err != nil {
				t.Errorf("drsh mcp ended with %v\n%s", err, stderr.String())
			}
		})
	}
}

func waitFor(t *testing.T, cmd *exec.Cmd) error {
	t.Helper()
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	select {
	case err := <-ended:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("drsh mcp did not end")
		return nil
	}
}

// startMCP starts bin's MCP server in an empty home and connects to it.
func startMCP(t *testing.T, bin string) (*exec.Cmd, io.Closer, *strings.Builder, *mcp.ClientSession) {
	t.Helper()
	home := t.TempDir()
	cmd := exec.Command(bin, "mcp")
	cmd.Dir = home
	cmd.Env = append(os.Environ(), "HOME="+home, "USERPROFILE="+home, "XDG_CACHE_HOME="+home, "LocalAppData="+home,
		"DEEP_RESEARCH_CONFIG_DIR="+home, "OPENAI_API_KEY=k", "OPENAI_BASE_URL=http://127.0.0.1:1")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	stdin, inErr := cmd.StdinPipe()
	stdout, outErr := cmd.StdoutPipe()
	if err := errors.Join(inErr, outErr); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).
		Connect(ctx, &mcp.IOTransport{Reader: io.NopCloser(stdout), Writer: stdin}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	return cmd, stdin, &stderr, s
}
