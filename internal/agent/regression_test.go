package agent

// Regression suite. Every test here pins behaviour that a shipped bug once
// got wrong and names the failure it prevents, so a reader can tell settled
// ground from work in progress. The file was called pending_test.go, which
// read as unfinished work.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/limit"
	"github.com/juanhuttemann/deep-research/internal/tools"
)

func TestMalformedOutputDoesNotInventResearch(t *testing.T) {
	for _, out := range []string{"I cannot research this question.", "Here are the topics:\n- first topic\n- second topic", "{\n\"subtopics\": [\ninvalid output", "{\"error\":\"service unavailable\"}"} {
		if got := parsePlanAgent(out); len(got) != 0 {
			t.Errorf("%q invented topics: %+v", out, got)
		}
		if got := parseSearchResults(out, "q"); len(got) != 0 {
			t.Errorf("%q invented findings: %+v", out, got)
		}
		a := &impl{plan: func(context.Context, string) (string, error) { return out, nil }}
		out, err := a.Plan(context.Background(), "original question", Breadth{Max: 3}, nil)
		got := out.SubTopics
		if err != nil || len(got) != 1 || got[0].Name != "original question" || got[0].ID == "" {
			t.Errorf("fallback must research original question: %+v, %v", got, err)
		}
	}
}

// Sub-topic IDs key the live tree and the exported per-branch notes, so a
// planner that repeats an ID — or leaves one blank — collapses two sub-agents
// into a single branch. Filling only the blanks left the repeats intact.
func TestPlannerSubTopicIDsAreUnique(t *testing.T) {
	for _, out := range []string{
		`[{"id":"1","name":"Alpha"},{"id":"1","name":"Beta"},{"name":"Gamma"}]`,
		`{"subtopics":[{"id":"2","name":"Alpha"},{"name":"Beta"},{"id":"2","name":"Gamma"}]}`,
	} {
		got := parsePlanAgent(out)
		if len(got) != 3 {
			t.Fatalf("%s: parsed %d sub-topics, want 3", out, len(got))
		}
		seen := map[string]bool{}
		for _, sub := range got {
			if sub.ID == "" || seen[sub.ID] {
				t.Errorf("%s: repeated or empty ID %q in %+v", out, sub.ID, got)
			}
			seen[sub.ID] = true
		}
	}
}

// Models write the executive heading as bold text about as often as they write
// it as a Markdown heading. Treating the bold line as prose made it the
// "executive summary" the card and the JSON sidecar reported.
func TestExecutiveSkipsEmphasizedHeading(t *testing.T) {
	for _, heading := range []string{"**Executive Summary**", "__Resumen ejecutivo__", "**Résumé**"} {
		report := "# Title\n\n" + heading + "\n\nOpening paragraph.\n\n## Details\n\nMore evidence."
		if got := extractExecutive(report); got != "Opening paragraph." {
			t.Errorf("%s: executive = %q, want the opening paragraph", heading, got)
		}
	}
	// A fully emphasized sentence is still the summary when nothing follows it
	// as a separate paragraph.
	if got := extractExecutive("**The whole summary is bold.**"); got != "**The whole summary is bold.**" {
		t.Errorf("dropped an emphasized opening paragraph: %q", got)
	}
}

// A real DeepSeek report contained a Go example. Fence cleanup extracted that
// first example and silently discarded every heading, conclusion and citation.
func TestSummarizePreservesCodeExamplesInsideReport(t *testing.T) {
	report := "# Mutex vs RWMutex\n\n## Executive Summary\n\nChoose based on measured contention.\n\n```go\ntype Mutex struct {\n    state int32\n}\n```\n\n## Conclusion\n\nBenchmark your workload ([source](https://go.dev/doc/))."
	for _, output := range []string{report, "```markdown\n" + report + "\n```", "````markdown\n" + report + "\n````"} {
		a := &impl{summarizer: func(context.Context, string) (string, error) { return output, nil }}
		got, err := a.Summarize(context.Background(), "prompt")
		if err != nil {
			t.Fatal(err)
		}
		if got.Report != report {
			t.Errorf("report lost text or code fences:\n%s", got.Report)
		}
		if got.Executive != "Choose based on measured contention." {
			t.Errorf("wrong executive: %q", got.Executive)
		}
	}
}

// Off-topic results the search tools rejected must reach the caller. The run
// reports what it ignored; dropping the record makes a filtered search
// indistinguishable from a search that found little.
func TestResearchDetailReportsSkippedSources(t *testing.T) {
	sx := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"results":[
		 {"title":"Wholesale nursery price list","url":"https://viveros.example/1","content":"average wholesale prices for cut stems"},
		 {"title":"The sync package, end to end","url":"https://gosnippets.example/2","content":"sync.Mutex and sync.RWMutex"}]}`)
	}))
	defer sx.Close()
	fc := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"success":true,"data":{"markdown":"page text","metadata":{"title":"The sync package, end to end","statusCode":200}}}`)
	}))
	defer fc.Close()

	st, err := tools.NewSearchToolsFrom(tools.Options{SearXNGURL: sx.URL, FirecrawlURL: fc.URL}, 0)
	if err != nil {
		t.Fatal(err)
	}
	a := &impl{searchTools: st}
	det, err := a.ResearchDetail(context.Background(), "sync.Mutex vs sync.RWMutex in Go", []string{"Mutex", "RWMutex"})
	if err != nil {
		t.Fatal(err)
	}
	if len(det.Findings) != 1 || det.Findings[0].URL != "https://gosnippets.example/2" {
		t.Fatalf("off-topic result reached the model: %+v", det.Findings)
	}
	if len(det.Skipped) != 1 || det.Skipped[0].URL != "https://viveros.example/1" {
		t.Fatalf("skipped sources not reported: %+v", det.Skipped)
	}
}

// A model call that never reached a server is not a call that needed more
// time. Retrying it re-dials a host that is not there, and because each retry
// doubles the *timeout* it buys nothing but delay: an unreachable provider
// took ~30s to report "no route to host" three times over.
func TestUnreachableProviderFailsWithoutRetrying(t *testing.T) {
	for _, err := range []error{
		&net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connect: no route to host")},
		&net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connect: connection refused")},
		&net.DNSError{Err: "no such host", Name: "provider.invalid"},
		fmt.Errorf("Post %q: %w", "http://host:1234/v1/chat/completions",
			&net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connect: network is unreachable")}),
	} {
		if !unreachable(err) {
			t.Errorf("not treated as unreachable: %v", err)
		}
	}
	// A slow or failing model is a different thing: those keep their retries.
	for _, err := range []error{
		context.DeadlineExceeded,
		errors.New("500 Internal Server Error"),
		&net.OpError{Op: "read", Net: "tcp", Err: errors.New("connection reset by peer")},
	} {
		if unreachable(err) {
			t.Errorf("wrongly treated as unreachable: %v", err)
		}
	}
}

// The raw Go error names a URL and a syscall and says nothing about what to
// do. The endpoint is the one thing the reader has to check.
func TestUnreachableProviderErrorNamesTheEndpoint(t *testing.T) {
	err := providerUnreachable("http://192.0.2.10:1234", "OPENAI_BASE_URL",
		&net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connect: no route to host")})
	msg := err.Error()
	for _, want := range []string{"http://192.0.2.10:1234", "OPENAI_BASE_URL"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message %q does not mention %q", msg, want)
		}
	}
	if strings.Contains(msg, "dial tcp") || strings.Contains(msg, "Post \"") {
		t.Errorf("message still carries raw transport detail: %q", msg)
	}
}

// End to end through the real client: a dead endpoint must fail on the first
// attempt, with no retry logged, and report the endpoint.
func TestPlanAgainstDeadEndpointFailsFast(t *testing.T) {
	srv := newChatServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	dead := srv.URL
	srv.Close() // nothing is listening now: connection refused

	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: dead, OpenAIModel: "m",
		ModelCallTimeout: 30 * time.Second, ModelCallRetries: 2})
	if err != nil {
		t.Fatal(err)
	}
	var logged []string
	a.SetProgress(func(msg string) { logged = append(logged, msg) })

	start := time.Now()
	_, err = a.Plan(context.Background(), "question", Breadth{Max: 3}, nil)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected an error against a dead endpoint")
	}
	for _, line := range logged {
		if strings.Contains(line, "retrying") {
			t.Errorf("retried an unreachable endpoint: %q", line)
		}
	}
	if elapsed > 5*time.Second {
		t.Errorf("took %s to report an unreachable endpoint", elapsed)
	}
	if !strings.Contains(err.Error(), dead) {
		t.Errorf("error does not name the endpoint: %v", err)
	}
}

// The provider client caps how long establishing a connection may take, so an
// unreachable host is reported in seconds rather than after the OS gives up.
// Client.Timeout must stay zero: it also bounds reading the response body, and
// a report the model is still streaming would die mid-write.
func TestProviderClientCapsDialWithoutCappingTheResponse(t *testing.T) {
	c := providerHTTPClient(nil)
	if c.Timeout != 0 {
		t.Errorf("client timeout %s would cut off a streaming response", c.Timeout)
	}
	tr, ok := c.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport is %T, want a cloned *http.Transport", c.Transport)
	}
	if tr.DialContext == nil {
		t.Fatal("transport does not bound connection setup")
	}
	// Proxy support and pooling come from the default transport; a bare
	// &http.Transport{} would silently drop them.
	if tr.Proxy == nil {
		t.Error("transport lost proxy support")
	}
	start := time.Now()
	// TEST-NET-1 (RFC 5737) is not routable, so the dial hangs until it is cut off.
	_, err := tr.DialContext(context.Background(), "tcp", "192.0.2.1:1234")
	if err == nil {
		t.Fatal("expected a dial failure to an unroutable address")
	}
	if elapsed := time.Since(start); elapsed > dialTimeout+3*time.Second {
		t.Errorf("dial took %s, want it bounded near %s", elapsed, dialTimeout)
	}
}

// Retry policy belongs in one place. The provider SDK retries on its own by
// default, underneath impl.call's loop, so the two multiplied: a failing call
// could make nine HTTP attempts, and an unreachable host was re-dialled three
// times even once this layer stopped retrying it.
func TestRetriesAreNotMultipliedBySDK(t *testing.T) {
	var attempts atomic.Int32
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		http.Error(w, "upstream boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "m",
		ModelCallTimeout: 10 * time.Second, ModelCallRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err = a.Plan(context.Background(), "question", Breadth{Max: 3}, nil); err == nil {
		t.Fatal("expected an error from a failing provider")
	}
	// ModelCallRetries: 1 means exactly two attempts, not two times the SDK's.
	if got := attempts.Load(); got != 2 {
		t.Errorf("provider saw %d requests, want 2", got)
	}
	// A server-side failure is still worth retrying, but not instantly.
	if elapsed := time.Since(start); elapsed < retryBackoff {
		t.Errorf("retried after %s, want at least %s of backoff", elapsed, retryBackoff)
	}
}

// The dial cap must bound only connection setup. Writing a report takes far
// longer than any dial should, so a response that arrives well past
// dialTimeout has to survive intact — this is the failure the zero
// Client.Timeout exists to prevent, exercised through the real client.
func TestSlowResponseSurvivesTheDialCap(t *testing.T) {
	const want = "an answer that took its time"
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(dialTimeout + time.Second)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":"1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":%q},"finish_reason":"stop"}]}`, want)
	}))
	defer srv.Close()

	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "m",
		ModelCallTimeout: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	got, err := a.Summarize(context.Background(), "prompt")
	if err != nil {
		t.Fatalf("slow response failed: %v", err)
	}
	if !strings.Contains(got.Report, want) {
		t.Errorf("slow response truncated: %q", got.Report)
	}
}

// Planning is one call with nothing on screen behind it, so the wait is the
// whole of the dead air before the brief. Streaming it lets the run say how
// much of the plan has arrived — but only if usage survives: an
// OpenAI-compatible API reports tokens in a stream solely when asked to, and
// losing them would silently zero the run's token count.
func TestStreamedPlanReportsProgressAndKeepsUsage(t *testing.T) {
	var streamed, askedForUsage atomic.Bool
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		streamed.Store(strings.Contains(string(body), `"stream":true`))
		askedForUsage.Store(strings.Contains(string(body), `"include_usage":true`))
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		chunks := []string{
			`{"subtopics":[{"name":"Core Semantics","notes":"n"}`,
			`,{"name":"Performance","notes":"n"}`,
			`,{"name":"Pitfalls","notes":"n"}]}`,
		}
		for _, c := range chunks {
			fmt.Fprintf(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":%q}}]}\n\n", c)
			if flusher != nil {
				flusher.Flush()
			}
		}
		fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[],\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":22,\"total_tokens\":33}}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "m",
		ModelCallTimeout: 20 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var progress []string
	a.SetProgress(func(msg string) { mu.Lock(); progress = append(progress, msg); mu.Unlock() })

	out, err := a.Plan(context.Background(), "question", Breadth{Max: 3}, nil)
	if err != nil {
		t.Fatal(err)
	}
	topics := out.SubTopics
	if !streamed.Load() {
		t.Error("planning call was not streamed, so nothing can be reported while it runs")
	}
	if !askedForUsage.Load() {
		t.Error("stream did not request usage, which is how the token count goes missing")
	}
	if len(topics) != 3 || topics[0].Name != "Core Semantics" {
		t.Fatalf("streamed plan not assembled: %+v", topics)
	}
	if got := a.TokensUsed(); got != 33 {
		t.Errorf("streamed call reported %d tokens, want the provider's 33", got)
	}
	mu.Lock()
	defer mu.Unlock()
	var sawPartial bool
	for _, msg := range progress {
		if strings.Contains(msg, "so far") {
			sawPartial = true
		}
	}
	if !sawPartial {
		t.Errorf("no progress reported while the plan streamed: %q", progress)
	}
}

// Analyze, fact-check and summarize are the long calls — a live analyze ran
// past the two-minute deadline — and each showed one line when it started and
// nothing until it finished or retried. Streaming them lets a slow phase prove
// it is alive, and usage has to survive the switch as it does for planning.
func TestPostResearchPhasesStreamProgress(t *testing.T) {
	for _, phase := range []string{"analyze", "fact-check", "summarize"} {
		t.Run(phase, func(t *testing.T) {
			var streamed, askedForUsage, jsonMode atomic.Bool
			srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				streamed.Store(strings.Contains(string(body), `"stream":true`))
				askedForUsage.Store(strings.Contains(string(body), `"include_usage":true`))
				jsonMode.Store(strings.Contains(string(body), `"response_format"`))
				w.Header().Set("Content-Type", "text/event-stream")
				flusher, _ := w.(http.Flusher)
				for _, c := range []string{`{"answer":"an ans`, `wer","gaps":[],"confidence":"high"}`} {
					fmt.Fprintf(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":%q}}]}\n\n", c)
					if flusher != nil {
						flusher.Flush()
					}
				}
				fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":7,\"total_tokens\":12}}\n\n")
				fmt.Fprint(w, "data: [DONE]\n\n")
			}))
			defer srv.Close()

			a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "m",
				ModelCallTimeout: 20 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			var mu sync.Mutex
			var progress []string
			a.SetProgress(func(msg string) { mu.Lock(); progress = append(progress, msg); mu.Unlock() })

			if err := runPhase(a, phase); err != nil {
				t.Fatal(err)
			}
			// In JSON mode the provider held a reasoning model's thinking back
			// and sent it in one piece after a minute of silence.
			if !streamed.Load() || !askedForUsage.Load() || jsonMode.Load() {
				t.Errorf("streamed=%v usageRequested=%v jsonMode=%v, want streamed with usage and without JSON mode",
					streamed.Load(), askedForUsage.Load(), jsonMode.Load())
			}
			if got := a.TokensUsed(); got != 12 {
				t.Errorf("reported %d tokens, want the provider's 12", got)
			}
			mu.Lock()
			defer mu.Unlock()
			unit := map[string]string{"analyze": "drafting the answer", "fact-check": "judged", "summarize": "word"}[phase]
			var sawProgress bool
			for _, msg := range progress {
				if strings.Contains(msg, unit) {
					sawProgress = true
				}
			}
			if !sawProgress {
				t.Errorf("no progress reported while the phase streamed: %q", progress)
			}
		})
	}
}

// runPhase makes one post-research phase's model call.
func runPhase(a Assistant, phase string) error {
	var err error
	switch phase {
	case "analyze":
		_, err = a.Analyze(context.Background(), "prompt")
	case "fact-check":
		_, err = a.FactCheck(context.Background(), "claims")
	case "summarize":
		_, err = a.Summarize(context.Background(), "prompt")
	}
	return err
}

// Not every OpenAI-compatible server honours stream:true — proxies and older
// local servers answer with a whole JSON body instead. The stream then yields
// nothing, and a phase that silently returns an empty answer would put an
// empty report on disk. A streamed call that comes back empty is retried
// without streaming.
func TestStreamedCallFallsBackWhenServerDoesNotStream(t *testing.T) {
	var streamedAttempts, plainAttempts atomic.Int32
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), `"stream":true`) {
			streamedAttempts.Add(1)
		} else {
			plainAttempts.Add(1)
		}
		// Always answer as a non-streaming server would.
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"the whole answer"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()

	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "m",
		ModelCallTimeout: 20 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	got, err := a.Summarize(context.Background(), "prompt")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Report, "the whole answer") {
		t.Errorf("lost the answer against a non-streaming server: %q", got.Report)
	}
	if streamedAttempts.Load() != 1 || plainAttempts.Load() != 1 {
		t.Errorf("attempts: streamed=%d plain=%d, want one of each",
			streamedAttempts.Load(), plainAttempts.Load())
	}
}

