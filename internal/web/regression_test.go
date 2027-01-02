package web

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

// A claim ID with markup in its brackets, "[**c1**]", stayed in the report
// without citations (GET /api/report/{name} with no query, and the revision's
// "html" that Compare draws) while the cited one dropped it: the plain one
// matched each piece of text between two tags alone.
func TestPlainReportDropsClaimIDsInMarkup(t *testing.T) {
	data, err := json.Marshal(map[string]string{"version": "1", "question": "Q?", "timestamp": "2026-01-01T00:00:00Z",
		"report": "Pools refill [**c1**, c2]. Ice floats [*c2*; c3]. Run `f [**c1**]`."})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(New(context.Background(), fstest.MapFS{"r.json": {Data: data}}, nil).Handler())
	defer srv.Close()

	const want = "<p>Pools refill. Ice floats. Run <code>f [**c1**]</code>.</p>\n"
	if _, got := getReport(t, srv.URL, "r.json"); got != want {
		t.Errorf("report = %q, want %q", got, want)
	}
	resp, err := http.Get(srv.URL + "/api/revision/r.json")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var rev struct{ HTML, Cited string }
	if err := json.NewDecoder(resp.Body).Decode(&rev); err != nil || rev.HTML != want || rev.Cited != "" {
		t.Errorf("revision = %+v, %v, want html %q and no cited copy", rev, err, want)
	}
}

// A source group with a hard line break between its links, or markup around
// one, stayed in the report without citations (GET /api/report/{name} with no
// query, and the revision's "html" that Compare draws) while the cited one
// marked it: the plain one allowed only plain spaces between links. Links in a
// phrase, code, and a group that a run of markup starts or ends in stay, the
// last as the cited report leaves it, so that no tag loses its pair.
func TestPlainReportDropsSourceGroupsWithBreaksOrMarkup(t *testing.T) {
	for name, tc := range map[string]struct{ md, want string }{
		"break and bold": {"Ice floats ([Ice](https://ice.example),  \n[Sea](https://sea.example)). It melts (**[Ice](https://ice.example)**).",
			"<p>Ice floats. It melts.</p>\n"},
		"italic and strikethrough": {"Ice floats (*[Ice](https://ice.example)*; ~~[Sea](https://sea.example)~~).",
			"<p>Ice floats.</p>\n"},
		"link in a phrase, and code": {"Ice floats (see [Ice](https://ice.example)). Run `([Ice](https://ice.example))`.",
			"<p>Ice floats (see <a href=\"https://ice.example\">Ice</a>). Run <code>([Ice](https://ice.example))</code>.</p>\n"},
		"markup ends in the group": {"**Ice floats ([Ice](https://ice.example)** and [Sea](https://sea.example)).",
			"<p><strong>Ice floats (<a href=\"https://ice.example\">Ice</a></strong> and <a href=\"https://sea.example\">Sea</a>).</p>\n"},
	} {
		t.Run(name, func(t *testing.T) {
			data, err := json.Marshal(map[string]string{"version": "1", "question": "Q?", "timestamp": "2026-01-01T00:00:00Z", "report": tc.md})
			if err != nil {
				t.Fatal(err)
			}
			srv := httptest.NewServer(New(context.Background(), fstest.MapFS{"r.json": {Data: data}}, nil).Handler())
			defer srv.Close()

			if _, got := getReport(t, srv.URL, "r.json"); got != tc.want {
				t.Errorf("report = %q, want %q", got, tc.want)
			}
			resp, err := http.Get(srv.URL + "/api/revision/r.json")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			var rev struct{ HTML string }
			if err := json.NewDecoder(resp.Body).Decode(&rev); err != nil || rev.HTML != tc.want {
				t.Errorf("revision html = %q, %v, want %q", rev.HTML, err, tc.want)
			}
		})
	}
}

