package cli

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// On a terminal it asks, and only y or yes deletes.
func TestDeleteAsksOnATerminal(t *testing.T) {
	for typed, deletes := range map[string]bool{"y\n": true, "YES\n": true, "\n": false, "n\n": false, "yeah\n": false, "\x04": false} {
		path := folderRun(t, t.TempDir(), "tides", time.Now())
		master, slave := openDoctorPTY(t)
		if _, err := master.WriteString(typed); err != nil {
			t.Fatal(err)
		}
		cmd := New(func() (Deps, error) { return Deps{}, nil })
		var out, errOut strings.Builder
		cmd.SetIn(slave)
		cmd.SetOut(&out)
		cmd.SetErr(&errOut)
		cmd.SetArgs([]string{"delete", path})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("%q: %v", typed, err)
		}
		asked := errOut.String()
		if !strings.Contains(asked, `"How do tide pools recover?"`) || !strings.Contains(asked, path+"? [y/N]") {
			t.Errorf("%q: asked %q, want the question and the path", typed, asked)
		}
		if deletes {
			assertNotExist(t, filepath.Dir(path))
			if out.String() != "deleted "+path+"\n" {
				t.Errorf("%q: printed %q", typed, out.String())
			}
			continue
		}
		wantKept(t, path)
		if out.String() != "" || !strings.HasSuffix(asked, "not deleted\n") {
			t.Errorf("%q: printed %q and %q", typed, out.String(), asked)
		}
	}
}