// Progress used to be "1873 characters so far": a developer unit with no
// scale, no rate, and no way to tell a stalled stream from a slow one. It now
// counts something a reader can judge (words, or completed JSON entries),
// shows the delta, waits for the first token with a ticking clock, and says
// when the stream has stopped growing. A line is due each second: at five,
// the clock each line carries jumped five seconds at a time on every view.
func TestStreamProgressSpeaksInUnitsWithDeltaAndStall(t *testing.T) {
	var got []string
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	now := t0
	report := newStreamReporter("writing the report", wordsUnit, false, func() time.Time { return now }, func(m string) { got = append(got, m) })
	step := func(d time.Duration, partial string) {
		now = t0.Add(d)
		report(partial, "")
	}
	step(0, "")
	step(3*time.Second, "")
	step(6*time.Second, "")
	step(7*time.Second, "one two three")
	step(8*time.Second, "one two three four")
	step(12*time.Second, "one two three four five six seven eight nine ten")
	step(17*time.Second, "one two three four five six seven eight nine ten")
	step(22*time.Second, "one two three four five six seven eight nine ten")
	step(23*time.Second, "one two three four five six seven eight nine ten")

	want := []string{
		"writing the report — waiting for the model to start (0s)",
		"writing the report — waiting for the model to start (3s)",
		"writing the report — waiting for the model to start (6s)",
		"writing the report — 3 words · 0:07",
		"writing the report — 4 words (+1 in 1s) · 0:08",
		"writing the report — 10 words (+6 in 4s) · 0:12",
		// A five-second pause is not yet a stall: the clock moves on.
		"writing the report — 10 words · 0:17",
		"writing the report — no new output for 10s · 0:22",
		"writing the report — no new output for 11s · 0:23",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("progress lines:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// The JSON phases count completed entries, not the braces and keys around them.
func TestEntriesUnitCountsJSONEntries(t *testing.T) {
	n, noun := entriesUnit("claim checked", "claims checked", "claim")(`{"verified":[{"claim":"a","verified":true},{"claim":"b"`)
	if n != 2 || noun != "2 claims checked" {
		t.Errorf("entriesUnit = %d %q, want 2 claims checked", n, noun)
	}
}

// A reasoning model streams its thinking before any answer text, and the
// framework drops it: the analysis read "waiting for the first token" for
// minutes while the model was working the whole time.
func TestStreamProgressShowsThinking(t *testing.T) {
	var got []string
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	now := t0
	report := newStreamReporter("analyzing", analysisUnit, false, func() time.Time { return now }, func(m string) { got = append(got, m) })
	step := func(d time.Duration, partial, thinking string) {
		now = t0.Add(d)
		report(partial, thinking)
	}
	const thought = "Check c3 against the spec sheet; the N70 lists 32 GB but the review says 24 GB so c3 and c5 conflict"
	step(0, "", "")
	step(2*time.Second, "", "Check c3")
	step(4*time.Second, "", "Check c3 against the spec")
	step(7*time.Second, "", thought)
	step(9*time.Second, `{"interpretation":"x","answer":"y","claims":[{"id":"c1","claim":"z"`, thought)

	// The status is the line alone: the reasoning goes out as Thinking
	// events, and a copy in every status filled the timeline.
	want := []string{
		"analyzing — waiting for the model to start (0s)",
		"analyzing — thinking · 0:02",
		"analyzing — thinking · 0:04",
		"analyzing — thinking · 0:07",
		"analyzing — listing what the sources show · 1 claim · 0:09",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("progress lines:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// The framework keeps only the content delta of a streamed event, so the
// reasoning has to be read off the body on its way through. It reaches the
// views as Thinking events; the status says the model is thinking, and no
// longer carries a copy of the reasoning, which every view dropped and the
// timeline kept once per status.
func TestStreamedReasoningReachesTheThinkingEvents(t *testing.T) {
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"\",\"reasoning\":\"Weigh c3 against c5\"}}]}\n\n")
		fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"The report.\"},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "m", ModelCallTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var lines, thought []string
	a.(interface{ SetStatus(func(string)) }).SetStatus(func(msg string) { mu.Lock(); lines = append(lines, msg); mu.Unlock() })
	a.(interface {
		SetThinking(func(string, string, bool))
	}).SetThinking(func(text, _ string, _ bool) { mu.Lock(); thought = append(thought, text); mu.Unlock() })

	sum, err := a.Summarize(context.Background(), "p")
	if err != nil {
		t.Fatal(err)
	}
	if sum.Report != "The report." {
		t.Errorf("report = %q, want the content alone", sum.Report)
	}
	mu.Lock()
	defer mu.Unlock()
	if got := strings.Join(thought, ""); got != "Weigh c3 against c5" {
		t.Errorf("reasoning sent = %q, want it whole", got)
	}
	if !slices.Contains(lines, "writing the report — thinking · 0:00") {
		t.Errorf("no status said the model was thinking:\n%s", strings.Join(lines, "\n"))
	}
	for _, l := range lines {
		if strings.Contains(l, "\n") {
			t.Errorf("a status carried more than its line: %q", l)
		}
	}
	if got := streamedReasoning([]byte(`data: {"choices":[{"delta":{"reasoning_content":"x"}}]}`)); got != "x" {
		t.Errorf("reasoning_content = %q, want x", got)
	}
	// A log has no row to replace, so it keeps the status line alone.
	var logged string
	(&impl{logf: func(m string) { logged = m }}).status("writing the report — thinking · 0:00\nWeigh c3")
	if logged != "writing the report — thinking · 0:00" {
		t.Errorf("logged %q, want the status line without the reasoning", logged)
	}
}

// Without JSON mode the model's syntax is its own. A trailing comma or an
// unescaped quote inside a claim used to fail the parse and turn the whole
// analysis into prose with no claims.
func TestBrokenAnalysisJSONIsRepaired(t *testing.T) {
	a := parseAnalysis(`Here it is: {"answer":"the N70","claims":[{"id":"c1","claim":"the "N70" has 32 GB","sources":["https://a.example"]},],}`)
	if len(a.Claims) != 1 || a.Claims[0].Text != `the "N70" has 32 GB` {
		t.Errorf("claims = %+v, want the one claim with its quotes", a.Claims)
	}
}

// Repair would complete an answer cut off at the output limit into a valid
// object, and the claims and conclusions after the cut would vanish without a
// trace. The limit fails the JSON phases instead; the report keeps its text.
func TestCutOffAnswerFailsTheJSONPhases(t *testing.T) {
	var calls atomic.Int32
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"{\\\"answer\\\":\\\"x\\\",\\\"claims\\\":[{\\\"id\\\":\\\"c1\\\"}\"},\"finish_reason\":\"length\"}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "m",
		ModelCallTimeout: 5 * time.Second, ModelCallRetries: 2})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Analyze(context.Background(), "p"); !errors.Is(err, errCutOff) {
		t.Errorf("Analyze err = %v, want the cut-off reported", err)
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("%d requests for an answer that stops at the same limit, want 1", n)
	}
	sum, err := a.Summarize(context.Background(), "p")
	if err != nil || !strings.Contains(sum.Report, `"answer"`) {
		t.Errorf("Summarize = %+v, %v; want the cut-off text kept", sum, err)
	}
	// Kept, it is a report shorter than asked for a known reason, which the
	// finished run says beside its page count.
	if err == nil && !sum.CutOff {
		t.Error("the kept cut-off report is not marked cut off")
	}
	// An instant answer is kept the same way, and says so the same way.
	if ans, err := a.Answer(context.Background(), "p"); err != nil || !ans.CutOff {
		t.Errorf("Answer = %+v, %v; want the cut-off answer kept and marked", ans, err)
	}
}

// A follow-up had only its query, so the row searching it was named after the
// query and cut off. Each can now come with a name; a plain query still works.
func TestFollowUpsCarryTheirNames(t *testing.T) {
	a := parseAnalysis(`{"answer":"A","follow_up_queries":[{"name":"LLM inference","query":"n70 x900 llama benchmark"},"plain query"]}`)
	if len(a.FollowUp) != 2 || a.FollowUp[0] != "n70 x900 llama benchmark" || a.FollowUp[1] != "plain query" {
		t.Errorf("follow-ups = %q", a.FollowUp)
	}
	if len(a.FollowUpNames) != 1 || a.FollowUpNames["n70 x900 llama benchmark"] != "LLM inference" {
		t.Errorf("names = %v, want the one name given", a.FollowUpNames)
	}
}

// The analysis progress counted "sections": a sum of unrelated keys that said
// nothing about what the model was writing.
func TestAnalysisUnitNamesTheStage(t *testing.T) {
	for _, tc := range []struct{ partial, want string }{
		{`{"interpretation":"`, "reading the question"},
		{`{"interpretation":"x","answer":"`, "drafting the answer"},
		{`{"claims":[{"id":"c1","claim":"a"},{"id":"c2","claim":"b"`, "listing what the sources show · 2 claims"},
		{`{"claims":[{"claim":"a"}],"conclusions":[{"statement":"s","claims":["c1"]`, "drawing conclusions · 1 claim"},
		{`{"claims":[{"claim":"a"}],"gaps":["`, "noting what is still unknown · 1 claim"},
	} {
		if _, got := analysisUnit(tc.partial); got != tc.want {
			t.Errorf("analysisUnit(%s) = %q, want %q", tc.partial, got, tc.want)
		}
	}
}

// A model that sends nothing at all produced no callbacks, so the wait line
// never ticked and a dead stream looked exactly like a slow one.
func TestProgressTicksThroughSilence(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	report, stop := tickProgress(func(string) { mu.Lock(); calls++; mu.Unlock() }, 5*time.Millisecond)
	report("")
	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		n := calls
		mu.Unlock()
		if n >= 3 || time.Now().After(deadline) {
			break
		}
		time.Sleep(time.Millisecond)
	}
	stop()
	mu.Lock()
	after := calls
	mu.Unlock()
	if after < 3 {
		t.Fatalf("progress was called %d times through a silent stream, want ticks", after)
	}
	time.Sleep(20 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if calls != after {
		t.Errorf("progress kept ticking after stop: %d -> %d", after, calls)
	}
}

// humanizeTopic capitalised the first *byte* of a word. A leading multi-byte
// rune was split in half, and the name reached the brief, the live tree and
// the exported notes as mojibake.
func TestHumanizeTopicKeepsNonASCIINames(t *testing.T) {
	for name, want := range map[string]string{
		"élan vital":     "Élan Vital",
		"ökonomie":       "Ökonomie",
		"日本語 sources":    "日本語 Sources",
		"état_de_l_art":  "État De L Art",
		"model_overview": "Model Overview",
	} {
		if got := humanizeTopic(name); got != want {
			t.Errorf("humanizeTopic(%q) = %q, want %q", name, got, want)
		}
	}
}

// A finding with no text is not evidence. The LLM search path accepted
// {"title":"T"} as a source, counted it and sent a blank entry to analysis.
func TestFindingsWithoutContentAreDropped(t *testing.T) {
	got := parseSearchResults(`{"findings":[{"title":"T","url":"https://a.example"},{"title":"U","content":"  "},{"title":"V","content":"real text"}]}`, "q")
	if len(got) != 1 || got[0].Title != "V" {
		t.Errorf("findings = %+v, want only the one with content", got)
	}
}

// Web search needed both SearXNG and Firecrawl: with SearXNG alone the run
// silently used the model as its search engine. Snippets are real results.
func TestSearXNGAloneEnablesWebSearch(t *testing.T) {
	var modelCalls atomic.Int32
	model := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { modelCalls.Add(1) }))
	defer model.Close()
	sx := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"results":[{"title":"Go","url":"https://go.dev/","content":"The Go programming language"}]}`)
	}))
	defer sx.Close()
	a, err := New(Config{Scraper: "none", OpenAIAPIKey: "k", OpenAIBaseURL: model.URL, SearXNGURL: sx.URL, ModelCallTimeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	det, err := a.ResearchDetail(context.Background(), "go programming language", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(det.Signals) != 1 || det.Signals[0].Status != "degraded" || det.Signals[0].Code != "noservice" {
		t.Errorf("signals = %+v, want one snippet-only source", det.Signals)
	}
	if modelCalls.Load() != 0 {
		t.Error("the model was asked to search although SearXNG was configured")
	}
}

// A search backend that refused (rate limit, challenge, outage) was replaced
// by the model inventing findings, URLs and all — which then counted as
// sources. With public instances a refusal is routine. The model may now name
// URLs to fetch instead, but what it says of them is never a finding: when
// none can be read, the refusal is the run's error, as before.
func TestFailedSearchIsNotReplacedByTheModel(t *testing.T) {
	var modelCalls atomic.Int32
	model := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		modelCalls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"{\\\"findings\\\":[{\\\"title\\\":\\\"T\\\",\\\"content\\\":\\\"invented\\\",\\\"url\\\":\\\"https://127.0.0.1/\\\"}]}\"},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer model.Close()
	sx := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer sx.Close()
	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: model.URL, SearXNGURL: sx.URL, ModelCallTimeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	det, err := a.ResearchDetail(context.Background(), "q", nil)
	if err == nil {
		t.Fatalf("a refused search returned findings: %+v", det)
	}
	if got := tools.SearchStatus(err); got != "rate-limited" {
		t.Errorf("SearchStatus = %q, want rate-limited (err: %v)", got, err)
	}
	if modelCalls.Load() != 1 {
		t.Errorf("the model was asked %d times, want once, for URLs to fetch", modelCalls.Load())
	}
}

// A free model's daily cap does not clear until 00:00 UTC, but the retry loop
// treated it like a blip: three attempts and 7× the call budget spent on a
// condition that could not change. It fails at once, naming the ceiling —
// whether the 429 arrives as a status or as an error event mid-stream.
func TestDailyFreeModelLimitFailsFast(t *testing.T) {
	const body = `{"error":{"message":"Rate limit exceeded: free-models-per-day. Add 10 credits to unlock 1000 free model requests per day","code":429}}`
	for name, handler := range map[string]http.HandlerFunc{
		"status": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, body)
		},
		"mid-stream": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: %s\n\n", body)
		},
	} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				handler(w, r)
			}))
			defer srv.Close()
			a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "openrouter/free",
				ModelCallTimeout: 5 * time.Second, ModelCallRetries: 2})
			if err != nil {
				t.Fatal(err)
			}
			_, err = a.Summarize(context.Background(), "p")
			if err == nil || !strings.Contains(err.Error(), "daily") || !strings.Contains(err.Error(), "00:00 UTC") {
				t.Errorf("err = %v, want the daily-limit explanation", err)
			}
			if n := calls.Load(); n != 1 {
				t.Errorf("%d requests for a limit that cannot clear today, want 1", n)
			}
		})
	}
}

// An expired key was retried like a blip: the planner sat through 4m and 8m
// deadlines before reporting a 401 that no retry could fix.
func TestRejectedKeyFailsFast(t *testing.T) {
	var calls atomic.Int32
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"error":{"message":"API key expired.","code":401}}`)
	}))
	defer srv.Close()
	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "m",
		ModelCallTimeout: 5 * time.Second, ModelCallRetries: 2})
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.Summarize(context.Background(), "p")
	if err == nil || !strings.Contains(err.Error(), "OPENAI_API_KEY") || !strings.Contains(err.Error(), "API key expired") {
		t.Errorf("err = %v, want the key named and the provider's reason kept", err)
	}
	// The SDK's text is the request line and the raw JSON body, which buried
	// the one actionable line.
	if err != nil && (strings.Contains(err.Error(), srv.URL) || strings.Contains(err.Error(), `"code"`)) {
		t.Errorf("err = %v, want the provider's HTTP dump left out", err)
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("%d requests with a rejected key, want 1", n)
	}
}