// A claim ID in brackets of its own, dropped from a list in a sentence outside
// any brackets, left the comma or "and" that joined it, "ice,, steam", with
// citations and without: only a list in brackets lost its joiner with the ID.
func TestReportDropsTheJoinerOfAClaimIDInAListOutsideBrackets(t *testing.T) {
	data, err := json.Marshal(map[string]string{"version": "1", "question": "Q?", "timestamp": "2026-01-01T00:00:00Z",
		"report": "Water forms ice, [c1], steam ([Ice](https://ice.example)). It melts ice and [c1] and steam, see c1, the first."})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(New(context.Background(), fstest.MapFS{"r.json": {Data: data}}, nil).Handler())
	defer srv.Close()

	for query, want := range map[string]string{
		"":             "<p>Water forms ice, steam. It melts ice and steam, see c1, the first.</p>\n",
		"?citations=1": "<p>Water forms ice, steam (<a href=\"https://ice.example\">Ice</a>). It melts ice and steam, see c1, the first.</p>\n",
	} {
		if _, got := getReport(t, srv.URL, "r.json"+query); got != want {
			t.Errorf("report%s = %q, want %q", query, got, want)
		}
	}
}

// A claim ID in brackets of its own, dropped from a list with no link in the
// same brackets, left the comma that joined it: "(ice,, steam)", with
// citations and without. Only a list beside a link lost its joiner with the ID.
func TestReportDropsTheJoinerOfAClaimIDInAList(t *testing.T) {
	data, err := json.Marshal(map[string]string{"version": "1", "question": "Q?", "timestamp": "2026-01-01T00:00:00Z",
		"report": "Water forms (ice, [c1], steam) ([Ice](https://ice.example)). It melts (ice and [c1] and steam)."})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(New(context.Background(), fstest.MapFS{"r.json": {Data: data}}, nil).Handler())
	defer srv.Close()

	for query, want := range map[string]string{
		"":             "<p>Water forms (ice, steam). It melts (ice and steam).</p>\n",
		"?citations=1": "<p>Water forms (ice, steam) (<a href=\"https://ice.example\">Ice</a>). It melts (ice and steam).</p>\n",
	} {
		if _, got := getReport(t, srv.URL, "r.json"+query); got != want {
			t.Errorf("report%s = %q, want %q", query, got, want)
		}
	}
}

// A bare word like "c1" joined straight to a claim ID in brackets of its own,
// "see c1 and [c2] and steam", made one run with it that was not all in
// brackets, so only "[c2]" went and its "and" stayed: "see c1 and and steam",
// in brackets with no link and in a sentence, with citations and without.
func TestReportDropsTheJoinerOfAClaimIDBesideABareOne(t *testing.T) {
	data, err := json.Marshal(map[string]string{"version": "1", "question": "Q?", "timestamp": "2026-01-01T00:00:00Z",
		"report": "Water melts (see c1 and [c2] and steam) ([Ice](https://ice.example)). See c1 and [c2] and steam."})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(New(context.Background(), fstest.MapFS{"r.json": {Data: data}}, nil).Handler())
	defer srv.Close()

	for query, want := range map[string]string{
		"":             "<p>Water melts (see c1 and steam). See c1 and steam.</p>\n",
		"?citations=1": "<p>Water melts (see c1 and steam) (<a href=\"https://ice.example\">Ice</a>). See c1 and steam.</p>\n",
	} {
		if _, got := getReport(t, srv.URL, "r.json"+query); got != want {
			t.Errorf("report%s = %q, want %q", query, got, want)
		}
	}
}

