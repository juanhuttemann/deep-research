package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