// A per-minute 429 says when to come back. Retrying after the fixed half
// second instead hit the same limit again and spent the retry.
func TestRateLimitRetryWaitsForRetryAfter(t *testing.T) {
	var calls atomic.Int32
	var first time.Time
	var waited time.Duration
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			first = time.Now()
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"error":{"message":"Rate limit exceeded: free-models-per-min","code":429}}`)
			return
		}
		waited = time.Since(first)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()
	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "m",
		ModelCallTimeout: 5 * time.Second, ModelCallRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ResearchDetail(context.Background(), "q", nil); err != nil {
		t.Fatal(err)
	}
	if waited < 900*time.Millisecond {
		t.Errorf("retried after %v, want the 1s Retry-After honoured", waited)
	}
}

// The provider host is recorded with the model; the key never is, even when
// it was written into the URL.
func TestModelInfoNamesHostWithoutCredentials(t *testing.T) {
	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: "https://user:secret@openrouter.ai/api/v1", OpenAIModel: "openrouter/free"})
	if err != nil {
		t.Fatal(err)
	}
	model, host := a.(*impl).ModelInfo()
	if model != "openrouter/free" || host != "openrouter.ai" {
		t.Errorf("ModelInfo = %q, %q", model, host)
	}
}

// A run through the Pi extension's bridge reported "via 127.0.0.1": the
// bridge's loopback address, not a provider. Under a harness the provider is
// the model's first segment; without one a loopback host names none.
func TestModelInfoNamesNoLoopbackProvider(t *testing.T) {
	cases := []struct {
		name, base, model, harness string
		provider                   string
	}{
		{"harness", "http://127.0.0.1:41234/v1", "someprov/vendor/model-x", "Pi", "someprov"},
		{"harness, unsegmented model", "http://127.0.0.1:41234/v1", "model-x", "Pi", ""},
		{"loopback v4", "http://127.0.0.1:8000/v1", "model-x", "", ""},
		{"loopback v6", "http://[::1]:8000/v1", "model-x", "", ""},
		{"localhost", "http://localhost:11434/v1", "model-x", "", ""},
		{"absolute localhost", "http://localhost.:9/v1", "model-x", "", ""},
		{"absolute sub.localhost", "http://foo.localhost.:9/v1", "model-x", "", ""},
		{"remote", "https://api.example.com/v1", "model-x", "", "api.example.com"},
	}
	for _, c := range cases {
		a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: c.base, OpenAIModel: c.model, Harness: c.harness})
		if err != nil {
			t.Fatal(err)
		}
		model, provider := a.(*impl).ModelInfo()
		if model != c.model || provider != c.provider || a.(*impl).Harness() != c.harness {
			t.Errorf("%s: ModelInfo = %q, %q, harness %q", c.name, model, provider, a.(*impl).Harness())
		}
		d := Config{OpenAIBaseURL: c.base, OpenAIModel: c.model, Harness: c.harness}.Describe()
		if d.Provider != c.provider || d.Line != ModelLine(model, provider, c.harness) {
			t.Errorf("%s: Describe = %+v, want the run's provider %q and line", c.name, d, c.provider)
		}
	}
}

// The setup page said "Pi claude-opus-5-5 (...)" for provider claude with a
// harness set, a run that never goes through the harness and whose report
// names none.
func TestClaudeTransportHasNoHarness(t *testing.T) {
	d := Config{Provider: "claude", ClaudeAPIOnly: true, ClaudeModel: "c", AnthropicBaseURL: "https://api.anthropic.com",
		Harness: "Pi"}.Describe()
	if d.Harness != "" || d.Line != "c via api.anthropic.com" {
		t.Errorf("Describe = %+v, want no harness", d)
	}
}

func TestModelLine(t *testing.T) {
	cases := []struct{ model, provider, harness, want string }{
		{"someprov/vendor/model-x", "someprov", "Pi", "Pi vendor/model-x (someprov)"},
		{"model-x", "", "Pi", "Pi model-x"},
		{"model-x", "api.example.com", "", "model-x via api.example.com"},
		{"model-x", "", "", "model-x"},
	}
	for _, c := range cases {
		if got := ModelLine(c.model, c.provider, c.harness); got != c.want {
			t.Errorf("ModelLine(%q, %q, %q) = %q, want %q", c.model, c.provider, c.harness, got, c.want)
		}
	}
}

// With a router alias the model that wrote the report is the provider's
// choice, reported in each response's "model" field — which the agent
// framework drops. It is read off the wire so the run can record it.
func TestModelInfoRecordsTheServedModel(t *testing.T) {
	var clarified atomic.Bool
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The clarify call is answered without streaming, so it is asked
		// again: one model served both. The report streams from another.
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), `"stream":true`) && clarified.Load() {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"model\":\"meta/llama:free\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"report\"}}]}\n\ndata: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"1","object":"chat.completion","model":"google/gemma:free","choices":[{"index":0,"message":{"role":"assistant","content":"{}"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()
	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "openrouter/free", ModelCallTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Clarify(context.Background(), "q"); err != nil {
		t.Fatal(err)
	}
	clarified.Store(true)
	if _, err := a.Summarize(context.Background(), "p"); err != nil {
		t.Fatal(err)
	}
	if got := a.(*impl).ServedModels(); strings.Join(got, ",") != "google/gemma:free,meta/llama:free" {
		t.Errorf("served models = %q", got)
	}
}

func TestCancelledProviderDialPreservesCancellation(t *testing.T) {
	cause := &net.OpError{Op: "dial", Err: context.Canceled}
	if err := providerUnreachable("http://example.com", "OPENAI_BASE_URL", cause); !errors.Is(err, context.Canceled) {
		t.Fatalf("dial cancellation lost: %v", err)
	}
}

func TestProviderFailuresDoNotExposeURLCredentials(t *testing.T) {
	endpoint := "https://user:sekret@example.com/v1"
	cause := &url.Error{Op: "Post", URL: endpoint + "/chat/completions", Err: &net.OpError{Op: "dial", Err: context.Canceled}}
	err := providerUnreachable(endpoint, "OPENAI_BASE_URL", cause)
	if strings.Contains(err.Error(), "user:") || strings.Contains(err.Error(), "sekret") {
		t.Fatalf("credentials exposed: %v", err)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("redaction lost cause: %v", err)
	}
	// The fallback label once went through the redactor and came out escaped.
	if err := providerUnreachable("", "OPENAI_BASE_URL", cause); !strings.Contains(err.Error(), "at the configured provider (") {
		t.Fatalf("empty base URL: %v", err)
	}
}

func TestDoctorFailuresDoNotExposeURLCredentials(t *testing.T) {
	for _, code := range []int{http.StatusUnauthorized, http.StatusOK} {
		srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(code)
			fmt.Fprint(w, "invalid JSON")
		}))
		endpoint := strings.Replace(srv.URL, "://", "://user:sekret@", 1)
		_, err := getJSON(context.Background(), nil, endpoint, "key")
		srv.Close()
		if err == nil || strings.Contains(err.Error(), "user:") || strings.Contains(err.Error(), "sekret") {
			t.Fatalf("doctor error not redacted: %v", err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := getJSON(ctx, nil, "http://user:sekret@example.com", "key")
	if err == nil || strings.Contains(err.Error(), "sekret") || !errors.Is(err, context.Canceled) {
		t.Fatalf("doctor transport error: %v", err)
	}
}

func TestFinalizingFindingsDoesNotMutateTheCallerSlice(t *testing.T) {
	input := []Finding{{Title: "empty"}, {Title: "kept", Content: "page text"}}
	before := slices.Clone(input)
	got := finalizeFindings(input, "query")
	if len(got) != 1 || got[0].Query != "query" || got[0].Confidence != "medium" {
		t.Fatalf("finalized findings: %+v", got)
	}
	if !reflect.DeepEqual(input, before) {
		t.Fatalf("caller findings changed: %+v, want %+v", input, before)
	}
	got[0].Title = "changed output"
	if !reflect.DeepEqual(input, before) {
		t.Fatalf("output aliases caller findings: %+v", input)
	}
}

// The raw output was the fallback answer even when it decoded as JSON, so an
// object with no "answer" key became the answer itself — fenced, it slipped
// past the malformed-analysis retry and reached the summary and the report.
func TestAnalysisWithoutAnswerKeyHasNoAnswer(t *testing.T) {
	for _, out := range []string{
		`{"topics":[{"name":"x"}]}`,
		"```json\n{\"interpretation\":\"reading\"}\n```",
	} {
		if got := parseAnalysis(out).Answer; got != "" {
			t.Errorf("parseAnalysis(%q).Answer = %q, want empty", out, got)
		}
	}
	if got := parseAnalysis("Some prose answer").Answer; got != "Some prose answer" {
		t.Errorf("prose output lost as the answer: %q", got)
	}
}

// planMessages runs one Plan call and returns its messages by role.
func planMessages(t *testing.T, instructions, question string, b Breadth) map[string]string {
	t.Helper()
	got := map[string]string{}
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		for _, m := range req.Messages {
			got[m.Role] += string(m.Content)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"{\\\"subtopics\\\":[{\\\"name\\\":\\\"A\\\"}]}\"}}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "m",
		ModelCallTimeout: 5 * time.Second, PlanningInstructions: instructions})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Plan(context.Background(), question, b, nil); err != nil {
		t.Fatal(err)
	}
	return got
}

// planner_instructions became the system message, and the built-in planner
// text was sent again as the user message, so an edited agent.yaml could
// not change what the planner was told: the Go copy rode along on every
// call, contradicting it ("as many as the request asks for" against
// "exactly %d"). The user message carries only the breadth and the question.
func TestPlannerInstructionsComeOnlyFromTheConfig(t *testing.T) {
	msgs := planMessages(t, "CUSTOM_PLANNER_SYSTEM", "Is Valkey faster than Redis?", Breadth{Max: 3})
	if !strings.Contains(msgs["system"], "CUSTOM_PLANNER_SYSTEM") {
		t.Errorf("system message = %s, want the configured instructions", msgs["system"])
	}
	user := msgs["user"]
	if strings.Contains(user, "Decompose the following question") {
		t.Errorf("the built-in planner instructions still ride in the user message: %s", user)
	}
	if !strings.Contains(user, "3") || !strings.Contains(user, "Is Valkey faster than Redis?") {
		t.Errorf("user message lost the breadth or the question: %s", user)
	}
}

// With no planner_instructions configured the fallback system message was
// the built-in text with its "%d" unformatted.
func TestPlannerFallbackInstructionsAreComplete(t *testing.T) {
	for _, n := range []int{0, -1, 5} {
		msgs := planMessages(t, "", "q", Breadth{Max: n})
		if strings.Contains(msgs["system"], "%d") || !strings.Contains(msgs["system"], "Respond ONLY with JSON") {
			t.Errorf("subTopics %d: fallback system message = %s", n, msgs["system"])
		}
		if !strings.ContainsAny(msgs["user"], "0123456789") {
			t.Errorf("subTopics %d: the user message names no breadth: %s", n, msgs["user"])
		}
	}
}

// slowStream is an OpenAI-compatible server that streams n deltas of kind
// (content or reasoning_content), one every gap, then a closing answer: a
// model that is working the whole time, just for longer than the timeout.
// With n < 0 it streams until the client goes away.
func slowStream(t *testing.T, kind string, n int, gap time.Duration) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var requests atomic.Int64
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		send := func(field, s string) {
			fmt.Fprintf(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",%q:%q}}]}\n\n", field, s)
			flusher.Flush()
		}
		for i := 0; n < 0 || i < n; i++ {
			send(kind, "step ")
			select {
			case <-time.After(gap):
			case <-r.Context().Done():
				return
			}
		}
		send("content", "the report")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv, &requests
}

// A streamed call that was still sending its answer was killed at a fixed
// deadline and started over: a fact-check two minutes in, reasoning seconds
// earlier, ran its whole second attempt again. The timeout is silence, not
// duration, for both the answer and the reasoning before it.
func TestStreamedCallIsNotCutOffWhileItStreams(t *testing.T) {
	for _, kind := range []string{"content", "reasoning_content"} {
		t.Run(kind, func(t *testing.T) {
			srv, requests := slowStream(t, kind, 8, 40*time.Millisecond)
			a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "m",
				ModelCallTimeout: 100 * time.Millisecond, ModelCallRetries: 2})
			if err != nil {
				t.Fatal(err)
			}
			got, err := a.Summarize(context.Background(), "p")
			if err != nil {
				t.Fatalf("a call streaming for 320ms under a 100ms timeout failed: %v", err)
			}
			if !strings.Contains(got.Report, "the report") {
				t.Errorf("report = %q", got.Report)
			}
			if n := requests.Load(); n != 1 {
				t.Errorf("a call that never went quiet was sent %d times, want once", n)
			}
		})
	}
}

// Anthropic's thinking reaches the run through the body sniffer; it has to
// count as the model being heard from, or a long think before the first word
// is a stall.
func TestStreamedThinkingKeepsAnAnthropicCallAlive(t *testing.T) {
	noClaudeCode(t)
	var requests atomic.Int64
	api := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		event := func(v map[string]any) {
			b, _ := json.Marshal(v)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", v["type"], b)
			flusher.Flush()
		}
		event(map[string]any{"type": "message_start", "message": map[string]any{
			"id": "msg_1", "type": "message", "role": "assistant", "model": "m", "content": []any{},
			"usage": map[string]any{"input_tokens": 10, "output_tokens": 1}}})
		event(map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "thinking", "thinking": "", "signature": ""}})
		for range 8 {
			event(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "thinking_delta", "thinking": "weigh c3 "}})
			time.Sleep(40 * time.Millisecond)
		}
		event(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "signature_delta", "signature": "sig"}})
		event(map[string]any{"type": "content_block_stop", "index": 0})
		event(map[string]any{"type": "content_block_start", "index": 1, "content_block": map[string]any{"type": "text", "text": ""}})
		event(map[string]any{"type": "content_block_delta", "index": 1, "delta": map[string]any{"type": "text_delta", "text": "the report"}})
		event(map[string]any{"type": "content_block_stop", "index": 1})
		event(map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": "end_turn"}, "usage": map[string]any{"output_tokens": 20}})
		event(map[string]any{"type": "message_stop"})
	}))
	t.Cleanup(api.Close)
	a, err := New(Config{Provider: "claude", ClaudeModel: "claude-opus-5-5", AnthropicAPIKey: "sk",
		AnthropicBaseURL: api.URL, ModelCallTimeout: 100 * time.Millisecond, ModelCallRetries: 2})
	if err != nil {
		t.Fatal(err)
	}
	got, err := a.Summarize(context.Background(), "p")
	if err != nil {
		t.Fatalf("a call thinking for 320ms under a 100ms timeout failed: %v", err)
	}
	if !strings.Contains(got.Report, "the report") {
		t.Errorf("report = %q", got.Report)
	}
	if n := requests.Load(); n != 1 {
		t.Errorf("a call that kept thinking was sent %d times, want once", n)
	}
}

// With silence as the timeout, a model that never goes quiet — one repeating
// itself, on a server sent no output limit — would hold a phase for as long
// as it streamed. The ceiling stops it, once: the same prompt runs as long
// again, so it is not retried.
func TestStreamedCallStopsAtTheCeiling(t *testing.T) {
	srv, requests := slowStream(t, "content", -1, 10*time.Millisecond)
	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "m",
		ModelCallTimeout: 200 * time.Millisecond, ModelCallRetries: 2})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err = a.Summarize(context.Background(), "p")
	if !errors.Is(err, errStillStreaming) {
		t.Fatalf("err = %v, want the ceiling", err)
	}
	if !strings.Contains(err.Error(), "model_call_timeout") {
		t.Errorf("the error must name the setting that raises the ceiling: %v", err)
	}
	if n := requests.Load(); n != 1 {
		t.Errorf("a call stopped at the ceiling was sent %d times, want once", n)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("a 1s ceiling took %s", elapsed)
	}
}

// A stream that goes quiet is a timeout: retried with a longer wait, and
// reported as a deadline. Never as context.Canceled, which the run reports as
// the reader pressing Esc, a stop rather than a failure.
func TestSilentStreamIsADeadlineNotACancel(t *testing.T) {
	var requests atomic.Int64
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)
	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "m",
		ModelCallTimeout: 200 * time.Millisecond, ModelCallRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.Summarize(context.Background(), "p")
	if !errors.Is(err, errSilent) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want silence reported as a deadline", err)
	}
	if errors.Is(err, context.Canceled) {
		t.Errorf("a timeout must not read as a cancellation: %v", err)
	}
	if n := requests.Load(); n != 2 {
		t.Errorf("want one silent attempt and one retry, got %d requests", n)
	}
}

// A typo in the question ("overalll") titled the report, its files and the
// history entry. The planner now returns the question with typos fixed, and
// only a word-for-word spelling fix is taken: an edit bound on the whole
// question let a "fix" drop "not" or change a version, and the run would
// research something the reader never asked.
func TestPlannerFixesTyposButNotTheQuestion(t *testing.T) {
	asked := "Best cloud storage provider for personal files\noveralll"
	for _, c := range []struct{ proposed, want string }{
		// Fixed in the question's own lines: the fix is written as one, and
		// taken as it is it flattened a question laid out over several.
		{"Best cloud storage provider for personal files overall", "Best cloud storage provider for personal files\noverall"},
		{"Best cloud storage provider for personal files overalll", ""},
		{"Which cloud storage provider has the lowest price per terabyte for families?", ""},
		{"", ""},
	} {
		checkFix(t, asked, c.proposed, c.want)
	}
	for asked, proposed := range map[string]string{
		"Which drugs are not safe during pregnancy?": "Which drugs are safe during pregnancy?",
		"Compare Go 1.26 and Rust":                   "Compare Go 1.25 and Rust",
		"Is Go 1.26 faster":                          "Is Go 126 faster",
		"Is 10.00 mg a safe dose":                    "Is 1000 mg a safe dose",
		"Why is -1000 smaller":                       "Why is 1000 smaller",
		"Is 5% enough":                               "Is 5 enough",
		"Why is −1000 smaller":                       "Why is 1000 smaller",
		"Is <5% enough":                              "Is >5% enough",
		"Learn C++ fast":                             "Learn C# fast",
		"Is .5 enough":                               "Is 5 enough",
		"best modules for dev boards":                "Best modules for development boards",
		"Is it safe to fly now":                      "Is it safe to fly not",
		"What is best way to learn Go":               "What is the best way to learn Go",
	} {
		checkFix(t, asked, proposed, "")
	}
	checkFix(t, "Waht is the bset cloud stoarge?", "What is the best cloud storage?", "What is the best cloud storage?")
	// Case, hyphens and the punctuation around words make a title, and
	// counting them refused this whole fix over "Best-selling" and "etc.)".
	title := "Best-selling modules for dev boards (Arduino, Raspberry Pi, ESP32, etc.)"
	checkFix(t, "best selling modules for dev boards (arduino, raspberry pi, esp32, etc", title, title)
	// Over two lines the same fix joins two words, so it has no place in the
	// question's lines: the question is kept as typed.
	checkFix(t, "best selling modules for dev boards (arduino,\nraspberry pi, esp32, etc", title, "")
	checkFix(t, "Why is (-1000) smaller", "Why is -1000 smaller?", "Why is -1000 smaller?")
}

// checkFix plans asked with a planner that proposes proposed as its fix.
func checkFix(t *testing.T, asked, proposed, want string) {
	t.Helper()
	out := `{"question":` + strconv.Quote(proposed) + `,"subtopics":[{"name":"Pricing"}]}`
	a := &impl{plan: func(context.Context, string) (string, error) { return out, nil }}
	got, err := a.Plan(context.Background(), asked, Breadth{Max: 3}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Question != want {
		t.Errorf("%q fixed as %q: question = %q, want %q", asked, proposed, got.Question, want)
	}
}

// The planning line read "(up to 2m0s, effort low)": Duration.String's
// spelling, and an effort level the reader did not choose and cannot act on
// while waiting.
func TestRoundDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		2 * time.Minute:                  "2m",
		90 * time.Second:                 "1m30s",
		45 * time.Second:                 "45s",
		time.Hour:                        "1h",
		time.Hour + 5*time.Minute:        "1h5m",
		time.Hour + 5*time.Second:        "1h0m5s",
		2*time.Minute + time.Millisecond: "2m",
	} {
		if got := roundDuration(d); got != want {
			t.Errorf("roundDuration(%v) = %q, want %q", d, got, want)
		}
	}
}

// "Plan exactly 4 sub-topics" gave every question four branches, a one-fact
// question included. Without Exact the count is a ceiling the planner is
// told to stay under when the question needs fewer; with it, the old request.
func TestPlanPromptAsksForAnExactCountOnlyWhenExact(t *testing.T) {
	adaptive := planPrompt("q", Breadth{Max: 4})
	if strings.Contains(adaptive, "exactly") || !strings.Contains(adaptive, "Plan at most 4") || !strings.Contains(adaptive, `"scope"`) {
		t.Errorf("adaptive breadth prompt = %q", adaptive)
	}
	if exact := planPrompt("q", Breadth{Max: 5, Exact: true}); !strings.HasPrefix(exact, "Plan exactly 5 sub-topics.") {
		t.Errorf("exact breadth prompt = %q", exact)
	}
	if none := planPrompt("q", Breadth{}); !strings.Contains(none, fmt.Sprintf("at most %d", defaultSubTopicCount)) {
		t.Errorf("unset breadth prompt = %q, want the default ceiling", none)
	}
}