// Beside a link in the same brackets, a bare word like "c1" joined to a claim
// ID in brackets of its own, with prose after them, "c1 and [c2] and steam",
// made one run that stayed, so only "[c2]" went and its "and" stayed: "(Ice,
// c1 and and steam)", with citations and without. A run that goes whole, "c1
// and [c2]" before the brackets' end, still goes.
func TestReportDropsTheJoinerOfAClaimIDBesideABareOneAndALink(t *testing.T) {
	data, err := json.Marshal(map[string]string{"version": "1", "question": "Q?", "timestamp": "2026-01-01T00:00:00Z",
		"report": "Water melts ([Ice](https://ice.example), c1 and [c2] and steam) ([Ice](https://ice.example) c1 and [c2])."})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(New(context.Background(), fstest.MapFS{"r.json": {Data: data}}, nil).Handler())
	defer srv.Close()

	for query, want := range map[string]string{
		"":             "<p>Water melts (<a href=\"https://ice.example\">Ice</a>, c1 and steam).</p>\n",
		"?citations=1": "<p>Water melts (<a href=\"https://ice.example\">Ice</a>, c1 and steam) (<a href=\"https://ice.example\">Ice</a>).</p>\n",
	} {
		if _, got := getReport(t, srv.URL, "r.json"+query); got != want {
			t.Errorf("report%s = %q, want %q", query, got, want)
		}
	}
}

// A claim ID in brackets right after a pointing word, "see [c2] and steam",
// went alone and left its "and" with nothing to join on one side: "see and
// steam", in brackets and in a sentence, with citations and without. After any
// other word, "ice [c1] and steam", the "and" joins that word and stays, and so
// after a bare "CF", which needs its full stop to be "cf." and point.
func TestReportDropsTheConjunctionAfterAPointedClaimID(t *testing.T) {
	data, err := json.Marshal(map[string]string{"version": "1", "question": "Q?", "timestamp": "2026-01-01T00:00:00Z",
		"report": "Water melts (see [c2] and steam) ([Ice](https://ice.example)). See [c2] and steam. Ice [c1] and steam. CF [c2] and asthma."})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(New(context.Background(), fstest.MapFS{"r.json": {Data: data}}, nil).Handler())
	defer srv.Close()

	for query, want := range map[string]string{
		"":             "<p>Water melts (see steam). See steam. Ice and steam. CF and asthma.</p>\n",
		"?citations=1": "<p>Water melts (see steam) (<a href=\"https://ice.example\">Ice</a>). See steam. Ice and steam. CF and asthma.</p>\n",
	} {
		if _, got := getReport(t, srv.URL, "r.json"+query); got != want {
			t.Errorf("report%s = %q, want %q", query, got, want)
		}
	}
}

// That conjunction went after any "see", "per" or "cf.", a verb's too: "As we see
// [c2] and steam rises" read "As we see steam rises", and "What we see [c2] and
// see ice" "What we see see ice", with citations and without.
func TestReportKeepsTheConjunctionAfterAVerbsClaimID(t *testing.T) {
	data, err := json.Marshal(map[string]string{"version": "1", "question": "Q?", "timestamp": "2026-01-01T00:00:00Z",
		"report": "As we see [c2] and steam rises. What we see [c2] and see ice. Water melts (see [c2] and steam) ([Ice](https://ice.example))."})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(New(context.Background(), fstest.MapFS{"r.json": {Data: data}}, nil).Handler())
	defer srv.Close()

	for query, want := range map[string]string{
		"":             "<p>As we see and steam rises. What we see and see ice. Water melts (see steam).</p>\n",
		"?citations=1": "<p>As we see and steam rises. What we see and see ice. Water melts (see steam) (<a href=\"https://ice.example\">Ice</a>).</p>\n",
	} {
		if _, got := getReport(t, srv.URL, "r.json"+query); got != want {
			t.Errorf("report%s = %q, want %q", query, got, want)
		}
	}
}

