package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

// The page's apply button makes the same two writes as /save, and another
// server on the directory does not see this one's own lock. The chat log is
// held here, so the note waits with the revision already saved.
func TestAnApplyHoldsOffAnotherServersDelete(t *testing.T) {
	_, root, run, del := deletePage(t)
	dir := root.Name()
	url, _ := toolProvider(t,
		[2]string{"edit_report", `{"edits":[{"find":"Barnacles first.","with":"Limpets first."}]}`},
		[2]string{"", "Here is the edit."})
	d := Deps{Config: config.Config{Config: agent.Config{OpenAIAPIKey: "k", OpenAIBaseURL: url, OpenAIModel: "m", ModelCallTimeout: 10 * time.Second}}}
	page := newWebTalks(func() (Deps, error) { return d, nil }, dir, io.Discard)
	_, got, _, err := page.ask(context.Background(), run, nil, nil, "", "Say limpets")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, run)
	log, err := os.Open(ui.ChatLog(path))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	if err := unix.Flock(int(log.Fd()), unix.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	applied := make(chan error, 1)
	go func() {
		_, _, err := page.edit(context.Background(), run, nil, "save", got.(outcomePage).Proposal)
		applied <- err
	}()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		_, locked := os.Stat(ui.EditsPath(path) + ".lock")
		if e, err := ui.LoadEdits(path); err == nil && e.Active() != nil && os.IsNotExist(locked) {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the revision was never saved")
		}
	}
	err = del("", time.Time{})
	_ = unix.Flock(int(log.Fd()), unix.LOCK_UN)
	wantConflict(t, "while the apply is noted", err)
	if err := <-applied; err != nil {
		t.Fatal(err)
	}
	if err := del("", time.Time{}); err != nil {
		t.Errorf("delete after the apply: %v", err)
	}
}