// The planner's scope is read beside its sub-topics, and only the known
// ones are taken: a label the caller holds a count to cannot be free text.
func TestParsePlanScope(t *testing.T) {
	for out, want := range map[string]string{
		`{"scope":"narrow","subtopics":[{"name":"a"}]}`: ScopeNarrow,
		`{"scope":" Comparison ","subtopics":[]}`:       ScopeComparison,
		`{"scope":"multi-part"}`:                        ScopeMultiPart,
		`{"scope":"huge","subtopics":[{"name":"a"}]}`:   "",
		`{"subtopics":[{"name":"a"}]}`:                  "",
		"```json\n{\"scope\":\"narrow\"}\n```":          ScopeNarrow,
	} {
		if got := parsePlanScope(out); got != want {
			t.Errorf("parsePlanScope(%s) = %q, want %q", out, got, want)
		}
	}
}

// A report written tables first gave the executive summary its first twelve
// table rows: the summary skips a table as it skips a heading.
func TestExecutiveSummarySkipsATable(t *testing.T) {
	report := "## Comparison\n\n| Option | Cost |\n|---|---|\n| A | 1 |\n\nA costs least where it applies.\n"
	if got := extractExecutive(report); got != "A costs least where it applies." {
		t.Errorf("executive = %q, want the first paragraph of prose", got)
	}
}

// The default report's shape had one spelling per channel ("standard" from
// config, "" from an old plan), and a default run would have sent the
// summarizer a shape for it; a misspelt format must not run as standard.
func TestReportSpecNormalized(t *testing.T) {
	for _, tc := range []struct {
		in   ReportSpec
		want ReportSpec
	}{
		{ReportSpec{Format: "standard", Tables: "auto"}, ReportSpec{}},
		{ReportSpec{Format: " Brief ", Words: 200, Tables: "NONE"}, ReportSpec{Format: "brief", Words: 200, Tables: "none"}},
	} {
		if got, err := tc.in.Normalized(); err != nil || got != tc.want {
			t.Errorf("%+v: %+v, %v; want %+v", tc.in, got, err, tc.want)
		}
	}
	if got, err := (ReportSpec{Format: "standard", Pages: 10}).Normalized(); err != nil || got != (ReportSpec{Pages: 10}) {
		t.Errorf("pages: %+v, %v", got, err)
	}
	// Words and pages are one length asked two ways: both is refused, with
	// the help that says what to do, never one silently chosen.
	if _, err := (ReportSpec{Words: 1000, Pages: 10}).Normalized(); !errors.Is(err, ErrTwoLengths) {
		t.Errorf("words and pages: %v, want ErrTwoLengths", err)
	}
	for _, bad := range []ReportSpec{{Format: "breif"}, {Tables: "lots"}, {Words: -1}, {Words: MaxReportWords + 1},
		{Pages: -1}, {Pages: MaxReportPages + 1}} {
		if _, err := bad.Normalized(); err == nil {
			t.Errorf("%+v was accepted", bad)
		}
	}
}

// Every other scalar the checker writes is trimmed, its status was not:
// "supported " fell through to unrecognized, and the claim the checker
// supported blocked everything resting on it.
func TestVerdictStatusIsTrimmed(t *testing.T) {
	fc := parseFactCheck(`{"verdicts":[{"id":"c1","status":"Supported \n","reason":"r"}]}`)
	if len(fc.Verdicts) != 1 || fc.Verdicts[0].Status != "supported" {
		t.Errorf("verdicts = %+v, want status supported", fc.Verdicts)
	}
}

// The heading test cut a byte off the end of a CJK sentence, which matched
// no full stop: a bold one-sentence Japanese report was read as a heading
// and its executive summary came back empty.
func TestBoldCJKSentenceIsNotAHeading(t *testing.T) {
	if IsEmphasizedHeading("**これは重要な発見です。**") {
		t.Error("a bold Japanese sentence was read as a heading")
	}
	if !IsEmphasizedHeading("**概要**") {
		t.Error("a bold Japanese heading was read as a sentence")
	}
}

// A gap written as an object was read as an empty string, and the prompt
// and the exports got a bare "- " bullet in its place.
func TestStringListSkipsNonStrings(t *testing.T) {
	a := parseAnalysis(`{"answer":"a","gaps":[{"gap":"x"},"  ","real gap"]}`)
	if len(a.Gaps) != 1 || a.Gaps[0] != "real gap" {
		t.Errorf("gaps = %q, want only the real gap", a.Gaps)
	}
}

// A comma in a password or a query was read as the end of an address, and an
// address without a scheme was never searched for a userinfo: both were shown
// with their credentials.
func TestEndpointCredentialsAreRedactedAroundCommasAndWithoutAScheme(t *testing.T) {
	for raw, want := range map[string]string{
		"https://u:pa,ssw@h.example/v1":               "https://h.example/v1",
		"u:passw@h:8888":                              "h:8888",
		"u:pa,ssw@h:8888":                             "h:8888",
		"https://h/v1?key=a,secret":                   "https://h/v1?redacted",
		"https://h/v1#a,secret":                       "https://h/v1",
		"http://a.example:1, http://u:pw@b.example:2": "http://a.example:1,http://b.example:2",
		"a.example:1,b.example:2":                     "a.example:1,b.example:2",
		"localhost:8888":                              "localhost:8888",
		"auto":                                        "auto",
		"":                                            "",
	} {
		if got := SafeEndpoint(raw); got != want {
			t.Errorf("SafeEndpoint(%q) = %q, want %q", raw, got, want)
		}
	}
	base := "https://u:pa,ssw@h.example/v1"
	err := endpointError(base, errors.New("POST "+base+": 401"))
	if got := err.Error(); got != "POST https://h.example/v1: 401" {
		t.Errorf("endpointError = %q", got)
	}
}

// Only the userinfo was cleared: a gateway key in the query or the path
// reached stderr, --jsonl, the history and doctor's output.
func TestEndpointKeysAreRedactedOutsideTheUserinfo(t *testing.T) {
	for _, raw := range []string{
		"https://host.example/v1?api_key=sk-secret-123456",
		"https://host.example/sk-secret-123456/v1",
		"https://user:sk-secret-123456@host.example/v1",
		"https://host.example/v1#sk-secret-123456",
	} {
		got := SafeEndpoint(raw)
		if strings.Contains(got, "sk-secret") || !strings.Contains(got, "host.example") {
			t.Errorf("SafeEndpoint(%q) = %q", raw, got)
		}
	}
	if got := SafeEndpoint("https://openrouter.ai/api/v1"); got != "https://openrouter.ai/api/v1" {
		t.Errorf("a plain endpoint changed: %q", got)
	}
	base := "https://host.example/v1?api_key=sk-secret-123456"
	err := endpointError(base, errors.New(`POST "https://host.example/v1/chat/completions?api_key=sk-secret-123456": 401`))
	if strings.Contains(err.Error(), "sk-secret") {
		t.Errorf("request URL kept the key: %v", err)
	}
}

// Every question carried the whole conversation, which is saved and
// reloaded with the run: a long one outgrew the context window and every
// later question failed. Only the latest turns are sent, each bounded.
func TestChatSendsOnlyTheLatestTurns(t *testing.T) {
	var mu sync.Mutex
	var last string
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		last = string(raw)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "1", "object": "chat.completion", "model": "test",
			"choices": []any{map[string]any{"index": 0, "finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": "ok"}}}})
	}))
	defer srv.Close()
	chat, err := NewChat(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "test"}, "overview", nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 20 {
		chat.Turns = append(chat.Turns, Turn{Question: fmt.Sprintf("question number %d", i), Answer: strings.Repeat("a", 10000)})
	}
	if _, err := chat.Ask(context.Background(), "now"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Contains(last, "question number 0\\n") || !strings.Contains(last, "question number 19") {
		t.Errorf("the request does not hold just the latest turns")
	}
	if len(last) > chatTurnsSent*(chatAnswerRunes+200)+2000 {
		t.Errorf("request is %d bytes for %d turns", len(last), len(chat.Turns))
	}
}

// TestEveryCallCarriesTodaysDate: no prompt said what day it was, so the
// model took its training cutoff for the present. The clarifier asked which
// paper was meant by an arXiv ID from the month before, calling it "not yet
// available" and offering last year's ID with the same number instead. The
// date goes on the call itself, so every phase and the reader's own prompts
// get it.
func TestEveryCallCarriesTodaysDate(t *testing.T) {
	var bodies []string
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"id": "1", "object": "chat.completion", "model": "test",
			"choices": []any{map[string]any{"index": 0, "finish_reason": "stop",
				"message": map[string]any{"role": "assistant", "content": `{"questions":[]}`}}},
		})
	}))
	defer srv.Close()

	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "test"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	a.(*impl).now = func() time.Time { return time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC) }
	if _, err := a.Clarify(context.Background(), "Summarize arXiv 2610.05517"); err != nil {
		t.Fatalf("Clarify: %v", err)
	}
	if _, err := a.Analyze(context.Background(), "p"); err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	// Analyze streams; this server does not, so it is asked again unstreamed.
	if len(bodies) < 2 {
		t.Fatalf("%d requests, want one per call", len(bodies))
	}
	for i, b := range bodies {
		if !strings.Contains(b, "Today's date is Friday, 20 November 2026.") {
			t.Errorf("request %d does not carry today's date:\n%s", i+1, b)
		}
	}
}

// planWithSearch runs Plan once per reading against a model double, a
// SearXNG double answering the question's search with results and its
// status search with status ("" fails that search), and a GitHub double
// answering with repos by owner/name. It returns each call's user message
// and how many searches were made.
func planWithSearch(t *testing.T, results, status string, repos map[string]string, readings ...[]Clarification) ([]string, int) {
	t.Helper()
	d := newSearchDoubles(t, results, status, repos)
	for _, r := range readings {
		if _, err := d.a.Plan(context.Background(), "Which static site generator is best?", Breadth{Max: 4}, r); err != nil {
			t.Fatal(err)
		}
	}
	return d.userMessages(), int(d.searches.Load())
}

// searchDoubles is an assistant on a model double that answers every call
// with one sub-topic, a SearXNG double and a GitHub double, as
// planWithSearch describes them, counting what each was asked.
type searchDoubles struct {
	a                  Assistant
	mu                 sync.Mutex
	users              []string
	searches, ghLookup atomic.Int32
}

func (d *searchDoubles) userMessages() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.users)
}

func newSearchDoubles(t *testing.T, results, status string, repos map[string]string) *searchDoubles {
	t.Helper()
	d := &searchDoubles{}
	model := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Stream   bool `json:"stream"`
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		d.mu.Lock()
		for _, m := range req.Messages {
			if m.Role == "user" {
				var text string
				if json.Unmarshal(m.Content, &text) != nil {
					text = string(m.Content)
				}
				d.users = append(d.users, text)
			}
		}
		d.mu.Unlock()
		if !req.Stream {
			// The clarifier's call is not streamed.
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "1", "object": "chat.completion", "model": "m",
				"choices": []any{map[string]any{"index": 0, "finish_reason": "stop",
					"message": map[string]any{"role": "assistant", "content": `{"questions":[]}`}}}})
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"{\\\"subtopics\\\":[{\\\"name\\\":\\\"A\\\"}]}\"}}]}\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(model.Close)
	sx := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.searches.Add(1)
		body := results
		if strings.Contains(r.URL.Query().Get("q"), "archived deprecated") {
			body = status
		}
		if body == "" {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, body)
	}))
	t.Cleanup(sx.Close)
	gh := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.ghLookup.Add(1)
		body, ok := repos[strings.TrimPrefix(r.URL.Path, "/repos/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, body)
	}))
	t.Cleanup(gh.Close)
	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: model.URL, OpenAIModel: "m",
		SearXNGURL: sx.URL, Scraper: "none", ModelCallTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	a.(*impl).github.BaseURL = gh.URL
	d.a = a
	return d
}

// Asked from memory alone, the clarifier took a short product name for the
// senses the model knew of before its cutoff and asked which of those was
// meant, none of them what the name commonly means today; the plan's search,
// which would have shown it, came only after. The clarifier now gets the
// question's results, without the status search's or GitHub's, and the plan
// that follows reuses that search and asks GitHub then.
func TestClarifierIsShownTodaysSearchResults(t *testing.T) {
	results := `{"results":[{"title":"Zeta, the terminal coding agent","url":"https://github.com/example/zeta","content":"Zeta runs in your terminal."}]}`
	status := `{"results":[{"title":"Old Zeta chatbot discontinued","url":"https://news.example/zeta","content":"Shut down."}]}`
	d := newSearchDoubles(t, results, status, map[string]string{"example/zeta": `{"archived":false,"pushed_at":"2026-11-20T08:00:00Z"}`})
	ctx := context.Background()
	q := "How do I extend the Zeta agent?"
	if _, err := d.a.Clarify(ctx, q); err != nil {
		t.Fatal(err)
	}
	users := d.userMessages()
	if len(users) != 1 || !strings.Contains(users[0], "Zeta, the terminal coding agent") ||
		!strings.Contains(users[0], "what its names refer to today") {
		t.Fatalf("clarify prompt lacks the question's results: %q", users)
	}
	if strings.Contains(users[0], "Old Zeta chatbot") || strings.Contains(users[0], "[GitHub:") {
		t.Errorf("clarify prompt carries the plan's status results: %s", users[0])
	}
	if n := d.ghLookup.Load(); n != 0 {
		t.Errorf("the clarifier asked GitHub %d times, want none", n)
	}
	if _, err := d.a.Plan(ctx, q, Breadth{Max: 4}, nil); err != nil {
		t.Fatal(err)
	}
	if n := d.searches.Load(); n != 2 {
		t.Errorf("searches = %d, want the clarifier's pair reused by the plan", n)
	}
	if plan := unfenced(d.userMessages()[1]); !strings.Contains(plan, "[GitHub: last commit 2026-11-20] Zeta") ||
		!strings.Contains(plan, "Old Zeta chatbot") {
		t.Errorf("plan prompt lacks the status results or GitHub's answer: %s", plan)
	}
}

// Without web search, or with it failing, the clarifier asks from memory,
// as it did before it searched.
func TestClarifierWorksWithoutSearchResults(t *testing.T) {
	d := newSearchDoubles(t, "", "", nil)
	if _, err := d.a.Clarify(context.Background(), "q"); err != nil {
		t.Fatal(err)
	}
	if u := d.userMessages(); len(u) != 1 || strings.Contains(u[0], "today's web") {
		t.Errorf("clarify prompt with failed searches: %q", u)
	}
}

// The planner named a comparison's alternatives from the model's memory,
// before any search, so it could plan a project archived after its
// training cutoff and leave out what replaced it. Shown only the
// question's results, mostly guides still recommending the project, it
// planned it anyway. The plan call now carries the question's results, a
// status search's, and what GitHub says of each repository among them
// (archived, last commit), for the model to judge with.
func TestPlannerIsShownTodaysSearchResults(t *testing.T) {
	results := `{"results":[` +
		`{"title":"Best site generators","url":"https://guides.example/ssg","content":"OldGen and NewGen both build Markdown sites."},` +
		`{"title":"example/new-gen","url":"https://github.com/example/new-gen","content":"NewGen 3.0"}]}`
	status := `{"results":[` +
		`{"title":"example/old-gen","url":"https://github.com/example/old-gen","content":"A static site generator."},` +
		`{"title":"OldGen is no longer maintained","url":"https://news.example/oldgen","content":"Use NewGen instead."}]}`
	repos := map[string]string{
		"example/old-gen": `{"archived":true,"pushed_at":"2025-01-02T10:00:00Z"}`,
		"example/new-gen": `{"archived":false,"pushed_at":"2026-11-19T08:00:00Z"}`,
	}
	users, searches := planWithSearch(t, results, status, repos, nil)
	if searches != 2 {
		t.Errorf("searches = %d, want the question's and its status search", searches)
	}
	fencedText := regexp.MustCompile(`(?s)<<<UNTRUSTED [0-9a-f]{16}>>>.*?<<<END UNTRUSTED [0-9a-f]{16}>>>`)
	if rest := fencedText.ReplaceAllString(users[0], ""); strings.Contains(rest, "example/") {
		t.Errorf("a repository's name outside a block:\n%s", rest)
	}
	u := unfenced(users[0])
	for _, want := range []string{"Best site generators", "Status reports", "OldGen is no longer maintained",
		"[GitHub: archived, last commit 2025-01-02] example/old-gen (github.com)",
		"[GitHub: last commit 2026-11-19] example/new-gen",
		"GitHub repositories in these results:\n- example/new-gen: last commit 2026-11-19\n- example/old-gen: archived, last commit 2025-01-02",
		"\"options\" beside \"subtopics\"", "none on an archived or unmaintained one"} {
		if !strings.Contains(u, want) {
			t.Errorf("plan prompt lacks %q:\n%s", want, u)
		}
	}
}

// A replan for a new reading of the same question (the brief's clarifying
// answers changed) must not search again; either search alone plans; a
// repository GitHub does not answer for is shown without a status; both
// searches failing still plans, from memory, as before.
func TestPlanLeadsAreReusedAndOptional(t *testing.T) {
	results := `{"results":[{"title":"NewGen","url":"https://github.com/example/gone","content":"x"}]}`
	users, searches := planWithSearch(t, results, results, nil, nil, []Clarification{{Question: "OS?", Answer: "Linux"}})
	if searches != 2 || len(users) != 2 || !strings.Contains(users[1], "NewGen") {
		t.Errorf("replan: %d searches, prompts %q; want one pair shown to both", searches, users)
	}
	if strings.Contains(users[0], "[GitHub:") {
		t.Errorf("a repository GitHub did not answer for has a status: %s", users[0])
	}
	users, _ = planWithSearch(t, "", results, nil, nil)
	if !strings.Contains(users[0], "NewGen") {
		t.Errorf("status search alone: prompt %q, want its results", users[0])
	}
	users, _ = planWithSearch(t, "", "", nil, nil)
	if len(users) != 1 || strings.Contains(users[0], "today's web") {
		t.Errorf("failed searches: prompts %q, want a plan without results", users)
	}
}

type countingEngine struct{ n atomic.Int32 }

func (e *countingEngine) Search(context.Context, string) ([]tools.SearchResult, error) {
	e.n.Add(1)
	return []tools.SearchResult{{Title: "t", URL: "https://go.dev/x", Content: "c", Body: "the page"}}, nil
}
func (e *countingEngine) Name() string { return "test" }