// A pointing word gone before a semicolon left the next phrase its conjunction:
// "(see [c2]; and steam)" read "(and steam)", and "See [c2]; and steam rises."
// "and steam rises.", with citations and without. After other text it stays.
func TestReportDropsTheConjunctionAfterADroppedPointingWord(t *testing.T) {
	data, err := json.Marshal(map[string]string{"version": "1", "question": "Q?", "timestamp": "2026-01-01T00:00:00Z",
		"report": "Water melts (see [c2]; and steam). See [c2]; and steam rises. Ice forms (ice; see [c2]; or steam) ([Ice](https://ice.example))."})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(New(context.Background(), fstest.MapFS{"r.json": {Data: data}}, nil).Handler())
	defer srv.Close()

	for query, want := range map[string]string{
		"":             "<p>Water melts (steam). Steam rises. Ice forms (ice; or steam).</p>\n",
		"?citations=1": "<p>Water melts (steam). Steam rises. Ice forms (ice; or steam) (<a href=\"https://ice.example\">Ice</a>).</p>\n",
	} {
		if _, got := getReport(t, srv.URL, "r.json"+query); got != want {
			t.Errorf("report%s = %q, want %q", query, got, want)
		}
	}
}

// A pointing word after a semicolon and a conjunction stayed when its claim ID
// went: "(see [c2]; and see [c3]; or steam)" read "(see; or steam)", and "Ice
// melts; and see [c2]." "Ice melts; and see.", with citations and without.
func TestReportDropsAPointingWordAfterASemicolonAndAConjunction(t *testing.T) {
	data, err := json.Marshal(map[string]string{"version": "1", "question": "Q?", "timestamp": "2026-01-01T00:00:00Z",
		"report": "Water melts (see [c2]; and see [c3]; or steam) ([Ice](https://ice.example)). Ice melts; and see [c2]. Ice (steam; and see [c2], ice)."})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(New(context.Background(), fstest.MapFS{"r.json": {Data: data}}, nil).Handler())
	defer srv.Close()

	for query, want := range map[string]string{
		"":             "<p>Water melts (steam). Ice melts. Ice (steam; and see ice).</p>\n",
		"?citations=1": "<p>Water melts (steam) (<a href=\"https://ice.example\">Ice</a>). Ice melts. Ice (steam; and see ice).</p>\n",
	} {
		if _, got := getReport(t, srv.URL, "r.json"+query); got != want {
			t.Errorf("report%s = %q, want %q", query, got, want)
		}
	}
}

// With a comma before that conjunction, "see [c2], and steam", only the ID went:
// "see, and steam", in brackets and in a sentence, with citations and without.
// The comma after any other word, "ice [c1], steam", stays, and so does one
// after a "see" that may be a verb.
func TestReportDropsTheCommaAfterAPointedClaimID(t *testing.T) {
	data, err := json.Marshal(map[string]string{"version": "1", "question": "Q?", "timestamp": "2026-01-01T00:00:00Z",
		"report": "Water melts (see [c2], and steam) ([Ice](https://ice.example)). See [c2], and steam. Ice [c1], steam. As we see [c2], and steam rises."})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(New(context.Background(), fstest.MapFS{"r.json": {Data: data}}, nil).Handler())
	defer srv.Close()

	for query, want := range map[string]string{
		"":             "<p>Water melts (see steam). See steam. Ice, steam. As we see, and steam rises.</p>\n",
		"?citations=1": "<p>Water melts (see steam) (<a href=\"https://ice.example\">Ice</a>). See steam. Ice, steam. As we see, and steam rises.</p>\n",
	} {
		if _, got := getReport(t, srv.URL, "r.json"+query); got != want {
			t.Errorf("report%s = %q, want %q", query, got, want)
		}
	}
}

