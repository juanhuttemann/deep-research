package ui

// Spending tests that need a real terminal: a pseudo-terminal from
// openPTY, which is Linux-only (see term_unix_test.go).

import (
	"bytes"
	"context"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// heldResearch's planner spends, as a priced one does, where the frame
// takes no usage, and its searches hold until their context ends, so the
// live frame is up with no model call answered.
type heldResearch struct{ *spender }

func (h heldResearch) Plan(ctx context.Context, q string, b agent.Breadth, r []agent.Clarification) (agent.Outline, error) {
	h.spent.Tokens += 1550
	h.spent.CostUSD += 0.75
	return h.spender.Plan(ctx, q, b, r)
}

func (h heldResearch) ResearchDetail(ctx context.Context, q string, d []string) (*agent.ResearchDetail, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func (h heldResearch) Research(ctx context.Context, q string) ([]agent.Finding, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// The live frame's footer starts from what the plan made in this process
// spent, before any model answers in the research: the frame takes the
// usage only from then on.
func TestLiveFrameStartsFromThePlanningCost(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("NO_COLOR", "")
	master, slave := openPTY(t)
	if err := unix.IoctlSetWinsize(int(master.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 40, Col: 120}); err != nil {
		t.Skipf("TIOCSWINSZ: %v", err)
	}
	var mu sync.Mutex
	var screen bytes.Buffer
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := master.Read(buf)
			mu.Lock()
			screen.Write(buf[:n])
			mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	a := heldResearch{&spender{fakeAssistant: &fakeAssistant{}}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = Run(ctx, Options{Question: "q", Assistant: a, OutDir: t.TempDir(),
			Input: slave, Stdout: slave, Stderr: slave})
	}()
	// Enter at the brief, once it is up, starts the research.
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		mu.Lock()
		up := bytes.Contains(screen.Bytes(), []byte("RESEARCH BRIEF"))
		mu.Unlock()
		if up {
			time.Sleep(3 * keyPoll)
			_, _ = master.Write([]byte("\r"))
			break
		}
	}
	shown := false
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline) && !shown; time.Sleep(20 * time.Millisecond) {
		mu.Lock()
		shown = bytes.Contains(screen.Bytes(), []byte("~$0.75"))
		mu.Unlock()
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the run did not end on its context")
	}
	if !shown {
		mu.Lock()
		defer mu.Unlock()
		t.Errorf("the frame never showed the planning's cost before a model answered:\n%q", screen.String())
	}
}
