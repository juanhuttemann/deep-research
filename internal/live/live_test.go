package live

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func startSpool(t *testing.T, dir string, m Manifest) *Spool {
	t.Helper()
	s, err := Start(dir, m)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	return s
}

func TestStartListsTheRunAsLiveUntilClose(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "live")
	reports := t.TempDir()
	s := startSpool(t, dir, Manifest{Reports: reports, Question: "how do tides work"})
	if _, err := s.Write([]byte(`{"type":"phase"}` + "\n")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	got, err := List(dir)
	if err != nil || len(got) != 1 {
		t.Fatalf("List = %v, %v; want one run", got, err)
	}
	e := got[0]
	if e.ID != s.ID() || !e.Live || e.Question != "how do tides work" || e.Reports != reports || e.PID != os.Getpid() {
		t.Fatalf("entry = %+v", e)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if Live(dir, s.ID()) {
		t.Fatalf("run still live after Close")
	}
	f, err := Events(dir, s.ID())
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	defer func() { _ = f.Close() }()
	data, _ := io.ReadAll(f)
	if string(data) != `{"type":"phase"}`+"\n" {
		t.Fatalf("events = %q", data)
	}
	wantPrivate(t, filepath.Join(dir, s.ID()+".json"))
}

// wantPrivate checks that only its owner may read the file at path. Windows
// goes by the folder's ACL, and Go reports no Unix mode bits there.
func wantPrivate(t *testing.T, path string) {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("%s has mode %v; want a private file", path, fi.Mode())
	}
}

func TestStartMakesARelativeReportsFolderAbsolute(t *testing.T) {
	dir := t.TempDir()
	s := startSpool(t, dir, Manifest{Reports: "reports"})
	defer func() { _ = s.Close() }()
	e, err := Find(dir, s.ID())
	if err != nil || !filepath.IsAbs(e.Reports) {
		t.Fatalf("Find = %+v, %v; want an absolute reports folder", e, err)
	}
}

func TestPruneDeletesOnlyOldEndedRuns(t *testing.T) {
	dir := t.TempDir()
	ended := startSpool(t, dir, Manifest{Reports: t.TempDir()})
	_ = ended.Close()
	running := startSpool(t, dir, Manifest{Reports: t.TempDir()})
	defer func() { _ = running.Close() }()
	recent := startSpool(t, dir, Manifest{Reports: t.TempDir()})
	_ = recent.Close()
	old := time.Now().Add(-2 * PruneAge)
	for _, id := range []string{ended.ID(), running.ID()} {
		if err := os.Chtimes(filepath.Join(dir, id+".jsonl"), old, old); err != nil {
			t.Fatal(err)
		}
	}
	Prune(dir, time.Now(), PruneAge)
	for _, id := range []string{ended.ID() + ".json", ended.ID() + ".jsonl", ended.ID() + ".lock"} {
		if _, err := os.Stat(filepath.Join(dir, id)); !os.IsNotExist(err) {
			t.Errorf("%s kept: %v", id, err)
		}
	}
	for _, id := range []string{running.ID(), recent.ID()} {
		if _, err := Find(dir, id); err != nil {
			t.Errorf("run %s pruned: %v", id, err)
		}
	}
}

func TestFindRefusesAManifestNotWrittenByTheSpool(t *testing.T) {
	dir := t.TempDir()
	id := "0123456789abcdef0123456789abcdef"
	for name, body := range map[string]string{
		id + ".json":  `{"id":"` + id + `","reports":"relative/dir"}`,
		id + ".jsonl": "",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Find(dir, id); err == nil {
		t.Fatalf("Find took a manifest with a relative reports folder")
	}
	for _, bad := range []string{"../x", "ABC", "", id + "/.."} {
		if _, err := Find(dir, bad); err == nil {
			t.Errorf("Find(%q) succeeded", bad)
		}
	}
}

func TestListOfAMissingFolderIsEmpty(t *testing.T) {
	got, err := List(filepath.Join(t.TempDir(), "none"))
	if err != nil || len(got) != 0 {
		t.Fatalf("List = %v, %v", got, err)
	}
}