// With a comma and no conjunction after its claim ID, "(see [c2], steam)", a
// pointing word lost only the ID and read "(see, steam)", and a sentence opening
// on one "Per, steam rises.", with citations and without. In brackets the comma
// goes; opening a sentence the word goes with it, and the text takes a capital,
// but not a link labelled with a claim ID, which is named by its site.
func TestReportDropsTheCommaAloneAfterAPointedClaimID(t *testing.T) {
	data, err := json.Marshal(map[string]string{"version": "1", "question": "Q?", "timestamp": "2026-01-01T00:00:00Z",
		"report": "Water melts (see [c2], steam) ([Ice](https://ice.example)). See [c2], steam rises. Per [c2], steam rises. Ice [c1], steam. Per [c2], [c3](https://ice.example) melts. Ice (see [c2], per capita)."})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(New(context.Background(), fstest.MapFS{"r.json": {Data: data}}, nil).Handler())
	defer srv.Close()

	for query, want := range map[string]string{
		"":             "<p>Water melts (see steam). Steam rises. Steam rises. Ice, steam. <a href=\"https://ice.example\">ice.example</a> melts. Ice (see per capita).</p>\n",
		"?citations=1": "<p>Water melts (see steam) (<a href=\"https://ice.example\">Ice</a>). Steam rises. Steam rises. Ice, steam. <a href=\"https://ice.example\">ice.example</a> melts. Ice (see per capita).</p>\n",
	} {
		if _, got := getReport(t, srv.URL, "r.json"+query); got != want {
			t.Errorf("report%s = %q, want %q", query, got, want)
		}
	}
}

// A pointing word joined to another by a conjunction, "(see [c2] and see ice)",
// lost only its claim ID and read "(see see ice)", with a comma "(see, and see
// ice)", and "(see, and see)" where the second too pointed only at IDs, with
// citations and without. The first word goes with its IDs and what joins the
// two, and where nothing else is left the brackets or sentence go.
func TestReportDropsAPointingWordJoinedToAnother(t *testing.T) {
	data, err := json.Marshal(map[string]string{"version": "1", "question": "Q?", "timestamp": "2026-01-01T00:00:00Z",
		"report": "Water melts (see [c2] and see ice) (see [c2], and see ice) (see [c2], and see [c3]) (see [c2], [c3] and see ice) ([Ice](https://ice.example)). See [c2] and see steam. See [c2], and cf. [c3]. Ice."})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(New(context.Background(), fstest.MapFS{"r.json": {Data: data}}, nil).Handler())
	defer srv.Close()

	for query, want := range map[string]string{
		"":             "<p>Water melts (see ice) (see ice) (see ice). See steam. Ice.</p>\n",
		"?citations=1": "<p>Water melts (see ice) (see ice) (see ice) (<a href=\"https://ice.example\">Ice</a>). See steam. Ice.</p>\n",
	} {
		if _, got := getReport(t, srv.URL, "r.json"+query); got != want {
			t.Errorf("report%s = %q, want %q", query, got, want)
		}
	}
}

// The same pointing word again after a comma, "(see [c2], see ice)", kept the
// comma when the claim ID went and read "(see, see ice)", with citations and
// without. The first goes with its ID and the comma, the second taking its
// place and capital; another pointing word there may be prose and stays.
func TestReportDropsAPointingWordRepeatedAfterAComma(t *testing.T) {
	data, err := json.Marshal(map[string]string{"version": "1", "question": "Q?", "timestamp": "2026-01-01T00:00:00Z",
		"report": "Water melts (see [c2], see ice) (Per [c2], per ice) (see [c2], per capita) ([Ice](https://ice.example)). Ice, cf. [c2], [c3], cf. steam."})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(New(context.Background(), fstest.MapFS{"r.json": {Data: data}}, nil).Handler())
	defer srv.Close()

	for query, want := range map[string]string{
		"":             "<p>Water melts (see ice) (Per ice) (see per capita). Ice, cf. steam.</p>\n",
		"?citations=1": "<p>Water melts (see ice) (Per ice) (see per capita) (<a href=\"https://ice.example\">Ice</a>). Ice, cf. steam.</p>\n",
	} {
		if _, got := getReport(t, srv.URL, "r.json"+query); got != want {
			t.Errorf("report%s = %q, want %q", query, got, want)
		}
	}
}

