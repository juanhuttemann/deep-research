package kb

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func filtered(t *testing.T, root, q string, limit int, f Filter) *SearchResult {
	t.Helper()
	res, err := Base{Root: root, Decode: testDecode}.SearchFiltered(context.Background(), q, limit, f)
	if err != nil {
		t.Fatalf("search %q with %+v: %v", q, f, err)
	}
	return res
}

// bestURLs are the results' URLs in order, "" for a source without one.
func bestURLs(res *SearchResult) []string {
	urls := []string{}
	for _, g := range res.Results {
		u := ""
		if g.Best.URL != nil {
			u = *g.Best.URL
		}
		urls = append(urls, u)
	}
	return urls
}

const (
	lookAlike = "https://notrock.example/a"
	inPath    = "https://other.example/rock.example"
	snippet   = "https://docs.rock.example/b"
	uncited   = "https://rock.example/c"
	withPort  = "https://www.rock.example:8443/d"
	elsewhere = "https://sand.example/e"
	textless  = "https://rock.example/gabbro"
	unknown   = "https://rock.example/legacy"
	noURL     = ""
)

// filterRoot holds one run whose sources differ in site, citation and saved
// text, each with its own number of matches, so that they rank apart.
func filterRoot(t *testing.T) string {
	t.Helper()
	yes, no := true, false
	r := Record{Question: "q", RunDate: day(1), Pages: map[string]string{}}
	for i, c := range []Citation{
		{URL: lookAlike, Status: "ok", Cited: &no},
		{URL: inPath, Status: "ok", Cited: &no},
		{URL: snippet, Status: "degraded", Cited: &yes},
		{URL: uncited, Status: "ok", Cited: &no},
		{URL: withPort, Status: "ok", Cited: &yes},
		{URL: elsewhere, Status: "ok", Cited: &yes},
		{URL: unknown, Status: "ok"},
	} {
		r.Citations = append(r.Citations, c)
		r.Pages[c.URL] = strings.Repeat("gabbro ", 14-2*i) + strings.Repeat("filler ", 2*i)
	}
	r.Citations = append(r.Citations,
		Citation{Title: "gabbro notes", Cited: &yes},
		Citation{URL: textless, Status: "ok", Cited: &yes})
	root := t.TempDir()
	writeRun(t, filepath.Join(root, "a.json"), r)
	return root
}

func TestFiltersKeepTheRankingAndFillTheLimit(t *testing.T) {
	root := filterRoot(t)
	all := bestURLs(search(t, root, "gabbro", 50))
	if len(all) != 9 {
		t.Fatalf("unfiltered = %q, want all 9 sources", all)
	}
	rock := []string{"rock.example"}
	for _, c := range []struct {
		name string
		f    Filter
		want []string
	}{
		{"none", Filter{}, all},
		{"domain", Filter{Domains: rock}, []string{snippet, uncited, withPort, unknown, textless}},
		{"subdomain only", Filter{Domains: []string{"docs.rock.example"}}, []string{snippet}},
		{"two domains", Filter{Domains: []string{"docs.rock.example", "sand.example"}}, []string{snippet, elsewhere}},
		{"no such domain", Filter{Domains: []string{"clay.example"}}, nil},
		{"cited", Filter{Cited: true}, []string{snippet, withPort, elsewhere, textless, noURL}},
		{"full text", Filter{FullText: true}, []string{lookAlike, inPath, uncited, withPort, elsewhere, unknown}},
		{"domain and cited", Filter{Domains: rock, Cited: true}, []string{snippet, withPort, textless}},
		{"domain and full text", Filter{Domains: rock, FullText: true}, []string{uncited, withPort, unknown}},
		{"cited and full text", Filter{Cited: true, FullText: true}, []string{withPort, elsewhere}},
		{"all three", Filter{Domains: rock, Cited: true, FullText: true}, []string{withPort}},
	} {
		t.Run(c.name, func(t *testing.T) {
			// What passes, in the order the unfiltered search ranks it.
			want := []string{}
			for _, u := range all {
				if slices.Contains(c.want, u) {
					want = append(want, u)
				}
			}
			if len(c.want) > 0 && len(want) != len(c.want) {
				t.Fatalf("the unfiltered search lacks some of %q: %q", c.want, all)
			}
			if got := bestURLs(filtered(t, root, "gabbro", 50, c.f)); !slices.Equal(got, want) {
				t.Errorf("got %q, want %q", got, want)
			}
			// A limit cuts the pages that pass, not the ones ranked above them.
			for limit := 1; limit < len(want); limit++ {
				if got := bestURLs(filtered(t, root, "gabbro", limit, c.f)); !slices.Equal(got, want[:limit]) {
					t.Errorf("limit %d: got %q, want %q", limit, got, want[:limit])
				}
			}
		})
	}
}