// Leads cached for the open web planned a run confined to other sites when
// the same question was planned again under a source list. The cache is
// for the question on one list.
func TestPlanLeadsAreSearchedAgainForANewSourceList(t *testing.T) {
	eng := &countingEngine{}
	a := &impl{searchTools: &tools.SearchTools{Engine: eng}}
	_, _ = a.planLeadsBlock(context.Background(), "q")
	_, _ = a.planLeadsBlock(context.Background(), "q")
	a.ScopeTo([]string{"go.dev"})
	block, _ := a.planLeadsBlock(context.Background(), "q")
	if n := eng.n.Load(); n != 4 {
		t.Errorf("searches = %d, want one pair per source list", n)
	}
	if strings.Contains(block, "the page") {
		t.Errorf("the planner was shown a page body: %s", block)
	}
}

// An OpenAI-compatible call sent no output limit, and a server behind a
// gateway then capped every answer at 4096 tokens: a reasoning model spent
// them thinking, and the analysis was cut off at the limit on every run. Each
// call now asks for the room a Claude call gets.
func TestOpenAICallsStateTheirOutputLimit(t *testing.T) {
	srv := newEffortServer(t, "")
	cfg := Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "test"}
	a, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx := context.Background()
	if _, err := a.Analyze(ctx, "p"); err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	if _, err := a.ResearchDetail(ctx, "q", nil); err != nil {
		t.Fatalf("ResearchDetail: %v", err)
	}
	im, newAgent, err := connect(cfg, false)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if _, err := im.call(ctx, newAgent("unstreamed", "", nil), "p", ""); err != nil {
		t.Fatalf("call: %v", err)
	}
	if got := srv.body(0)["max_completion_tokens"]; got != float64(streamedMaxTokens) {
		t.Errorf("the streamed analysis asked for %v output tokens, want %d", got, streamedMaxTokens)
	}
	if got := srv.body(1)["max_completion_tokens"]; got != float64(streamedMaxTokens) {
		t.Errorf("the streamed search asked for %v output tokens, want %d", got, streamedMaxTokens)
	}
	if got := srv.body(2)["max_completion_tokens"]; got != float64(unstreamedMaxTokens) {
		t.Errorf("the unstreamed call asked for %v output tokens, want %d", got, unstreamedMaxTokens)
	}
}

// limitServer is an effortServer whose output limit refusal is refuse.
// The third result is the progress so far, joined.
func limitServer(t *testing.T, refuse func(limit int) (int, string)) (*effortServer, Assistant, func() string) {
	t.Helper()
	srv := newEffortServer(t, "")
	srv.refuseLimit = refuse
	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "test", ModelCallRetries: 0})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	var mu sync.Mutex
	var lines []string
	a.SetProgress(func(msg string) { mu.Lock(); lines = append(lines, msg); mu.Unlock() })
	return srv, a, func() string { mu.Lock(); defer mu.Unlock(); return strings.Join(lines, "\n") }
}

// A context-window refusal is about one request: the first fix dropped the
// limit for the rest of the run after a long analysis did not fit, and a
// shorter fact-check that fitted it went back to the server's 4096. The
// refused call is asked again for what the error says fits, and the next
// call still asks for the full limit.
func TestContextWindowRefusalIsPerRequest(t *testing.T) {
	srv, a, progress := limitServer(t, func(limit int) (int, string) {
		if limit > 30000 {
			return http.StatusBadRequest, `{"error":{"message":"This model's maximum context length is 40000 tokens. However, you requested 74000 tokens (10000 in the messages, 64000 in the completion).","code":"context_length_exceeded"}}`
		}
		return 0, ""
	})
	ctx := context.Background()
	if _, err := a.Analyze(ctx, "p"); err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	if n := srv.requests(); n != 2 || srv.body(1)["max_completion_tokens"] != float64(30000) || srv.body(1)["stream"] != true {
		t.Fatalf("want the refused request and one streamed for the 30000 that fit, got %d requests, last %v", n, srv.body(n-1))
	}
	if _, err := a.FactCheck(ctx, "claims"); err != nil {
		t.Fatalf("FactCheck: %v", err)
	}
	if got := srv.body(2)["max_completion_tokens"]; got != float64(streamedMaxTokens) {
		t.Errorf("the next call asked for %v output tokens, want the full %d", got, streamedMaxTokens)
	}
	if joined := progress(); !strings.Contains(joined, "asked again for the 30000 output tokens that fit") {
		t.Errorf("progress does not say what was asked for:\n%s", joined)
	}
}

// The gateway's wording names the reply tokens that fit outright; a refusal
// that names nothing is asked again without a limit.
func TestReplyTokensThatFit(t *testing.T) {
	for msg, want := range map[string]int{
		"Reduce the prompt to at most 0 prompt tokens or request at most 139251 reply tokens":                                                      139251,
		"This model's maximum context length is 32768 tokens and your request has 30000 input tokens (64000 > 32768 - 30000)":                      2768,
		"This model's maximum context length is 8192 tokens. However, you requested 70000 tokens (9000 in the messages, 61000 in the completion).": 0,
		"context length exceeded": 0,
	} {
		if got := replyTokensThatFit(msg); got != want {
			t.Errorf("replyTokensThatFit(%q) = %d, want %d", msg, got, want)
		}
	}
}

// ollamaTooLong is what Ollama 0.40.23 answers a prompt over its context.
const ollamaTooLong = `{"error":{"message":"the prompt is longer than the context length currently available to the model; shorten the prompt, adjust the context length in settings, or use a model with a longer context length","type":"invalid_request_error","param":null,"code":null}}`

// contextServer answers every request with status and body, and counts them.
// The assistant may retry twice, as by default.
func contextServer(t *testing.T, status int, contentType, body string, cfg Config) (Assistant, func() []map[string]any) {
	t.Helper()
	var mu sync.Mutex
	var got []map[string]any
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		got = append(got, req)
		mu.Unlock()
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	cfg.OpenAIAPIKey, cfg.OpenAIBaseURL, cfg.OpenAIModel, cfg.ModelCallRetries = "k", srv.URL, "test", 2
	a, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return a, func() []map[string]any { mu.Lock(); defer mu.Unlock(); return got }
}

// A prompt over the server's context was refused six times, three attempts of
// two requests, and then reported as a raw 400 that named no remedy.
func TestPromptOverTheContextIsNotRetried(t *testing.T) {
	a, requests := contextServer(t, http.StatusBadRequest, "application/json", ollamaTooLong, Config{})
	_, err := a.Analyze(context.Background(), "p")
	if err == nil {
		t.Fatal("Analyze succeeded")
	}
	got := requests()
	if len(got) != 2 || got[0]["max_completion_tokens"] == nil || got[1]["max_completion_tokens"] != nil {
		t.Fatalf("want one request with the output limit and one without, got %d: %v", len(got), got)
	}
	for _, want := range []string{"the server's context is too small for this call (the prompt is longer than",
		"OLLAMA_CONTEXT_LENGTH or num_ctx", "--context-length", "llama.cpp: -c"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q: %v", want, err)
		}
	}
	if s := err.Error(); strings.Contains(s, "POST") || strings.Contains(s, `"type"`) {
		t.Errorf("error shows the raw response: %v", err)
	}
}

// The same wording for a prompt that fits once the output limit is gone is
// still got past, with nothing reported as too small.
func TestContextRefusalOfTheLimitAloneRecovers(t *testing.T) {
	srv, a, progress := limitServer(t, func(int) (int, string) { return http.StatusBadRequest, ollamaTooLong })
	if _, err := a.Analyze(context.Background(), "p"); err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	if n := srv.requests(); n != 2 || srv.body(1)["max_completion_tokens"] != nil {
		t.Errorf("want the refused request and one without a limit, got %d, last %v", n, srv.body(n-1))
	}
	if !strings.Contains(progress(), "asked again without an output limit") {
		t.Errorf("progress does not say so:\n%s", progress())
	}
}

// Each server words the refusal its own way, LM Studio with a plain string
// for "error" or inside a 200 stream. llama.cpp's is captured from
// llama-server; LM Studio's are from public reports.
func TestContextRefusalWordings(t *testing.T) {
	const kept = "The number of tokens to keep from the initial prompt is greater than the context length"
	for name, c := range map[string]struct {
		status   int
		body     string
		size     string
		requests int
	}{
		"llama.cpp":        {400, `{"error":{"code":400,"message":"request (3035 tokens) exceeds the available context size (1024 tokens), try increasing it","type":"exceed_context_size_error","n_prompt_tokens":3035,"n_ctx":1024}}`, "it is 1024 tokens", 2},
		"LM Studio":        {400, `{"error":"` + kept + ` (n_keep: 13055>= n_ctx: 4096). Try to load the model with a larger context length, or provide a shorter input."}`, "it is 4096 tokens", 2},
		"older LM Studio":  {400, `{"error":"Trying to keep the first 15857 tokens when context the overflows. However, the model is loaded with context length of only 4096 tokens, which is not enough."}`, "it is 4096 tokens", 2},
		"LM Studio stream": {200, "event: error\ndata: {\"error\":{\"message\":\"" + kept + ". Try to load the model with a larger context length, or provide a shorter input\"}}\n\n", "", 1},
		"vLLM":             {400, `{"error":{"message":"This model's maximum context length is 8192 tokens. However, you requested 70000 tokens (9000 in the messages, 61000 in the completion).","code":400}}`, "it is 8192 tokens", 2},
	} {
		t.Run(name, func(t *testing.T) {
			ct := "application/json"
			if c.status == http.StatusOK {
				ct = "text/event-stream"
			}
			a, requests := contextServer(t, c.status, ct, c.body, Config{})
			_, err := a.Analyze(context.Background(), "p")
			if err == nil || !strings.Contains(err.Error(), "the server's context is too small for this call") ||
				!strings.Contains(err.Error(), c.size) {
				t.Errorf("error = %v, want the context named too small, %q", err, c.size)
			}
			if n := len(requests()); n != c.requests {
				t.Errorf("%d requests, want %d", n, c.requests)
			}
		})
	}
}

// Pi's bridge relays a provider's error as a status and its JSON inside the
// message, and the context error printed that JSON. The bodies are what the
// bridge answered over Pi's OpenAI adapter for each server's refusal.
func TestContextRefusalThroughPiShowsTheReason(t *testing.T) {
	for name, c := range map[string]struct{ body, want string }{
		"Ollama": {`{"error":{"message":"400: {\"message\":\"the prompt is longer than the context length currently available to the model; shorten the prompt, adjust the context length in settings, or use a model with a longer context length\",\"type\":\"invalid_request_error\",\"param\":null,\"code\":null}","type":"api_error","code":400}}`,
			"for this call (the prompt is longer than the context length currently available to the model; shorten the prompt, adjust the context length in settings, or use a model with a longer context length) — raise it"},
		"llama.cpp": {`{"error":{"message":"400: {\"code\":400,\"message\":\"request (3035 tokens) exceeds the available context size (1024 tokens), try increasing it\",\"type\":\"exceed_context_size_error\",\"n_prompt_tokens\":3035,\"n_ctx\":1024}","type":"api_error","code":400}}`,
			"it is 1024 tokens (request (3035 tokens) exceeds the available context size (1024 tokens), try increasing it) — raise it"},
		"LM Studio": {`{"error":{"message":"400 \"The number of tokens to keep from the initial prompt is greater than the context length (n_keep: 13055>= n_ctx: 4096). Try to load the model with a larger context length, or provide a shorter input.\"","type":"api_error","code":400}}`,
			"it is 4096 tokens (The number of tokens to keep from the initial prompt is greater than the context length (n_keep: 13055>= n_ctx: 4096). Try to load the model with a larger context length, or provide a shorter input) — raise it"},
	} {
		// The bridge sends the same body as an event once it has begun a stream.
		for _, streamed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/streamed=%v", name, streamed), func(t *testing.T) {
				status, ct, body, requests := http.StatusBadRequest, "application/json", c.body, 2
				if streamed {
					status, ct, body, requests = http.StatusOK, "text/event-stream", "data: "+c.body+"\n\n", 1
				}
				a, got := contextServer(t, status, ct, body, Config{Harness: "Pi", UpstreamEndpoint: "http://localhost:11434/v1"})
				_, err := a.Analyze(context.Background(), "p")
				if err == nil || !strings.Contains(err.Error(), c.want) {
					t.Errorf("error = %v\nwant it to contain %q", err, c.want)
				}
				if n := len(got()); n != requests {
					t.Errorf("%d requests, want %d", n, requests)
				}
			})
		}
	}
}

// For OpenRouter, Pi puts the upstream provider's error on a second line, as
// JSON or as text, and only that line has the reason.
func TestContextRefusalThroughPiFromOpenRouter(t *testing.T) {
	const reason = "This model's maximum context length is 8192 tokens. However, your messages resulted in 9000 tokens"
	for name, upstream := range map[string]string{
		"error object": `{"error":{"message":"` + reason + `","code":"context_length_exceeded"}}`,
		"bare object":  `{"message":"` + reason + `","type":"BadRequestError"}`,
		"text":         reason,
	} {
		t.Run(name, func(t *testing.T) {
			first, _ := json.Marshal(map[string]any{"message": "Provider returned error", "code": 400, "metadata": map[string]any{"raw": upstream}})
			body, _ := json.Marshal(map[string]any{"error": map[string]any{"message": "400: " + string(first) + "\n" + upstream, "type": "api_error", "code": 400}})
			a, _ := contextServer(t, http.StatusBadRequest, "application/json", string(body), Config{Harness: "Pi", UpstreamEndpoint: "https://openrouter.ai/api/v1"})
			_, err := a.Analyze(context.Background(), "p")
			want := "it is 8192 tokens (" + reason + ") — use a model with a larger context"
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("error = %v\nwant it to contain %q", err, want)
			}
		})
	}
}

// Failures that only mention the context may pass on a retry, and keep it.
func TestOtherContextMentionsAreStillRetried(t *testing.T) {
	for name, c := range map[string]struct {
		status   int
		ct, body string
	}{
		"answer outgrew the context": {200, "text/event-stream", "data: {\"error\":{\"message\":\"Context size has been exceeded.\"}}\n\n"},
		"echoed prompt":              {422, "application/json", `{"detail":[{"msg":"bad field","input":"why a prompt exceeds the context length"}]}`},
		"template error":             {400, "application/json", `{"error":"Error rendering prompt template. The model is loaded with context length 4096."}`},
	} {
		t.Run(name, func(t *testing.T) {
			a, requests := contextServer(t, c.status, c.ct, c.body, Config{})
			_, err := a.Analyze(context.Background(), "p")
			if err == nil || strings.Contains(err.Error(), "too small for this call") {
				t.Errorf("error = %v, want the provider's own", err)
			}
			if n := len(requests()); n < 3 {
				t.Errorf("%d requests, want all three attempts", n)
			}
		})
	}
}

// A hosted provider has no server setting to raise, also when it is reached
// through a harness's loopback bridge.
func TestContextAdviceFollowsTheEndpoint(t *testing.T) {
	for endpoint, local := range map[string]bool{
		"http://localhost:11434/v1": true, "http://127.0.0.1:8080/v1": true, "http://[::1]:8080/v1": true,
		"http://192.168.1.20:1234/v1": true, "http://10.0.0.5/v1": true, "http://gpu-box:8000/v1": true,
		"http://studio.local:1234/v1": true, "http://host.docker.internal:11434/v1": true,
		"https://openrouter.ai/api/v1": false, "https://8.8.8.8/v1": false, "https://local.example.com/v1": false, "": false,
	} {
		if got := localEndpoint(endpoint); got != local {
			t.Errorf("localEndpoint(%q) = %v, want %v", endpoint, got, local)
		}
	}
	for upstream, local := range map[string]bool{"https://api.example.com/v1": false, "http://localhost:11434/v1": true} {
		a, _ := contextServer(t, http.StatusBadRequest, "application/json", ollamaTooLong, Config{Harness: "Pi", UpstreamEndpoint: upstream})
		_, err := a.Analyze(context.Background(), "p")
		if err == nil || !strings.Contains(err.Error(), "use a model with a larger") ||
			strings.Contains(err.Error(), "OLLAMA_CONTEXT_LENGTH") != local {
			t.Errorf("behind Pi at %s: error = %v, want local advice %v", upstream, err, local)
		}
	}
}

// An endpoint that knows no max_completion_tokens refuses every request
// carrying it, so it is left out for the rest of the run.
func TestUnsupportedOutputLimitIsDroppedAndRemembered(t *testing.T) {
	srv, a, progress := limitServer(t, func(int) (int, string) {
		return http.StatusBadRequest, `{"error":{"message":"Unrecognized request argument supplied: max_completion_tokens"}}`
	})
	ctx := context.Background()
	if _, err := a.Analyze(ctx, "p"); err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	if _, err := a.FactCheck(ctx, "claims"); err != nil {
		t.Fatalf("FactCheck: %v", err)
	}
	if n := srv.requests(); n != 3 || srv.body(1)["max_completion_tokens"] != nil || srv.body(2)["max_completion_tokens"] != nil {
		t.Errorf("want one refusal, then every request without the limit: %d requests", n)
	}
	if joined := progress(); !strings.Contains(joined, "asking without it from now on") {
		t.Errorf("progress does not say the limit was dropped:\n%s", joined)
	}
}

// OpenRouter prices a request at its output limit, and refuses one whose
// estimate exceeds the account's per-request budget with a 402 that no retry
// of the same request gets past. It is asked again without the limit, as it
// was before the limit was sent; the next call keeps it.
func TestOverBudgetOutputLimitIsAskedAgainWithout(t *testing.T) {
	srv, a, _ := limitServer(t, func(limit int) (int, string) {
		if limit > 20000 {
			return http.StatusPaymentRequired, `{"error":{"code":402,"message":"This request is too expensive for your in-flight budget.","metadata":{"reason":"weight_exceeds_budget","limit_source":"openrouter_credits"}}}`
		}
		return 0, ""
	})
	ctx := context.Background()
	if _, err := a.Analyze(ctx, "p"); err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	if n := srv.requests(); n != 2 || srv.body(1)["max_completion_tokens"] != nil {
		t.Fatalf("want the refused request and one without the limit, got %d requests", n)
	}
	if _, err := a.Clarify(ctx, "q"); err != nil {
		t.Fatalf("Clarify: %v", err)
	}
	if got := srv.body(2)["max_completion_tokens"]; got != float64(streamedMaxTokens) {
		t.Errorf("the next call asked for %v output tokens, want %d", got, streamedMaxTokens)
	}
}

