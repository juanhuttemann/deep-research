package kb

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// decodeRunReads reads a RunReads written as itself.
func decodeRunReads(b []byte) (RunReads, error) {
	var r RunReads
	if err := json.Unmarshal(b, &r); err != nil {
		return r, Rejected(SkipInvalidJSON, err)
	}
	if r.Reads == nil {
		return r, ErrIgnored
	}
	return r, nil
}

func saveReads(t *testing.T, root, name string, r RunReads) {
	t.Helper()
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, name), b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func mayDay(n int) time.Time { return time.Date(2026, 5, n, 12, 0, 0, 0, time.UTC) }

func failed(url, code string) PageRead { return PageRead{URL: url, Code: code} }

func TestDomainsAddsUpFailuresAndNamesTheFix(t *testing.T) {
	root := t.TempDir()
	saveReads(t, root, "a.json", RunReads{RunDate: mayDay(1), Papers: PaperCounts{FullText: 1, AbstractOnly: 2}, Reads: []PageRead{
		failed("https://www.wall.example/1", "403"), failed("https://wall.example/2", "challenge"), {URL: "https://wall.example/3", Read: true},
		failed("https://app.example/1", "empty"), failed("https://app.example/2", "empty"), failed("https://app.example/gone", "404"),
		failed("https://docs.example/1.pdf", "scrape_failed"), failed("https://docs.example/2.PDF?x=1", "empty"), failed("https://docs.example/3.pdf", "500"),
		// Read on a second try, and one failure: neither lists its site.
		failed("https://slow.example/1", "timeout"), failed("https://slow.example/2", "timeout"), {URL: "https://slow.example/2", Read: true},
		failed("https://robots.example/1", "robots"), failed("https://robots.example/2", "robots"),
	}})
	saveReads(t, root, "b.json", RunReads{RunDate: mayDay(9), Papers: PaperCounts{NotAccessible: 1}, Reads: []PageRead{
		failed("https://wall.example/1", ""),
	}})
	saveReads(t, root, "ignored.json", RunReads{RunDate: mayDay(9)})
	if err := os.WriteFile(filepath.Join(root, "broken.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := Base{Root: root}.Domains(context.Background(), decodeRunReads, time.Time{}, time.Time{}, 10)
	if err != nil {
		t.Fatal(err)
	}
	want := []Domain{
		{Domain: "docs.example", Runs: 1, Pages: 3, Failed: 3, FailureRate: 1,
			Reasons: []Reason{{"500", 1}, {"empty", 1}, {"scrape_failed", 1}}, Fixes: []Fix{{FixLiteParse, 2}}},
		{Domain: "wall.example", Runs: 2, Pages: 4, Read: 1, Failed: 3, FailureRate: 0.75,
			Reasons: []Reason{{"403", 1}, {"challenge", 1}, {ReasonUnknown, 1}}, Fixes: []Fix{{FixScraper, 2}}},
		{Domain: "app.example", Runs: 1, Pages: 3, Failed: 2, Gone: 1, FailureRate: 2.0 / 3,
			Reasons: []Reason{{"empty", 2}, {"404", 1}}, Fixes: []Fix{{FixBrowser, 2}}},
	}
	if !reflect.DeepEqual(res.Domains, want) {
		t.Errorf("domains:\n%+v\nwant\n%+v", res.Domains, want)
	}
	if res.Total != 3 || res.Sites != 5 || res.Runs != 2 || res.Papers != (PaperCounts{1, 2, 1}) || res.Unread != 1 {
		t.Errorf("total %d, sites %d, runs %d, papers %+v, unread %d", res.Total, res.Sites, res.Runs, res.Papers, res.Unread)
	}

	res, err = Base{Root: root}.Domains(context.Background(), decodeRunReads, mayDay(1), mayDay(2), 1)
	if err != nil {
		t.Fatal(err)
	}
	if res.Runs != 1 || res.Total != 3 || len(res.Domains) != 1 {
		t.Errorf("one run in the period, one site asked for: runs %d, total %d, %d listed", res.Runs, res.Total, len(res.Domains))
	}
}

func TestDomainsOfNoRuns(t *testing.T) {
	res, err := Base{Root: filepath.Join(t.TempDir(), "none")}.Domains(context.Background(), decodeRunReads, time.Time{}, time.Time{}, 10)
	if err != nil || res.Runs != 0 || res.Domains == nil {
		t.Errorf("res %+v, err %v", res, err)
	}
	root := t.TempDir()
	saveReads(t, root, "a.json", RunReads{RunDate: mayDay(1), Reads: []PageRead{}})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := (Base{Root: root}).Domains(ctx, decodeRunReads, time.Time{}, time.Time{}, 10); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want the cancel", err)
	}
}