// A page is found by the capture that passes, even when another of its
// captures ranks above it, and still lists that other one.
func TestFilterPicksTheBestCaptureAndListsTheOthers(t *testing.T) {
	root := t.TempDir()
	const url = "https://rock.example/schist"
	yes, no := true, false
	cited := run("q1", day(1), "schist forms under pressure", url)
	cited.Citations[0].Cited = &yes
	newer := run("q2", day(2), "schist forms under pressure", url)
	newer.Citations[0].Cited = &no
	writeRun(t, filepath.Join(root, "cited.json"), cited)
	writeRun(t, filepath.Join(root, "newer.json"), newer)

	if got := search(t, root, "schist", 10).Results[0].Best.Run.Path; got != "newer.json" {
		t.Fatalf("unfiltered best = %s, want the newer run", got)
	}
	res := filtered(t, root, "schist", 10, Filter{Cited: true})
	if len(res.Results) != 1 {
		t.Fatalf("got %d results, want 1", len(res.Results))
	}
	g := res.Results[0]
	if g.Best.Run.Path != "cited.json" || g.CapturesTotal != 2 || len(g.Others) != 1 ||
		g.Others[0].Path != "newer.json" || !g.Others[0].Matched {
		t.Errorf("group = %+v", g)
	}
}

// The bounds are times, not the text the index keeps, which the zone a run
// recorded changes: "2026-01-02T01:..+05:00" is before "2026-01-01T22:..Z".
func TestFilterByRunDate(t *testing.T) {
	root := t.TempDir()
	noon := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	const shared = "https://rock.example/shared"
	for name, when := range map[string]time.Time{
		"undated": {},
		"before":  noon.Add(-time.Nanosecond),
		"noon":    noon,
		// 20:00 UTC, dated the next day where it ran.
		"east": noon.Add(8 * time.Hour).In(time.FixedZone("", 5*3600)),
		"late": noon.Add(10 * time.Hour),
	} {
		r := run("about "+name, when, "schist forms under pressure", "https://rock.example/"+name)
		if name == "noon" || name == "late" {
			r.Citations = append(r.Citations, Citation{URL: shared, Status: "ok"})
			r.Pages[shared] = "gneiss forms under pressure"
		}
		writeRun(t, filepath.Join(root, name+".json"), r)
	}
	for _, c := range []struct {
		name string
		f    Filter
		want string
	}{
		{"none", Filter{}, "before east late noon undated"},
		{"since, included", Filter{Since: noon}, "east late noon"},
		{"until, included", Filter{Until: noon}, "before noon"},
		{"both", Filter{Since: noon.Add(time.Nanosecond), Until: noon.Add(9 * time.Hour)}, "east"},
		{"none in it", Filter{Since: noon.Add(24 * time.Hour)}, ""},
		{"with another filter", Filter{Since: noon, Domains: []string{"sand.example"}}, ""},
		{"one run, in it", Filter{Run: filepath.Join(root, "noon.json"), Since: noon}, "noon"},
		{"one run, out of it", Filter{Run: filepath.Join(root, "before.json"), Since: noon}, ""},
	} {
		got := []string{}
		for _, u := range bestURLs(filtered(t, root, "schist", 10, c.f)) {
			got = append(got, strings.TrimPrefix(u, "https://rock.example/"))
		}
		slices.Sort(got)
		if strings.Join(got, " ") != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}

	// A page is found by its capture in the period, and still lists the newer.
	res := filtered(t, root, "gneiss", 10, Filter{Until: noon})
	if len(res.Results) != 1 || res.Results[0].Best.Run.Path != "noon.json" || res.Results[0].CapturesTotal != 2 {
		t.Errorf("shared page = %+v, want its noon capture of 2", res.Results)
	}
}