// A pointing word whose only object was a claim ID in brackets stayed alone when
// the ID went, "x (see)." and a sentence "See.", with citations and without. It
// goes with the ID, but not where text before it may have it for a verb.
func TestReportDropsAPointingWordWithItsOnlyClaimID(t *testing.T) {
	data, err := json.Marshal(map[string]string{"version": "1", "question": "Q?", "timestamp": "2026-01-01T00:00:00Z",
		"report": "Ice melts (see [c2]) ([Ice](https://ice.example)). See [c3]. Steam rises, cf. [c1]. The studies agree (see [c2], cf. [c3]). That is what we see [c2]."})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(New(context.Background(), fstest.MapFS{"r.json": {Data: data}}, nil).Handler())
	defer srv.Close()

	for query, want := range map[string]string{
		"":             "<p>Ice melts. Steam rises. The studies agree. That is what we see.</p>\n",
		"?citations=1": "<p>Ice melts (<a href=\"https://ice.example\">Ice</a>). Steam rises. The studies agree. That is what we see.</p>\n",
	} {
		if _, got := getReport(t, srv.URL, "r.json"+query); got != want {
			t.Errorf("report%s = %q, want %q", query, got, want)
		}
	}
}

// A replay opened on its own fetched its charts from the top of the reports
// directory, where the original run's are, not from replay/ beside it. The
// page now asks for a chart by its full name as one segment; the server
// serves the replay's file, and never the original's of the same name.
func TestReplayChartIsServedByItsFullName(t *testing.T) {
	const chart = "chart-0123456789abcdef.svg"
	reports := fstest.MapFS{chart: {Data: []byte("<svg>original</svg>")}, "replay/" + chart: {Data: []byte("<svg>replay</svg>")}}
	srv := httptest.NewServer(New(context.Background(), reports, nil).Handler())
	defer srv.Close()
	code, body := getStatus(t, srv.URL+"/reports/"+url.PathEscape("replay/"+chart))
	if code != http.StatusOK || body != "<svg>replay</svg>" {
		t.Fatalf("replay chart: got %d %q, want 200 with the replay's chart", code, body)
	}
}

// Serving the replay directory itself gives its runs bare names, and Compare
// took those for reports. It says what Recent runs does: what the .json says
// of being a replay, and the directory's name where it says nothing.
func TestCompareKnowsReplaysInTheServedRoot(t *testing.T) {
	said := func(replay string) string {
		return `{"question":"Tides?","report":"Answer",` + replay + `"citations":[]}`
	}
	older, replay, ordinary := said(""), said(`"replay":true,`), said(`"replay":false,`)
	for _, c := range []struct {
		name, root string
		files      map[string]string
		want       map[string]bool
	}{
		{"replay directory", "replay",
			map[string]string{"open.json": replay, "says.json": replay, "older.json": older, "ordinary.json": ordinary},
			map[string]bool{"says.json": true, "older.json": true, "ordinary.json": false}},
		{"its parent", "reports",
			map[string]string{"open.json": ordinary, "older.json": older, "ordinary.json": ordinary, "replay/says.json": replay, "replay/older.json": older},
			map[string]bool{"older.json": false, "ordinary.json": false, "replay/says.json": true, "replay/older.json": true}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), c.root)
			for name, body := range c.files {
				path := filepath.Join(dir, name)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			s, closeRoot, err := NewDir(context.Background(), dir, nil, Hooks{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = closeRoot() })
			srv := httptest.NewServer(s.Handler())
			t.Cleanup(srv.Close)
			replays := func(path string) map[string]bool {
				code, body := getStatus(t, srv.URL+path)
				var runs []run
				if err := json.Unmarshal([]byte(body), &runs); code != http.StatusOK || err != nil {
					t.Fatalf("GET %s = %d %s", path, code, body)
				}
				out := map[string]bool{}
				for _, r := range runs {
					out[r.Name] = r.Replay
				}
				return out
			}
			got := replays("/api/compare/open.json")
			if !maps.Equal(got, c.want) {
				t.Errorf("compare marks replays %v, want %v", got, c.want)
			}
			for name, listed := range replays("/api/runs") {
				if mark, ok := got[name]; ok && mark != listed {
					t.Errorf("%s: replay is %v in Compare and %v in Recent runs", name, mark, listed)
				}
			}
		})
	}
}

