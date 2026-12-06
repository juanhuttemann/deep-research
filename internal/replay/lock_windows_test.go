//go:build windows

package replay

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// On Windows, both terminal (CheckpointLocked) and web (CheckpointLockedInRoot)
// probes open the companion via os.Root.OpenFile (which sets FILE_SHARE_DELETE)
// so a concurrent probe never blocks companion cleanup during Discard or web
// DELETE.
func TestWindowsCleanupSucceedsWhileTerminalProbeHandleOpen(t *testing.T) {
	dir := t.TempDir()
	name := "win-probe.ab12.partial.json"
	path := filepath.Join(dir, name)
	body := `{"version":1,"question":"win","plan":[{"id":"1","name":"A"}]}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	lk, err := LockExistingCheckpoint(path)
	if err != nil {
		t.Fatalf("LockExistingCheckpoint: %v", err)
	}
	probeRoot, err := os.OpenRoot(dir)
	if err != nil {
		lk.Release()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = probeRoot.Close() })
	probe, err := openProbeFileInRoot(probeRoot, CheckpointLockName(name))
	if err != nil {
		lk.Release()
		t.Fatalf("openProbeFileInRoot: %v", err)
	}
	rec := Record(&live{}, "win", "standard", 0)
	rec.CheckpointWithLock(path, lk, nil)
	if err := rec.Discard(); err != nil {
		_ = probe.Close()
		t.Fatalf("Discard while probe handle open: %v", err)
	}
	_ = probe.Close()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("checkpoint remains after Discard: %v", err)
	}
	if _, err := os.Stat(CheckpointLockPath(path)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("companion lock remains after Discard with open probe: %v", err)
	}
}