// Credits that ran out are a 402 too, without weight_exceeds_budget: no limit
// fixes that, so it is reported as it was, not asked again.
func TestOutOfCreditsIsNotAnOutputLimitRefusal(t *testing.T) {
	srv, a, _ := limitServer(t, func(int) (int, string) {
		return http.StatusPaymentRequired, `{"error":{"code":402,"message":"Insufficient credits"}}`
	})
	if _, err := a.Analyze(context.Background(), "p"); err == nil {
		t.Fatal("want the 402 reported")
	}
	if n := srv.requests(); n != 1 {
		t.Errorf("a 402 for credits was sent %d times", n)
	}
}

// The views learned the token total only with each new source, so it froze
// when the research phase ended and the analysis, fact-check and report
// added nothing until the run was over. The total now goes out after each
// call that reports usage.
func TestEachCallSendsTheTokenTotal(t *testing.T) {
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"id": "1", "object": "chat.completion", "model": "test",
			"choices": []any{map[string]any{"index": 0, "finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": `{"findings":[]}`}}},
			"usage":   map[string]any{"prompt_tokens": 100, "completion_tokens": 25, "total_tokens": 125},
		})
	}))
	defer srv.Close()
	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "test"})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var totals []int
	a.(interface{ SetUsage(func(int)) }).SetUsage(func(n int) { mu.Lock(); totals = append(totals, n); mu.Unlock() })
	if _, err := a.ResearchDetail(context.Background(), "q", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Analyze(context.Background(), "p"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(totals, []int{125, 250}) {
		t.Errorf("totals sent = %v, want the running total after each call: [125 250]", totals)
	}
}

// retryServer answers a streamed call's first attempt with first and then
// silence, and the second with second.
func retryServer(t *testing.T, first, second []string, pause time.Duration) *httptest.Server {
	t.Helper()
	var requests atomic.Int64
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		send := func(deltas []string) {
			for _, d := range deltas {
				_, _ = fmt.Fprintf(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":%s}]}\n\n", d)
			}
			w.(http.Flusher).Flush()
		}
		if requests.Add(1) == 1 {
			send(first)
			<-r.Context().Done()
			return
		}
		send(second)
		time.Sleep(pause)
		_, _ = fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv
}

// "retrying fact_checker in 4m0s" was the next attempt's budget, read as a
// four-minute pause before a retry that came half a second later; and the two
// parts of a fact-check that were retried printed the same line twice, which
// read as one call going round.
func TestRetryNoticeNamesTheCallAndNotItsBudgetAsAPause(t *testing.T) {
	got := retryNotice("fact_checker claims c1-c6", 500*time.Millisecond, 4*time.Minute, true, 2, 3, false,
		fmt.Errorf("%w for 2m", errSilent))
	want := "retrying fact_checker claims c1-c6 (attempt 2 of 3, allowed 4m of silence): the model sent nothing for 2m"
	if got != want {
		t.Errorf("notice = %q\nwant     %q", got, want)
	}
	got = retryNotice("search", 30*time.Second, 4*time.Minute, false, 2, 3, false, errors.New("rate limited"))
	if want = "retrying search in 30s (attempt 2 of 3, allowed 4m): rate limited"; got != want {
		t.Errorf("notice = %q\nwant     %q", got, want)
	}

	srv := retryServer(t, nil, []string{`{"content":"{}"}`}, 0)
	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "m",
		ModelCallTimeout: 300 * time.Millisecond, ModelCallRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var logs []string
	a.SetProgress(func(m string) { mu.Lock(); defer mu.Unlock(); logs = append(logs, m) })
	if _, err := a.FactCheck(WithPart(context.Background(), "claims c1-c6"), "p"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	const prefix = "retrying fact_checker claims c1-c6 (attempt 2 of 2"
	if !slices.ContainsFunc(logs, func(l string) bool { return strings.HasPrefix(l, prefix) }) {
		t.Errorf("the log does not name the retried call: %q", logs)
	}
}

// A retry reported through the failed attempt's state: its wait counted from
// the first attempt's start, its answer was "no new output" until it had
// outgrown what the first one sent, and its reasoning was joined to the dead
// attempt's as one.
func TestRetryReportsItsOwnAttempt(t *testing.T) {
	srv := retryServer(t,
		[]string{`{"reasoning":"the first attempt"}`, `{"content":"one two three four five six"}`},
		[]string{`{"reasoning":"the second"}`, `{"content":"uno dos"}`}, 100*time.Millisecond)
	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "m",
		ModelCallTimeout: 400 * time.Millisecond, ModelCallRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var statuses, starts []string
	a.(interface{ SetStatus(func(string)) }).SetStatus(func(m string) { mu.Lock(); defer mu.Unlock(); statuses = append(statuses, m) })
	a.(interface {
		SetThinking(func(string, string, bool))
	}).SetThinking(func(text, _ string, first bool) {
		mu.Lock()
		defer mu.Unlock()
		if first {
			starts = append(starts, text)
		}
	})
	got, err := a.Summarize(context.Background(), "p")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Report, "uno dos") {
		t.Fatalf("report = %q, want the second attempt's", got.Report)
	}
	mu.Lock()
	defer mu.Unlock()
	retried := 0
	for i, s := range statuses {
		if strings.HasSuffix(s, "waiting for the model to start (0s)") {
			retried = i
		}
	}
	after := statuses[retried:]
	if retried == 0 {
		t.Errorf("the retry's wait does not start over: %q", statuses)
	}
	if !slices.ContainsFunc(after, func(s string) bool { return strings.Contains(s, "2 words") }) ||
		slices.ContainsFunc(after, func(s string) bool { return strings.Contains(s, "6 words") }) {
		t.Errorf("the retry's answer is not counted on its own: %q", after)
	}
	if want := []string{"the first attempt", "the second"}; !slices.Equal(starts, want) {
		t.Errorf("reasoning starts = %q, want %q", starts, want)
	}
}

// Ahead of the search results, whose closing instruction plans from what
// they name, an answer to cover something else was followed in name only.
func TestThePlannersReadingFollowsTheSearchResults(t *testing.T) {
	const page = `{"results":[{"title":"Ten generators compared","url":"https://example.com/ten","content":"a list"}]}`
	users, _ := planWithSearch(t, page, "", nil, nil, []Clarification{{Question: "Which use?", Answer: "cover wikis too"}})
	if len(users) != 2 {
		t.Fatalf("%d plan calls", len(users))
	}
	if strings.Contains(users[0], readingAsk) || !strings.HasSuffix(strings.TrimSpace(users[0]), "unless the question names it.") {
		t.Errorf("a plan with no reading ends:\n%s", users[0])
	}
	if at := strings.Index(users[1], "Ten generators compared"); at < 0 || strings.Index(users[1], "cover wikis too") < at || !strings.HasSuffix(users[1], readingAsk) {
		t.Errorf("the reading does not follow the results:\n%s", users[1])
	}
}

// A real checker wrote a complete batch but closed verdicts after its first
// item and opened the next object with a square bracket. The retry did it too.
func TestFactCheckKeepsVerdictsAcrossMalformedSeparator(t *testing.T) {
	const first = `{"id":"c1","status":"supported","reason":"one","evidence":[{"source":"page","quote":"a ] and [ inside text"}]}`
	const second = `"id":"c2","status":"contradicted","reason":"two"}`
	const prefix = `{"inferences":[],"verdicts":[`
	const tail = `],"unverified":["a third claim"]}`
	valid := prefix + first + ", {" + second + tail
	broken := prefix + first + "], [" + second + tail
	want := parseFactCheck(valid)
	got := parseFactCheck(broken)
	if got.RepairNote == "" {
		t.Fatal("expected RepairNote to record the separator repair")
	}
	got.RepairNote = ""
	if len(want.Verdicts) != 2 || !reflect.DeepEqual(got, want) {
		t.Fatalf("malformed separator discarded or changed verdicts: got %+v, want %+v", got, want)
	}
}

func TestVerdictSeparatorRepairRequiresAnUnambiguousBoundary(t *testing.T) {
	for _, raw := range []string{
		`{"verdicts":[{"id":"c1","reason":"example }], [\"id\":"}]}`,
		`{"sample":[{"id":"c1"}], ["id":"c2"}]}`,
		`{"other":{"verdicts":[{"id":"c1"}], ["id":"c2"}]}}`,
		`{"verdicts":[{"id":"c1"}], ["id":"c2","reason":"cut off`,
		`{"verdicts":[{"id":"c1"}], ["id":"c2"}]} trailing prose`,
		`{"verdicts":[{"id":"c1"}, {"id":"c2"}]}`,
	} {
		if got, _ := repairVerdictSeparator(raw); got != nil {
			t.Errorf("unexpected repair of %s: %v", raw, got)
		}
	}
}

// Captured from the public and-or-at-scale checker fixture. Compare every
// field against correcting only the two observed brackets by hand.
func TestCapturedFactCheckKeepsEveryJudgment(t *testing.T) {
	b, err := os.ReadFile("testdata/malformed-verdict-separator.txt")
	if err != nil {
		t.Fatal(err)
	}
	raw := string(b)
	const damaged = `]}], ["id": "c2"`
	if strings.Count(raw, damaged) != 1 {
		t.Fatal("capture no longer has the recorded damage")
	}
	control := strings.Replace(raw, damaged, `]}, {"id": "c2"`, 1)
	if !json.Valid([]byte(control)) {
		t.Fatal("invalid control")
	}
	want := parseFactCheck(control)
	got := parseFactCheck(raw)
	if got.RepairNote == "" {
		t.Fatal("expected RepairNote on recovered capture")
	}
	got.RepairNote = ""
	if len(got.Verdicts) != 6 || !reflect.DeepEqual(got, want) {
		t.Fatal("recovery changed or lost a judgment in the captured batch")
	}
}

func TestVerdictSeparatorRecoversFencedProseAndMultipleBreaks(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want int
	}{
		{
			name: "fenced",
			raw:  "```json\n{\"inferences\":[],\"verdicts\":[{\"id\":\"c1\",\"status\":\"supported\",\"reason\":\"ok\"}], [\"id\":\"c2\",\"status\":\"partial\",\"reason\":\"half\"}]}\n```",
			want: 2,
		},
		{
			name: "leading-prose",
			raw:  "Here are the verdicts:\n{\"inferences\":[],\"verdicts\":[{\"id\":\"c1\",\"status\":\"supported\",\"reason\":\"ok\"}], [\"id\":\"c2\",\"status\":\"partial\",\"reason\":\"half\"}]}",
			want: 2,
		},
		{
			name: "two-breaks",
			raw:  `{"inferences":[],"verdicts":[{"id":"c1","status":"supported","reason":"ok"}], ["id":"c2","status":"partial","reason":"half"}], ["id":"c3","status":"insufficient","reason":"none"}]}`,
			want: 3,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fc := parseFactCheck(tc.raw)
			if len(fc.Verdicts) != tc.want || fc.RepairNote == "" {
				t.Fatalf("got %d verdicts (note=%q), want %d with repair note", len(fc.Verdicts), fc.RepairNote, tc.want)
			}
		})
	}
}

func TestSalvageVerdictsRecoversIntactEntriesFromDamagedArray(t *testing.T) {
	raw := `{"verdicts":[{"id":"c1","status":"supported","reason":"ok","evidence":[{"source":"https://a.example","quote":"q1"}]}, {"id":"c2","status":"partial","reason":"half"},{"id":"c3","status":"bogus"},{"id":"c4","status":"supported","reason":"cut off`
	got := salvageVerdicts(raw)
	if len(got) != 2 || got[0].ID != "c1" || got[1].ID != "c2" {
		t.Fatalf("salvageVerdicts got %+v, want c1 and c2 only", got)
	}
	fc := parseFactCheck(`prefix {"verdicts":[{"id":"c1","status":"supported","reason":"ok"}], [{"id":"c2","status":"partial","reason":"half"}]` + " broken_tail")
	if len(fc.Verdicts) != 2 || fc.RepairNote == "" {
		t.Fatalf("parseFactCheck got %+v (note=%q), want 2 salvaged verdicts with note", fc.Verdicts, fc.RepairNote)
	}
}

func TestSiblingTrackerTracksActivePeers(t *testing.T) {
	tr := NewSiblingTracker()
	a := tr.Enter()
	b := tr.Enter()
	defer tr.Leave(a)
	defer tr.Leave(b)

	if tr.SiblingActiveWithin(b, time.Second) {
		t.Fatal("expected no active sibling before any delta")
	}
	tr.NoteDelta(a)
	if !tr.SiblingActiveWithin(b, time.Second) {
		t.Fatal("expected sibling a to be active for b")
	}
	if tr.SiblingActiveWithin(a, time.Second) {
		t.Fatal("call's own delta must not count as a sibling")
	}
	tr.Leave(a)
	if tr.SiblingActiveWithin(b, time.Second) {
		t.Fatal("finished sibling must not keep another call alive")
	}
}

func TestParseClaimsReadsPassageRefs(t *testing.T) {
	a := parseAnalysis(`{"answer":"ok","claims":[{"id":"c1","claim":"Alpha runs on port 5432.","sources":["https://a.example"],"refs":["1.3","2.1"]}]}`)
	if len(a.Claims) != 1 || !reflect.DeepEqual(a.Claims[0].Refs, []string{"1.3", "2.1"}) {
		t.Fatalf("claims = %+v, want refs [1.3 2.1]", a.Claims)
	}
}

// A provider's usage is input. Counts it reported past what a stage holds
// wrapped negative, and the plan carrying them was refused by the next
// step; held at MaxCount, the sum is what the page and Pi read exactly.
func TestStageHoldsAbsurdUsageAtMaxCount(t *testing.T) {
	s := NewStage("Plan", time.Unix(0, 0))
	huge := int64(math.MaxInt64)
	for range 2 {
		s.attempt(attemptRecord{first: true, failed: true, in: huge, out: huge, reasoning: huge, cached: huge, limits: []int{math.MaxInt}})
	}
	s.SearchDone(time.Duration(math.MaxInt64), math.MaxInt)
	s.Carry(StageStats{InputTokens: huge, WallMS: huge})
	s.End(time.Unix(0, 0).Add(time.Hour))
	st := s.Stats()
	for name, v := range map[string]int64{"input": st.InputTokens, "output": st.OutputTokens, "wasted": st.WastedTokens,
		"reasoning": *st.ReasoningTokens, "cached": *st.CachedTokens, "wall": st.WallMS, "search queued": st.SearchQueuedMS,
		"search 429s": int64(st.SearchRateLimited), "limit": int64(st.LimitMax)} {
		if v < 0 || v > MaxCount {
			t.Errorf("%s = %d; want held within [0, %d]", name, v, int64(MaxCount))
		}
	}
	if st.InputTokens != MaxCount || st.ModelCalls != 2 {
		t.Errorf("input %d, calls %d; want %d and 2", st.InputTokens, st.ModelCalls, int64(MaxCount))
	}
	if err := st.Check(); err != nil {
		t.Errorf("the stage's own stats are refused: %v", err)
	}
}

// searchSSEServer answers chat completions with SSE reasoning and content
// chunks and records every request body.
func searchSSEServer(t *testing.T, reasoning, content string) (*httptest.Server, func() []map[string]any) {
	t.Helper()
	var mu sync.Mutex
	var bodies []map[string]any
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		bodies = append(bodies, body)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		fmt.Fprintf(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"\",\"reasoning\":%q}}]}\n\n", reasoning)
		if flusher != nil {
			flusher.Flush()
		}
		fmt.Fprintf(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":%q},\"finish_reason\":\"stop\"}]}\n\n", content)
		fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[],\"usage\":{\"prompt_tokens\":4,\"completion_tokens\":6,\"total_tokens\":10}}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv, func() []map[string]any {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(bodies)
	}
}

// URL-suggestion calls (recall, search fallback and ReplaceUnread) used to run
// unstreamed in JSON mode, holding reasoning models silent for a minute or
// more. They now stream without response_format, attribute thinking to the
// topic part, and route progress ticks to the sub-agent's WithSearchStatus
// callback rather than the global status channel.
func TestSearchStreamsProgressWithoutJSONMode(t *testing.T) {
	const topic = "Tidal archives"
	const reasoning = "Checking tidal storage references"
	for _, mode := range []string{"recall", "readNamed", "replaceUnread"} {
		t.Run(mode, func(t *testing.T) {
			assertSearchStreamPath(t, mode, topic, reasoning)
		})
	}
}

func assertSearchStreamPath(t *testing.T, mode, topic, reasoning string) {
	t.Helper()
	pageURL := "http://public.example/study"
	if mode == "replaceUnread" {
		pageURL = "http://copies.example/copy"
	}
	reply := fmt.Sprintf("Here are the pages:\n{\"findings\":[{\"title\":\"Tidal study\",\"content\":\"overview\",\"url\":%q}]}", pageURL)
	srv, bodies := searchSSEServer(t, reasoning, reply)
	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "m",
		Scraper: "none", ModelCallTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	impl := a.(*impl)
	switch mode {
	case "readNamed":
		impl.searchTools = &tools.SearchTools{
			Engine:          refusingEngine{},
			Scraper:         namedPageReader(t, map[string]string{"/study": tidalPage}),
			MaxURLsPerQuery: 3,
		}
	case "replaceUnread":
		impl.reader = &tools.SearchTools{
			Scraper:         namedPageReader(t, map[string]string{"/copy": tidalPage}),
			MaxURLsPerQuery: 3,
		}
	}

	var mu sync.Mutex
	var topicStatus, globalStatus, thoughtText, thoughtParts []string
	impl.SetStatus(func(msg string) { mu.Lock(); globalStatus = append(globalStatus, msg); mu.Unlock() })
	impl.SetThinking(func(text, part string, _ bool) {
		mu.Lock()
		thoughtText = append(thoughtText, text)
		thoughtParts = append(thoughtParts, part)
		mu.Unlock()
	})
	ctx := WithSearchStatus(WithPart(context.Background(), topic), func(msg string) {
		mu.Lock()
		topicStatus = append(topicStatus, msg)
		mu.Unlock()
	})

	det, err := runSearchPath(ctx, impl, mode)
	if err != nil {
		t.Fatalf("%s failed: %v", mode, err)
	}
	if det == nil || len(det.Findings) != 1 || det.Findings[0].URL != pageURL {
		t.Fatalf("findings = %+v, want %q recovered from prose-wrapped JSON", det, pageURL)
	}
	assertSearchStreamRequest(t, bodies())
	mu.Lock()
	defer mu.Unlock()
	assertSearchStreamCallbacks(t, topic, reasoning, thoughtText, thoughtParts, globalStatus, topicStatus)
}

