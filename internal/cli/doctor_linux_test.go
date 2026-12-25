//go:build linux

// openPTY uses Linux's /dev/pts ioctls (TIOCSPTLCK, TIOCGPTN), which darwin
// and the BSDs do not define.

package cli

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/config"
)

func openDoctorPTY(t *testing.T) (master, slave *os.File) {
	t.Helper()
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Skipf("no /dev/ptmx: %v", err)
	}
	t.Cleanup(func() { _ = m.Close() })

	if err := unix.IoctlSetPointerInt(int(m.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Skipf("TIOCSPTLCK: %v", err)
	}
	n, err := unix.IoctlGetInt(int(m.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Skipf("TIOCGPTN: %v", err)
	}
	s, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("open slave: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := unix.IoctlSetWinsize(int(m.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 24, Col: 80}); err != nil {
		t.Skipf("TIOCSWINSZ: %v", err)
	}
	return m, s
}

func TestDoctorSpinnerOnPTYAndSuppression(t *testing.T) {
	t.Run("animates on a real TTY and erases on stop", func(t *testing.T) {
		t.Setenv("TERM", "xterm-256color")
		t.Setenv("NO_COLOR", "")
		t.Setenv("DEEP_RESEARCH_CONFIG_DIR", t.TempDir())

		master, slave := openDoctorPTY(t)
		provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = fmt.Fprint(w, `{"data":[]}`)
		}))
		defer provider.Close()
		sx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Pause slightly longer than one spinner tick so the active step
			// paints onto the PTY before the probe completes.
			time.Sleep(180 * time.Millisecond)
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"results":[{"title":"a","url":"https://a.example","content":"x"}]}`)
		}))
		defer sx.Close()

		deps := Deps{Config: config.Config{Config: agent.Config{
			OpenAIAPIKey: "k", OpenAIBaseURL: provider.URL, OpenAIModel: "m",
			SearXNGURL: sx.URL, ModelCallTimeout: time.Second, Scraper: "none",
		}}}
		cmd := New(func() (Deps, error) { return deps, nil })
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(slave)
		cmd.SetArgs([]string{"doctor"})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("doctor: %v", err)
		}

		if err := master.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
			t.Skipf("SetReadDeadline: %v", err)
		}
		var captured []byte
		buf := make([]byte, 4096)
		for !bytes.HasSuffix(captured, []byte("\r\x1b[0K")) {
			n, err := master.Read(buf)
			if err != nil {
				t.Fatalf("read PTY (%q): %v", captured, err)
			}
			captured = append(captured, buf[:n]...)
		}
		got := string(captured)
		if !strings.Contains(got, "drsh doctor") || !strings.Contains(got, "checking search") {
			t.Errorf("PTY stderr did not show doctor search step: %q", got)
		}
	})

	t.Run("silent with --json", func(t *testing.T) {
		t.Setenv("TERM", "xterm-256color")
		t.Setenv("NO_COLOR", "")
		master, slave := openDoctorPTY(t)
		cmd := New(func() (Deps, error) {
			return Deps{Config: config.Config{Config: agent.Config{SearchEngine: "off"}}}, nil
		})
		cmd.SetOut(io.Discard)
		cmd.SetErr(slave)
		cmd.SetArgs([]string{"doctor", "--only", "search", "--json"})
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		_ = slave.Close()
		if got, _ := io.ReadAll(master); len(got) != 0 {
			t.Errorf("--json drew on stderr: %q", got)
		}
	})

	for _, tc := range []struct {
		name    string
		term    string
		noColor string
	}{
		{name: "TERM=dumb", term: "dumb", noColor: ""},
		{name: "NO_COLOR", term: "xterm-256color", noColor: "1"},
	} {
		t.Run("silent under "+tc.name, func(t *testing.T) {
			t.Setenv("TERM", tc.term)
			t.Setenv("NO_COLOR", tc.noColor)

			master, slave := openDoctorPTY(t)
			progress, stop := doctorSpinner(slave)
			progress("checking search")
			stop()
			_ = slave.Close()

			got, _ := io.ReadAll(master)
			if len(got) != 0 {
				t.Errorf("%s: expected silent stderr, got %q", tc.name, got)
			}
		})
	}

	t.Run("silent on os.Pipe", func(t *testing.T) {
		t.Setenv("TERM", "xterm-256color")
		t.Setenv("NO_COLOR", "")

		rd, wr, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rd.Close() }()

		progress, stop := doctorSpinner(wr)
		progress("checking search")
		stop()
		_ = wr.Close()

		got, err := io.ReadAll(rd)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 0 {
			t.Errorf("pipe: expected silent stderr, got %q", got)
		}
	})
}