// Compare dropped a title written after the timestamp, as a file another
// program rewrote can have it, so its filter could not find the report by it.
func TestCompareKeepsATitleAfterTheTimestamp(t *testing.T) {
	srv := httptest.NewServer(New(context.Background(), fstest.MapFS{
		"open.json":   {Data: []byte(`{"question":"Where does sand move?","timestamp":"2026-01-01T00:00:00Z","report":"Sand moves."}`)},
		"before.json": {Data: []byte(`{"question":"How do tides change?","title":" Rocky\n shores ","timestamp":"2026-01-01T00:00:00Z","report":"Tides rise."}`)},
		"after.json":  {Data: []byte(`{"question":"How do tides change?","timestamp":"2026-01-01T00:00:00Z","title":" Rocky\n shores ","report":"Tides rise."}`)},
	}, nil).Handler())
	t.Cleanup(srv.Close)
	code, body := getStatus(t, srv.URL+"/api/compare/open.json")
	var runs []run
	if err := json.Unmarshal([]byte(body), &runs); code != http.StatusOK || err != nil {
		t.Fatalf("compare = %d %s", code, body)
	}
	got := map[string]string{}
	for _, r := range runs {
		got[r.Name] = r.Title
	}
	if want := map[string]string{"before.json": "Rocky shores", "after.json": "Rocky shores"}; !maps.Equal(got, want) {
		t.Errorf("compare titles = %q, want %q", got, want)
	}
}

// A launch that plans held no open reports directory, only a reshape did:
// answers saved when its plan failed went by the path, which can name
// another directory by then. Every launch but a resume, whose checkpoint
// lock holds the directory, carries it.
func TestPlanningLaunchesCarryTheServedRoot(t *testing.T) {
	got := make(chan *os.Root, 1)
	s, closeRoot, err := NewDir(context.Background(), t.TempDir(), func(ctx context.Context, _ Request, _ io.Writer) {
		got <- ServedRoot(ctx)
	}, Hooks{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRoot() })
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	for _, body := range []string{
		`{"question":"How do tide pools recover?","plan_only":true,"answers":{"questions":[],"answers":[]}}`,
		`{"question":"How do tide pools recover?"}`,
		`{"plan":{"question":"How do tide pools recover?"},"refine":"narrower"}`,
	} {
		if code := post(t, srv.URL, body); code != http.StatusAccepted {
			t.Fatalf("POST %s = %d, want 202", body, code)
		}
		if root := <-got; root != s.root {
			t.Errorf("launch %s ran with served root %v, want the open reports directory", body, root)
		}
		idle(t, s)
	}
}

func TestServeKeepsOtherListenErrors(t *testing.T) {
	const badAddr = "192.0.2.1:0"
	ln, rawErr := net.Listen("tcp", badAddr)
	if rawErr == nil {
		_ = ln.Close()
		t.Skip("192.0.2.1 is assignable on this host")
	}
	err := Serve(context.Background(), badAddr, t.TempDir(), nil, Hooks{}, nil)
	if err == nil {
		t.Fatal("Serve succeeded on an unassignable address")
	}
	if err.Error() != rawErr.Error() {
		t.Errorf("Serve error = %q, want raw listen error %q", err.Error(), rawErr.Error())
	}
	if strings.Contains(err.Error(), "--addr") {
		t.Errorf("Serve attached port-in-use advice to an unrelated listen error: %q", err.Error())
	}
}