func runSearchPath(ctx context.Context, impl *impl, mode string) (*ResearchDetail, error) {
	if mode == "replaceUnread" {
		unread := []SourceSignal{{URL: "http://walled.example/paper", Domain: "walled.example", Status: "unverified", Code: "403"}}
		return impl.ReplaceUnread(ctx, "tidal storage", unread)
	}
	return impl.ResearchDetail(ctx, "tidal storage", nil)
}

func assertSearchStreamRequest(t *testing.T, reqs []map[string]any) {
	t.Helper()
	if len(reqs) != 1 {
		t.Fatalf("requests = %d, want 1", len(reqs))
	}
	so, _ := reqs[0]["stream_options"].(map[string]any)
	if reqs[0]["stream"] != true || so["include_usage"] != true || reqs[0]["response_format"] != nil {
		t.Errorf("request = %v, want stream=true, include_usage=true, no response_format", reqs[0])
	}
}

func assertSearchStreamCallbacks(t *testing.T, topic, reasoning string, thoughtText, thoughtParts, globalStatus, topicStatus []string) {
	t.Helper()
	if strings.Join(thoughtText, "") != reasoning {
		t.Errorf("thinking text = %q, want %q", strings.Join(thoughtText, ""), reasoning)
	}
	if len(thoughtParts) == 0 || slices.ContainsFunc(thoughtParts, func(p string) bool { return p != topic }) {
		t.Errorf("thinking parts = %q, want every piece labelled %q", thoughtParts, topic)
	}
	if len(globalStatus) != 0 {
		t.Errorf("global status received %q; WithSearchStatus should keep progress off it", globalStatus)
	}
	joined := strings.Join(topicStatus, "\n")
	for _, want := range []string{"suggesting URLs — waiting for the model to start", "suggesting URLs — thinking ·", "suggesting URLs — 1 URL ·"} {
		if !strings.Contains(joined, want) {
			t.Errorf("topic statuses missing %q:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, topic) {
		t.Errorf("topic status duplicated topic name %q:\n%s", topic, joined)
	}
}

// Without WithSearchStatus, search progress falls back to the global status
// channel with the part name; with it, retry-wait pauses stay on the topic
// callback too.
func TestSearchStatusFallbackAndRetryWait(t *testing.T) {
	var attempts atomic.Int32
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"error":{"message":"slow down"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"{\\\"findings\\\":[{\\\"title\\\":\\\"T\\\",\\\"content\\\":\\\"c\\\",\\\"url\\\":\\\"https://a.example/p\\\"}]}\"},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "m",
		Scraper: "none", ModelCallTimeout: 5 * time.Second, ModelCallRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var topicStatus, globalStatus []string
	a.(interface{ SetStatus(func(string)) }).SetStatus(func(msg string) {
		mu.Lock()
		globalStatus = append(globalStatus, msg)
		mu.Unlock()
	})
	ctx := WithSearchStatus(WithPart(context.Background(), "Canal locks"), func(msg string) {
		mu.Lock()
		topicStatus = append(topicStatus, msg)
		mu.Unlock()
	})
	if _, err := a.ResearchDetail(ctx, "q", nil); err != nil {
		t.Fatalf("ResearchDetail with retry: %v", err)
	}
	mu.Lock()
	if !slices.ContainsFunc(topicStatus, func(s string) bool { return strings.HasPrefix(s, "suggesting URLs — attempt 2 of 2 starts in ") }) {
		t.Errorf("topic statuses missing retry countdown: %q", topicStatus)
	}
	if len(globalStatus) != 0 {
		t.Errorf("global status received %q during retry with WithSearchStatus bound", globalStatus)
	}
	mu.Unlock()

	if _, err := a.ResearchDetail(WithPart(context.Background(), "Canal locks"), "q", nil); err != nil {
		t.Fatalf("ResearchDetail fallback: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.ContainsFunc(globalStatus, func(s string) bool { return strings.HasPrefix(s, "suggesting URLs Canal locks — ") }) {
		t.Errorf("global status fallback = %q, want part-labelled suggesting URLs status", globalStatus)
	}
}

// WithThinking routes a call's streamed reasoning to its context callback
// instead of the assistant-wide SetThinking callback.
func TestWithThinkingOverridesGlobalThinkingCallback(t *testing.T) {
	srv, _ := searchSSEServer(t, "Topic specific thought", `{"findings":[{"title":"T","content":"c","url":"https://a.example/p"}]}`)
	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "m",
		Scraper: "none", ModelCallTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var globalThought, ctxThought, ctxParts []string
	a.(interface {
		SetThinking(func(string, string, bool))
	}).SetThinking(func(text, _ string, _ bool) {
		mu.Lock()
		globalThought = append(globalThought, text)
		mu.Unlock()
	})
	ctx := WithThinking(WithPart(context.Background(), "Specs"), func(text, part string, _ bool) {
		mu.Lock()
		ctxThought = append(ctxThought, text)
		ctxParts = append(ctxParts, part)
		mu.Unlock()
	})
	if _, err := a.ResearchDetail(ctx, "q", nil); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(globalThought) != 0 {
		t.Errorf("global thinking received %q; want routed to WithThinking", globalThought)
	}
	if strings.Join(ctxThought, "") != "Topic specific thought" || !slices.Contains(ctxParts, "Specs") {
		t.Errorf("WithThinking got text=%q parts=%q", ctxThought, ctxParts)
	}
}

// Clarify ran unstreamed and the plan in JSON mode, where a provider holds a
// reasoning model's thinking back: the first two calls of a run looked stuck.
// Both stream without response_format, report the thinking with its clock and
// then their count, and read JSON wrapped in prose or a code fence.
func TestClarifyAndPlanShowProgressWithoutJSONMode(t *testing.T) {
	const reasoning = "Weighing what the question leaves open"
	questions := `{"questions":[{"id":"a","text":"Which market?","options":["Coastal","Inland"]}]}`
	plan := `{"subtopics":[{"name":"Siting","notes":"n","query":"siting","terms":["a"]},{"name":"Costs","notes":"n","query":"costs","terms":["b"]}]}`
	calls := map[string]struct {
		json, label, count string
		run                func(Assistant) (int, error)
		want               int
	}{
		"clarify": {questions, ClarifyLabel, "1 question so far", func(a Assistant) (int, error) {
			qs, err := a.Clarify(context.Background(), "tidal storage")
			return len(qs), err
		}, 1},
		"plan": {plan, PlanLabel, "2 sub-topics so far", func(a Assistant) (int, error) {
			out, err := a.Plan(context.Background(), "tidal storage", Breadth{Max: 3}, nil)
			return len(out.SubTopics), err
		}, 2},
	}
	for name, c := range calls {
		for wrap, reply := range map[string]string{"prose": "Here it is:\n" + c.json + "\nDone.", "fence": "```json\n" + c.json + "\n```"} {
			t.Run(name+"/"+wrap, func(t *testing.T) {
				srv, bodies := searchSSEServer(t, reasoning, reply)
				a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "m", ModelCallTimeout: 5 * time.Second})
				if err != nil {
					t.Fatal(err)
				}
				var mu sync.Mutex
				var status []string
				var thought strings.Builder
				a.(*impl).SetStatus(func(msg string) { mu.Lock(); defer mu.Unlock(); status = append(status, msg) })
				a.(*impl).SetThinking(func(text, _ string, _ bool) { mu.Lock(); defer mu.Unlock(); thought.WriteString(text) })
				if n, err := c.run(a); err != nil || n != c.want {
					t.Fatalf("read %d entries, %v; want %d", n, err, c.want)
				}
				assertSearchStreamRequest(t, bodies())
				mu.Lock()
				defer mu.Unlock()
				if thought.String() != reasoning {
					t.Errorf("reasoning = %q, want %q", thought.String(), reasoning)
				}
				for _, want := range []string{"waiting for the model to start (0s)", "thinking · 0:00", c.count + " · 0:00"} {
					if !slices.Contains(status, c.label+" — "+want) {
						t.Errorf("status %q lacks %q", status, c.label+" — "+want)
					}
				}
			})
		}
	}
}

// The clock of both calls moves while the model thinks, and an answer written
// whole within a second still ends on its full count: throttled to a line a
// second, a plan of three ended on "0 sub-topics so far".
func TestClarifyAndPlanTickAndEndOnTheirCount(t *testing.T) {
	// An option that reads as the key is not another question.
	question := `{"text":"Which?","options":["options","futures"]}`
	topic := `{"name":"N","notes":"n","query":"q","terms":["a"]}`
	calls := map[string]struct {
		open, entry, label, last string
		run                      func(Assistant) error
	}{
		"clarify": {`{"questions":[`, question, ClarifyLabel, "3 questions so far", func(a Assistant) error {
			_, err := a.Clarify(context.Background(), "tidal storage")
			return err
		}},
		"plan": {`{"subtopics":[`, topic, PlanLabel, "3 sub-topics so far", func(a Assistant) error {
			_, err := a.Plan(context.Background(), "tidal storage", Breadth{Max: 3}, nil)
			return err
		}},
	}
	for name, c := range calls {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			moved := make(chan struct{})
			srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				send := func(field, text string) {
					fmt.Fprintf(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{%q:%q}}]}\n\n", field, text)
					w.(http.Flusher).Flush()
				}
				// One piece of reasoning, then a pause: the clock must move
				// with nothing new arriving.
				send("reasoning", "Weighing it")
				select {
				case <-moved:
				case <-time.After(5 * time.Second):
				}
				for _, chunk := range []string{c.open, c.entry, "," + c.entry, "," + c.entry, "]}"} {
					send("content", chunk)
				}
				fmt.Fprint(w, "data: [DONE]\n\n")
			}))
			defer srv.Close()
			a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "m", ModelCallTimeout: 20 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			var mu sync.Mutex
			var once sync.Once
			var status []string
			a.(*impl).SetStatus(func(msg string) {
				mu.Lock()
				defer mu.Unlock()
				status = append(status, msg)
				if msg == c.label+" — thinking · 0:01" {
					once.Do(func() { close(moved) })
				}
			})
			if err := c.run(a); err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(status) == 0 || !strings.HasPrefix(status[len(status)-1], c.label+" — "+c.last) {
				t.Errorf("status %q, want it to end on %q", status, c.last)
			}
			if !slices.Contains(status, c.label+" — thinking · 0:01") {
				t.Errorf("status %q: the clock did not move while the model thought", status)
			}
		})
	}
}

// The early calls' status keeps its clock through a pause, in thinking and in
// the answer, until the stall notice takes over at ten seconds.
func TestEarlyStatusTicksThroughAPause(t *testing.T) {
	start := time.Now()
	now := start
	var got []string
	report := newStreamReporter(PlanLabel, entriesUnit("sub-topic so far", "sub-topics so far", "notes"), true,
		func() time.Time { return now }, func(m string) { got = append(got, m) })
	for _, step := range []struct {
		at                int
		partial, thinking string
		want              string
	}{
		{0, "", "hm", "thinking · 0:00"},
		{5, "", "hm", "thinking · 0:05"},
		{9, "", "hm", "thinking · 0:09"},
		{10, "", "hm", "no new output for 10s · 0:10"},
		{11, `{"notes":`, "hm", "1 sub-topic so far · 0:11"},
		{15, `{"notes":`, "hm", "1 sub-topic so far · 0:15"},
		{21, `{"notes":`, "hm", "no new output for 10s · 0:21"},
	} {
		now = start.Add(time.Duration(step.at) * time.Second)
		report(step.partial, step.thinking)
		if last := got[len(got)-1]; last != PlanLabel+" — "+step.want {
			t.Errorf("at %ds the status reads %q, want %q", step.at, last, step.want)
		}
	}
}

// The later phases' status stood still through a pause under ten seconds:
// only the clarifying check and the planning moved their clock on, and a
// provider that paused five seconds after its first reasoning read
// "thinking · 0:00" throughout. Every phase now ticks each second until the
// stall notice takes over.
func TestLaterPhaseStatusTicksThroughAPause(t *testing.T) {
	for _, c := range []struct {
		label string
		unit  progressUnit
		first string
		after string
	}{
		{"analyzing", analysisUnit, `{"interpretation":"x","claims":[{"claim":"a"`, "listing what the sources show · 1 claim"},
		{"fact-checking", entriesUnit("judged", "judged", "status", "follows"), `[{"status":"supported"`, "1 judged"},
		{"writing the report", wordsUnit, "one two", "2 words"},
		{"suggesting URLs", entriesUnit("URL", "URLs", "url"), `{"url":"https://a.example"`, "1 URL"},
	} {
		t.Run(c.label, func(t *testing.T) {
			start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			now := start
			var got []string
			report := newStreamReporter(c.label, c.unit, false,
				func() time.Time { return now }, func(m string) { got = append(got, m) })
			for _, step := range []struct {
				ms                int
				partial, thinking string
				want              string
			}{
				{0, "", "hm", "thinking · 0:00"},
				{1000, "", "hm", "thinking · 0:01"},
				{1500, "", "hm", "thinking · 0:01"}, // not due yet
				{5000, "", "hm", "thinking · 0:05"},
				{9000, "", "hm", "thinking · 0:09"},
				{10000, "", "hm", "no new output for 10s · 0:10"},
				{11000, c.first, "hm", c.after + " · 0:11"},
				{12000, c.first, "hm", c.after + " · 0:12"},
				{16000, c.first, "hm", c.after + " · 0:16"},
				{21000, c.first, "hm", "no new output for 10s · 0:21"},
			} {
				now = start.Add(time.Duration(step.ms) * time.Millisecond)
				report(step.partial, step.thinking)
				if last := got[len(got)-1]; last != c.label+" — "+step.want {
					t.Errorf("at %dms the status reads %q, want %q", step.ms, last, step.want)
				}
			}
			if len(got) != 9 {
				t.Errorf("%d lines, want 9 (one a second at most): %q", len(got), got)
			}
		})
	}
}

// Answer text that arrives within a second of the last line is not counted
// then (the throttle). With the clock ticking through a pause, the next due
// tick repeated the count from before that text: through the pause, and on a
// stream with gaps, where the tick took each due line and the count froze
// while words kept coming. The tick now counts what arrived since.
func TestStatusTickCountsTextThatArrivedBetweenLines(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	now := start
	var got []string
	report := newStreamReporter("writing the report", wordsUnit, false,
		func() time.Time { return now }, func(m string) { got = append(got, m) })
	for _, step := range []struct {
		ms      int
		partial string
		want    string // the last line after the step
	}{
		{0, "one", "1 word · 0:00"},
		{900, "one two three", "1 word · 0:00"}, // throttled
		{1000, "one two three", "3 words (+2 in 1s) · 0:01"},
		{1100, "one two three four", "3 words (+2 in 1s) · 0:01"},      // throttled
		{1600, "one two three four five", "3 words (+2 in 1s) · 0:01"}, // throttled
		{2000, "one two three four five", "5 words (+2 in 1s) · 0:02"},
		{3000, "one two three four five", "5 words · 0:03"},
		{6000, "one two three four five", "5 words · 0:06"},
		{12000, "one two three four five", "no new output for 10s · 0:12"},
	} {
		now = start.Add(time.Duration(step.ms) * time.Millisecond)
		report(step.partial, "")
		if last := got[len(got)-1]; last != "writing the report — "+step.want {
			t.Errorf("at %dms the status reads %q, want %q", step.ms, last, step.want)
		}
	}
}

// When an OpenAI-compatible server ignores stream:true and answers with a plain
// JSON body, callStreaming retries once without streaming. Topic-scoped
// elapsed progress must keep ticking through that unstreamed wait so the row
// does not freeze on the first attempt's last line.
func TestSearchUnstreamedFallbackKeepsTicking(t *testing.T) {
	ticked := make(chan struct{})
	var tickOnce sync.Once
	var attempts atomic.Int32
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			// Non-SSE response to stream:true leaves the stream empty and
			// triggers the unstreamed compatibility retry.
			fmt.Fprint(w, `{"id":"1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"{}"}}]}`)
			return
		}
		select {
		case <-ticked:
		case <-r.Context().Done():
			return
		case <-time.After(3 * time.Second):
		}
		fmt.Fprint(w, `{"id":"2","object":"chat.completion","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"{\"findings\":[{\"title\":\"T\",\"content\":\"c\",\"url\":\"https://a.example/p\"}]}"}}]}`)
	}))
	ctx, cancel := context.WithCancel(context.Background())
	defer func() {
		tickOnce.Do(func() { close(ticked) })
		cancel()
		srv.Close()
	}()

	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "m",
		Scraper: "none", ModelCallTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var statuses []string
	var waitingTicks int
	sctx := WithSearchStatus(ctx, func(msg string) {
		mu.Lock()
		statuses = append(statuses, msg)
		if strings.HasPrefix(msg, "suggesting URLs — waiting for response · ") {
			waitingTicks++
			if waitingTicks >= 2 {
				tickOnce.Do(func() { close(ticked) })
			}
		}
		mu.Unlock()
	})
	det, err := a.ResearchDetail(sctx, "q", nil)
	if err != nil {
		t.Fatalf("ResearchDetail: %v", err)
	}
	if len(det.Findings) != 1 || det.Findings[0].URL != "https://a.example/p" {
		t.Fatalf("findings = %+v, want https://a.example/p", det.Findings)
	}
	mu.Lock()
	defer mu.Unlock()
	if waitingTicks < 2 {
		t.Errorf("waiting ticks = %d, want at least 2 during unstreamed fallback:\n%s", waitingTicks, strings.Join(statuses, "\n"))
	}
}

// A follow-up may name a page to read instead of a search, under any of the
// keys a list comes in.
func TestFollowUpEntriesAreSearchesOrReads(t *testing.T) {
	for _, key := range followUpKeys {
		m, _ := parseJSONObject(`{"` + key + `":[{"name":"N","query":"q"},{"name":"R","url":"https://a.example/x","about":"limits"},"plain",{"name":"nothing"}]}`)
		want := []FollowUpQuery{{Name: "N", Query: "q"}, {Name: "R", URL: "https://a.example/x", About: "limits"}, {Query: "plain"}}
		if got := followUpAsked(m); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v", key, got)
		}
		empty, _ := parseJSONObject(`{"` + key + `":[]}`)
		if !noFollowUpsAsked(empty) || noFollowUpsAsked(m) {
			t.Errorf("%s: an empty list and only that says nothing is open", key)
		}
	}
}

// The SDK took the organization from the process's environment when the
// client was built, and Go the proxy once per process: with serve following
// the .env, a run could ask with one load's key and the next one's
// organization, and a changed proxy waited for a restart.
func TestRequestsGoByTheEnvironmentOfTheirLoad(t *testing.T) {
	for _, name := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "HTTP_PROXY", "http_proxy", "NO_PROXY", "no_proxy"} {
		t.Setenv(name, "")
	}
	// What the .env says by the time the clients are built.
	t.Setenv("OPENAI_ORG_ID", "org-later")
	t.Setenv("OPENAI_PROJECT_ID", "project-later")
	t.Setenv("OPENAI_CUSTOM_HEADERS", "X-Mark: later")
	t.Setenv("ANTHROPIC_CUSTOM_HEADERS", "X-Mark: later")

	// proxy answers for any host and keeps the last request's headers.
	proxy := func() (env string, last func() http.Header) {
		var mu sync.Mutex
		var got http.Header
		srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			got = r.Header.Clone()
			mu.Unlock()
			w.WriteHeader(http.StatusBadRequest)
		}))
		t.Cleanup(srv.Close)
		return "HTTP_PROXY=" + srv.URL, func() http.Header {
			mu.Lock()
			defer mu.Unlock()
			h := got
			got = nil
			return h
		}
	}
	proxy1, last1 := proxy()
	proxy2, last2 := proxy()
	loads := map[string]Config{
		"openai": {OpenAIAPIKey: "k", OpenAIBaseURL: "http://model.invalid/v1", OpenAIModel: "m"},
		"claude": {Provider: "claude", AnthropicAPIKey: "k", AnthropicBaseURL: "http://model.invalid", ClaudeModel: "m"},
	}
	for provider, cfg := range loads {
		cfg.ModelCallTimeout = 5 * time.Second
		chat := func(env ...string) *Chat {
			t.Helper()
			cfg.Env = tools.NewEnv(env)
			c, err := NewChat(cfg, "overview", nil)
			if err != nil {
				t.Fatal(err)
			}
			return c
		}
		asks := func(c *Chat, through, other func() http.Header, org, project, mark string) {
			t.Helper()
			_, _ = c.Ask(context.Background(), "q")
			h := through()
			if h == nil || other() != nil {
				t.Fatalf("%s: the request did not go through its load's proxy", provider)
			}
			if provider == "claude" {
				org, project = "", ""
			}
			if h.Get("OpenAI-Organization") != org || h.Get("OpenAI-Project") != project || h.Get("X-Mark") != mark {
				t.Errorf("%s: organization %q, project %q, mark %q; want %q, %q, %q", provider,
					h.Get("OpenAI-Organization"), h.Get("OpenAI-Project"), h.Get("X-Mark"), org, project, mark)
			}
		}
		first := chat(proxy1)
		asks(first, last1, last2, "", "", "")
		second := chat(proxy2, "OPENAI_ORG_ID=org-b", "OPENAI_PROJECT_ID=project-b",
			"OPENAI_CUSTOM_HEADERS=X-Mark: b", "ANTHROPIC_CUSTOM_HEADERS=X-Mark: b")
		asks(second, last2, last1, "org-b", "project-b", "b")
		asks(first, last1, last2, "", "", "")
	}
}

// Go's allowance and list price are not balance charges. Even a response
// with positive cost and no billing source cannot establish a charge.
func TestOpenCodeGoBalanceChargesReachCap(t *testing.T) {
	usages := []string{
		`{"prompt_tokens":100,"completion_tokens":25,"cost":0,"opencode":{"billing_source":"go","list_cost":0.5,"allowance":0.3}}`,
		`{"prompt_tokens":100,"completion_tokens":25,"cost":0.5,"opencode":{"billing_source":"go-plus"}}`,
		`{"prompt_tokens":100,"completion_tokens":25}`,
		`{"prompt_tokens":100,"completion_tokens":25,"cost":0.5}`,
		`{"prompt_tokens":100,"completion_tokens":25,"opencode":{"billing_source":"balance","list_cost":0.5}}`,
		`{"prompt_tokens":100,"completion_tokens":25,"cost":0.125,"opencode":{"billing_source":"balance","list_cost":0.5}}`,
		`{"prompt_tokens":100,"completion_tokens":25,"cost":0.25,"opencode":{"billing_source":"balance"}}`,
	}
	for _, path := range []string{"/zen/go/v1", "/inference/go/openai/v1"} {
		for _, streamed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%t", path, streamed), func(t *testing.T) {
				testGoBilling(t, path, streamed, usages)
			})
		}
	}
}

// newProbeServer answers each vision probe with what reply makes of the
// strip's real letters, and records the efforts it was sent.
func newProbeServer(t *testing.T, reply func(call int, want string) string) (url string, efforts func() []any) {
	t.Helper()
	var mu sync.Mutex
	var sent []any
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Messages []struct{ Content json.RawMessage }
		}
		var fields map[string]any
		if json.Unmarshal(body, &req) != nil || json.Unmarshal(body, &fields) != nil {
			t.Errorf("unreadable request: %s", body)
		}
		mu.Lock()
		sent = append(sent, fields["reasoning_effort"])
		n := len(sent)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "probe", "object": "chat.completion", "model": "test",
			"choices": []any{map[string]any{"index": 0, "finish_reason": "stop",
				"message": map[string]string{"role": "assistant", "content": reply(n, probeAnswer(t, req.Messages))}}},
			"usage": map[string]int{"prompt_tokens": 10, "completion_tokens": 8, "total_tokens": 18},
		})
	}))
	t.Cleanup(srv.Close)
	return srv.URL, func() []any { mu.Lock(); defer mu.Unlock(); return slices.Clone(sent) }
}

// misread is want with its first square wrong.
func misread(want string) string {
	if want[0] == 'R' {
		return "G" + want[1:]
	}
	return "R" + want[1:]
}

func probeWith(t *testing.T, url string) (*impl, error) {
	t.Helper()
	a, err := New(Config{OpenAIAPIKey: "k", OpenAIModel: "test", OpenAIBaseURL: url,
		Effort: Effort{Summarize: "high", Vision: "low"}})
	if err != nil {
		t.Fatal(err)
	}
	return a.(*impl), VerifyVision(context.Background(), a)
}

// Image calls borrowed the summarize effort, whose default sends no level.
// Pi's provider reads no level as thinking off, and a model that can see
// then misread the probe.
func TestImageCallsSendTheVisionEffort(t *testing.T) {
	url, efforts := newProbeServer(t, func(_ int, want string) string { return want })
	a, err := probeWith(t, url)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := visionChallenge()
	if _, err := a.InspectImage(context.Background(), "p", data, "image/png"); err != nil {
		t.Fatal(err)
	}
	if got := efforts(); !slices.Equal(got, []any{"low", "low"}) {
		t.Errorf("probe and verdict sent efforts %v, want low for both", got)
	}
}

// A misread was reported as a model without vision, and the user turned
// images off instead of raising the effort.
func TestVisionMisreadNamesTheColoursAndTheEffort(t *testing.T) {
	var last string
	url, efforts := newProbeServer(t, func(_ int, want string) string { last = want; return misread(want) })
	_, err := probeWith(t, url)
	if !errors.Is(err, ErrVisionMisread) {
		t.Fatalf("err = %v, want a misread", err)
	}
	for _, want := range []string{"expected " + last, "got " + misread(last), "effort low", "reasoning_effort.vision"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q: %v", want, err)
		}
	}
	if n := len(efforts()); n != 2 {
		t.Errorf("%d probes, want one retry and no more", n)
	}
}

// One slip by a model that can see does not fail the run.
func TestVisionProbeAsksAgainAfterOneMisread(t *testing.T) {
	url, efforts := newProbeServer(t, func(call int, want string) string {
		if call == 1 {
			return misread(want)
		}
		return want
	})
	if _, err := probeWith(t, url); err != nil {
		t.Fatal(err)
	}
	if n := len(efforts()); n != 2 {
		t.Errorf("%d probes, want 2", n)
	}
}

// A reply that is not eight colours is a model that saw nothing: it keeps
// the advice to change model, and is not asked again.
func TestVisionProbeWithoutColoursAsksForAnotherModel(t *testing.T) {
	for _, reply := range []string{"I support images.", "XXXXXXXX", "RGB", ""} {
		url, efforts := newProbeServer(t, func(int, string) string { return reply })
		_, err := probeWith(t, url)
		if err == nil || errors.Is(err, ErrVisionMisread) || !strings.Contains(err.Error(), "choose a vision-capable API model") {
			t.Errorf("reply %q: err = %v", reply, err)
		}
		if n := len(efforts()); reply != "" && n != 1 {
			t.Errorf("reply %q: %d probes, want 1", reply, n)
		}
	}
}

// Formatting around the right colours is not a misread.
func TestVisionProbeIgnoresTheReplysFormatting(t *testing.T) {
	url, _ := newProbeServer(t, func(_ int, want string) string {
		return "**" + strings.ToLower(strings.Join(strings.Split(want, ""), ", ")) + "**.\n"
	})
	if _, err := probeWith(t, url); err != nil {
		t.Fatal(err)
	}
}

// A spending cap reached by the first try stops the second, and is not
// reported as a model that cannot see.
func TestVisionRetryStopsAtTheSpendingCap(t *testing.T) {
	url, efforts := newProbeServer(t, func(_ int, want string) string { return misread(want) })
	a, err := New(Config{OpenAIAPIKey: "k", OpenAIModel: "test", OpenAIBaseURL: url, Budget: Budget{MaxTokens: 10}})
	if err != nil {
		t.Fatal(err)
	}
	err = VerifyVision(context.Background(), a)
	if !errors.Is(err, ErrBudgetExceeded) || strings.Contains(err.Error(), "vision-capable") {
		t.Errorf("err = %v, want the cap and no advice about the model", err)
	}
	if n := len(efforts()); n != 1 {
		t.Errorf("%d probes, want 1", n)
	}
}

// A run's image check that ran out of time waiting for a rate limit to clear
// was reported as a timeout, and so as a model that may not see.
func TestVisionProbeHeldByARateLimitSaysSo(t *testing.T) {
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	a, _, _ := throttled(t, srv, time.Second, limit.Store{})
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	err := VerifyVision(ctx, a)
	unasked, ok := errors.AsType[*VisionUnasked](err)
	if !ok || unasked.Fix != "try again later" || !strings.Contains(err.Error(), "rate limit") {
		t.Errorf("err = %v, want the rate limit and no advice about the model", err)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v no longer reads as the context's", err)
	}
}

// doctor printed a SearXNG's refused engines and no next step; a CAPTCHA
// alone, whose status is "unavailable", is the same case.
func TestDoctorSaysWhatToDoWhenTheEnginesRefuse(t *testing.T) {
	for _, why := range []string{"CAPTCHA", "Suspended: too many requests"} {
		srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"results":[],"unresponsive_engines":[["engine a","` + why + `"]]}`))
		}))
		t.Cleanup(srv.Close)
		c := CheckSearch(context.Background(), Config{SearXNGURL: srv.URL, ModelCallTimeout: time.Second})[0]
		want := "wait a few minutes and try again, enable more engines in SearXNG's settings.yml, or choose another engine: drsh setup search"
		if c.OK || !strings.Contains(c.Detail, "engine a ("+why+")") || c.Fix != want {
			t.Errorf("%s: %+v", why, c)
		}
	}
}

// doctor printed a SearXNG's and a Firecrawl's address as configured, so the
// password or key in it reached the terminal, a CI log and, through Pi, the
// model provider.
func TestDoctorPrintsNoCredentialsOfSearchOrScraper(t *testing.T) {
	for name, h := range map[string]http.HandlerFunc{
		"answers": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"results":[{"title":"t","url":"https://a.example/x","content":"c"}],"success":true,"data":{"markdown":"text"}}`))
		},
		// As Express does, which Firecrawl is served with.
		"echoes the path": func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "Cannot "+r.Method+" "+r.RequestURI, http.StatusNotFound)
		},
		"another page": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<title>Router</title><p>Welcome to the router's page</p>"))
		},
		"hangs up": func(w http.ResponseWriter, _ *http.Request) {
			c, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = c.Close()
			}
		},
	} {
		srv := newChatServer(h)
		t.Cleanup(srv.Close)
		checkNoCredentials(t, name, srv.Listener.Addr().String(), name == "answers")
	}
	gone := newChatServer(http.NotFoundHandler())
	addr := gone.Listener.Addr().String()
	gone.Close()
	checkNoCredentials(t, "refuses", addr, false)
}

// checkNoCredentials runs both checks against the service at addr with a
// credential in each part of its address, and in ones that are no valid URL.
func checkNoCredentials(t *testing.T, name, addr string, ok bool) {
	t.Helper()
	valid := []string{
		"http://annuser:dummy-pw@" + addr,
		"http://annuser:du%40mmy-pw@" + addr,
		"http://" + addr + "/sk-dummy-pw-1234",
		// Keys no rule tells from a word or a number, and a short one.
		"http://" + addr + "/12345678901234567890123456789012",
		"http://" + addr + "/dummytoken/api",
		"http://" + addr + "/sk-abc",
		"http://" + addr + "/?key=dummy-pw",
		"http://" + addr + "/?k=dummy",
	}
	invalid := []string{
		"http://annuser:dummy/pw@" + addr,
		"http://annuser:dummy pw@" + addr,
		"http://annuser:dummy,pw@" + addr,
		"http://annuser:1#dummy-pw@" + addr,
		"http://annuser:1/dummy-pw@" + addr,
		"annuser:dummy-pw@" + addr,
		"firecrawl/dummytoken",
		"localhost?key=dummytoken",
	}
	for i, raw := range append(valid, invalid...) {
		for _, fallback := range []string{"", "exa"} {
			cfg := Config{SearXNGURL: raw, SearchFallback: fallback, Scraper: "firecrawl", FirecrawlURL: raw, ModelCallTimeout: time.Second}
			search, scraper := CheckSearch(context.Background(), cfg)[0], CheckScraper(context.Background(), cfg)
			for _, c := range []Check{search, scraper} {
				line := c.Detail + " " + c.Fix
				for _, secret := range []string{"annuser", "dummy", "mmy-pw", "pw@", "123456789", "sk-abc"} {
					if strings.Contains(line, secret) {
						t.Errorf("%s, %s: %q in %q", name, raw, secret, line)
					}
				}
			}
			// The scraper's line always names the address.
			if i < len(valid) && !strings.Contains(scraper.Detail, addr) {
				t.Errorf("%s, %s: no host and port in %q", name, raw, scraper.Detail)
			}
			if i < 6 && fallback == "" && (search.OK != ok || scraper.OK != ok || !strings.Contains(search.Detail, addr)) {
				t.Errorf("%s, %s: search %+v, scraper %+v", name, raw, search, scraper)
			}
		}
	}
}

// The brief and a run's saved record named user:password@host, an address
// with no scheme, whole.
func TestShownHostHasNoCredentials(t *testing.T) {
	for raw, want := range map[string]string{
		"annuser:dummy-pw@sx.example:8888": "sx.example:8888",
		"http://ann:dummy-pw@sx.example":   "sx.example",
		"localhost:8888":                   "localhost:8888",
		"":                                 "[unset]",
	} {
		if got := host(raw); got != want {
			t.Errorf("host(%q) = %q, want %q", raw, got, want)
		}
	}
}

// Doctor showed a healthy fallback under a search setting that a run stops
// at, and gave no next step for a SearXNG address that answers 404.
func TestDoctorSaysARunStopsAtASetting(t *testing.T) {
	serve := func(code int, body string) string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			_, _ = w.Write([]byte(body))
		}))
		t.Cleanup(srv.Close)
		return srv.URL
	}
	const results = `{"results":[{"url":"https://a.example","title":"a"}],"engineTimings":[]}`
	missing, down, ok := serve(404, "nope"), serve(502, ""), serve(200, results)
	bare := serve(200, `{"results":[],"engineTimings":[]}`)
	for name, tc := range map[string]struct {
		cfg       Config
		note, fix string
	}{
		"SearXNG 404": {Config{SearXNGURL: missing, SearchFallback: "degoog", DegoogURL: ok},
			"; a run stops at this setting instead of searching with degoog", "check that searxng_url (SEARXNG_URL)"},
		"another setting": {Config{SearchEngine: "degoog", DegoogURL: bare, SearchFallback: "searxng", SearXNGURL: ok},
			"; a run stops at this setting instead of searching with searxng", "install a web engine in degoog"},
		"no fallback answered": {Config{SearXNGURL: missing, SearchFallback: "degoog", DegoogURL: down},
			"", "check that searxng_url (SEARXNG_URL)"},
		"no fallback": {Config{SearXNGURL: missing}, "", "check that searxng_url (SEARXNG_URL)"},
	} {
		tc.cfg.ModelCallTimeout = time.Second
		c := CheckSearch(context.Background(), tc.cfg)[0]
		if c.OK || !strings.HasSuffix(c.Detail, tc.note) || strings.Contains(c.Detail, "a run stops") != (tc.note != "") || !strings.HasPrefix(c.Fix, tc.fix) {
			t.Errorf("%s: %+v", name, c)
		}
	}
}

// The setting can be a fallback's own, with the first engine only down.
func TestDoctorNamesTheFallbackARunStopsAt(t *testing.T) {
	bad := fmt.Errorf("%w: key", tools.ErrSearchConfig)
	engines := []tools.Searcher{slowEngine{name: "searxng"}, slowEngine{name: "exa"}, slowEngine{name: "brave"}}
	checks := make([]Check, 3)
	excuseFallbacks(checks, []error{errors.New("down"), bad, nil}, engines)
	if checks[0].OK || checks[0].Detail != "; a run stops at exa's setting instead of searching with brave" {
		t.Errorf("%+v", checks[0])
	}
}
