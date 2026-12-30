package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/kb"
	"github.com/juanhuttemann/deep-research/internal/period"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

// mcpCmd serves research and the knowledge base to an agent over MCP, on
// stdin and stdout. It lives as long as the client that started it.
func mcpCmd(load func() (Deps, error)) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "serve research and saved sources to an agent over MCP (stdio)",
		Long: "Serves the Model Context Protocol on stdin and stdout, for an agent or desktop app to start.\n" +
			"Its tools run fact-checked research, answer questions about finished runs and search their\n" +
			"saved sources. It stops when the client disconnects; a run still going is cancelled and its\n" +
			"checkpoint kept.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return runMCP(cmd, load) },
	}
	cmd.Flags().String("reports", "", "directory for the runs' files, and the only one the tools read (default ~/.deep-research/runs)")
	cmd.Flags().Int64("max-tokens", 0, "cap each run, and all questions about one run, at this many tokens; a tool call can only lower it (0 = max_tokens from the config)")
	cmd.Flags().Float64("max-cost-usd", 0, "cap each run, and all questions about one run, at this estimated cost in US dollars; a tool call can only lower it (0 = max_cost_usd from the config)")
	return cmd
}

func runMCP(cmd *cobra.Command, load func() (Deps, error)) error {
	if err := checkBudget(cmd, Deps{}); err != nil {
		return err
	}
	reports, err := mcpReports(cmd)
	if err != nil {
		return err
	}
	load = serveBudget(cmd, load)
	// A configuration that does not load fails here, where the client shows
	// it, and not at the first call.
	d, err := load()
	if err != nil {
		return err
	}
	// A client that wants the server gone may signal it: a run still going
	// then ends as it does when the client disconnects.
	ctx, stop := stopOnSignal(cmd, false)
	defer stop()
	s := newMCPServer(ctx, load, reports, cmd.ErrOrStderr())
	// Whatever the client does, the run it left has to stop: nothing would be
	// there to read it.
	defer s.close()
	err = s.server(d.Config, cmd.Root().Version).Run(ctx, &mcp.IOTransport{
		Reader: io.NopCloser(cmd.InOrStdin()), Writer: keepOpen{cmd.OutOrStdout()}})
	if ctx.Err() != nil {
		return nil // stopped by a signal, which main ends the process by
	}
	return err
}

// keepOpen is a writer the transport's end leaves open.
type keepOpen struct{ io.Writer }

func (keepOpen) Close() error { return nil }

// mcpReports is the server's reports directory, absolute. It is not the
// CLI's "reports": a desktop app starts its servers in a folder nobody chose.
func mcpReports(cmd *cobra.Command) (string, error) {
	if dir, _ := cmd.Flags().GetString("reports"); dir != "" {
		return filepath.Abs(dir)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("no home directory to keep runs in, name a folder with --reports: %w", err)
	}
	return filepath.Join(home, ".deep-research", "runs"), nil
}

// mcpServer is what the tools of one drsh mcp share.
type mcpServer struct {
	// ctx is the server's: a run outlives the call that started it.
	ctx     context.Context
	cancel  context.CancelFunc
	load    func() (Deps, error)
	reports string
	log     io.Writer
	kb      kb.Base

	mu       sync.Mutex
	closed   bool
	sessions []*mcpSession // in the order they started
	asked    map[string]*mcpAsked
	running  sync.WaitGroup
}

func newMCPServer(ctx context.Context, load func() (Deps, error), reports string, log io.Writer) *mcpServer {
	ctx, cancel := context.WithCancel(ctx)
	return &mcpServer{ctx: ctx, cancel: cancel, load: load, reports: reports, log: log, kb: webKBBase(reports),
		asked: map[string]*mcpAsked{}}
}

// mcpStopWait bounds how long the server waits for a cancelled run to end. Its
// checkpoint is written as the run goes, so giving up loses no search.
const mcpStopWait = 20 * time.Second

// close cancels the run still going and waits for its done line.
func (s *mcpServer) close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.cancel()
	ended := make(chan struct{})
	go func() { s.running.Wait(); close(ended) }()
	select {
	case <-ended:
	case <-time.After(mcpStopWait):
	}
}

const mcpInstructions = "drsh researches a question on the web and fact-checks the answer against the pages it read. " +
	"A run takes minutes: research_start returns an id at once, research_status says how it is going, and " +
	"research_result gives the report. Before starting one, kb_search and research_list find what earlier runs " +
	"already cover. Statements listed as blocked did not pass the fact-check: do not report them as facts."

// server is the MCP server with its tools, their settings as cfg has them.
func (s *mcpServer) server(cfg config.Config, version string) *mcp.Server {
	if version == "" {
		version = "dev"
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: "drsh", Title: "Deep Research", Version: version},
		&mcp.ServerOptions{Instructions: mcpInstructions, Capabilities: &mcp.ServerCapabilities{}})
	reads := &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: new(false)}
	adds := &mcp.ToolAnnotations{DestructiveHint: new(false)}
	mcp.AddTool(srv, &mcp.Tool{Name: "research_start", Annotations: adds, InputSchema: mcpStartSchema(cfg),
		Description: "Start a fact-checked research run on a question, or resume a stopped one, and return its id at once. " +
			"The run goes on in the background for minutes and spends model requests. One runs at a time. " +
			"Follow it with research_status, then read it with research_result."}, s.start)
	mcp.AddTool(srv, &mcp.Tool{Name: "research_status", Annotations: reads,
		Description: "How a run is going: its status, phase, sub-topics, sources, tokens and estimated cost."}, s.status)
	mcp.AddTool(srv, &mcp.Tool{Name: "research_result", Annotations: reads,
		Description: "A finished run's answer, confidence, blocked statements (those the fact-check did not approve), " +
			"citations, file paths and full Markdown report."}, s.result)
	mcp.AddTool(srv, &mcp.Tool{Name: "research_cancel", Annotations: adds,
		Description: "Cancel the active run. Its searches are kept: research_start with resume goes on from them."}, s.cancelRun)
	mcp.AddTool(srv, &mcp.Tool{Name: "research_list", Annotations: reads,
		Description: "List runs: those this server started, then those saved in its reports folder, newest first. " +
			"A stopped run can be resumed with research_start."}, s.list)
	mcp.AddTool(srv, &mcp.Tool{Name: "research_ask", Annotations: adds,
		Description: "Ask a question about a finished run. A model answers it from the run's report and saved pages, without " +
			"searching. The answer is not fact-checked, and the question and answer are saved with the run."}, s.ask)
	mcp.AddTool(srv, &mcp.Tool{Name: "kb_search", Annotations: reads,
		Description: "Search the pages earlier runs saved, offline and without a model. Returns passages with the capture id kb_show takes."}, s.kbSearch)
	mcp.AddTool(srv, &mcp.Tool{Name: "kb_show", Annotations: reads,
		Description: "Show one saved page in full, with what the run that read it concluded from it."}, s.kbShow)
	return srv
}

// mcpStartSchema is research_start's input, its settings generated from
// ui.Settings so that they are the ones every other surface offers. Clarify is
// left out: a run over MCP has nobody to ask.
func mcpStartSchema(cfg config.Config) *jsonschema.Schema {
	props := map[string]*jsonschema.Schema{
		"question": {Type: "string", Description: "What to research. Required unless resume is given."},
		"resume": {Type: "string", Description: "The id of a stopped run to go on with, instead of a question. It keeps its own " +
			"question and settings: only the caps can be given with it."},
		"domains":      {Type: "array", Items: &jsonschema.Schema{Type: "string"}, Description: "Research only these sites, such as example.org."},
		"max_tokens":   {Type: "integer", Minimum: new(1.0), Description: "Stop the run's model calls after this many tokens." + mcpCapNote},
		"max_cost_usd": {Type: "number", ExclusiveMinimum: new(0.0), Description: "Stop the run's model calls at this estimated cost in US dollars." + mcpCapNote},
	}
	for _, st := range mcpSettings(cfg) {
		p := &jsonschema.Schema{Type: "string", Description: st.Help + " Default: " + st.Value + "."}
		if st.Count {
			p.Type, p.Minimum = "integer", new(float64(st.Min))
			if st.Max > 0 {
				p.Maximum = new(float64(st.Max))
			}
			if st.Min == 0 {
				p.Description += " 0 is auto."
			}
		} else {
			for _, o := range st.Opts {
				p.Enum = append(p.Enum, o.Value)
			}
		}
		props[mcpParam(st)] = p
	}
	return &jsonschema.Schema{Type: "object", Properties: props, AdditionalProperties: &jsonschema.Schema{Not: &jsonschema.Schema{}}}
}

const mcpCapNote = " It can only lower the cap the server was given."

// mcpSettings are the run settings research_start takes, at cfg's defaults.
func mcpSettings(cfg config.Config) []ui.Setting {
	var out []ui.Setting
	for _, st := range ui.Settings(defaultSettings(cfg)) {
		if st.Key != ui.SettingClarify {
			out = append(out, st)
		}
	}
	return out
}

// mcpParam is a setting's name as a tool argument.
func mcpParam(st ui.Setting) string { return strings.ReplaceAll(st.Key, "-", "_") }

// mcpChosen are the settings given in args, by key, as web.Request has them.
func mcpChosen(args map[string]json.RawMessage, cfg config.Config) (map[string]string, error) {
	chosen := map[string]string{}
	for _, st := range mcpSettings(cfg) {
		raw, ok := args[mcpParam(st)]
		if !ok {
			continue
		}
		if st.Count {
			var n int
			if err := json.Unmarshal(raw, &n); err != nil {
				return nil, fmt.Errorf("%s: %s is not a whole number", mcpParam(st), raw)
			}
			if other := chosen[st.Excludes]; n > 0 && other != "" && other != "0" {
				return nil, fmt.Errorf("%s and %s are two ways to ask for one length: give one", st.Excludes, st.Key)
			}
			chosen[st.Key] = strconv.Itoa(n)
			continue
		}
		var v string
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, fmt.Errorf("%s: %s is not a string", mcpParam(st), raw)
		}
		chosen[st.Key] = v
	}
	return chosen, nil
}

// lowerCaps is the caps of one call: those asked for, 0 for none, each under
// the server's. One above it is refused and not trimmed, as the agent that
// asked for it would count on it.
func lowerCaps(server agent.Budget, tokens int64, usd float64) (agent.Budget, error) {
	b := server
	if tokens > 0 {
		if server.MaxTokens > 0 && tokens > server.MaxTokens {
			return b, fmt.Errorf("max_tokens %d is above this server's cap of %d: a call can only lower it", tokens, server.MaxTokens)
		}
		b.MaxTokens = tokens
	}
	if usd > 0 {
		if server.MaxCostUSD > 0 && usd > server.MaxCostUSD {
			return b, fmt.Errorf("max_cost_usd %g is above this server's cap of %g: a call can only lower it", usd, server.MaxCostUSD)
		}
		b.MaxCostUSD = usd
	}
	return b, nil
}

type kbSearchArgs struct {
	Query    string   `json:"query" jsonschema:"the words to look for"`
	Limit    int      `json:"limit,omitempty" jsonschema:"most pages to list, 1 to 100 (default 10)"`
	Domains  []string `json:"domains,omitempty" jsonschema:"only pages of these sites"`
	Cited    bool     `json:"cited,omitempty" jsonschema:"only pages their run's report cites"`
	FullText bool     `json:"full_text,omitempty" jsonschema:"only pages read in full, not known from a search snippet"`
	Since    string   `json:"since,omitempty" jsonschema:"only runs made at or after: YYYY-MM-DD, an RFC 3339 time, or an age such as 24h or 7d"`
	Until    string   `json:"until,omitempty" jsonschema:"only runs made at or before, in the same forms; a date includes that whole day"`
}

// filter is the search's filter, as kbFilter reads it from the flags.
func (in kbSearchArgs) filter(now time.Time) (kb.Filter, error) {
	f := kb.Filter{Cited: in.Cited, FullText: in.FullText}
	var err error
	if f.Domains, err = agent.ParseDomains(in.Domains); err != nil {
		return f, err
	}
	if in.Domains != nil && len(f.Domains) == 0 {
		return f, errors.New("domains names no site")
	}
	if f.Since, err = mcpTime("since", in.Since, now, false); err != nil {
		return f, err
	}
	if f.Until, err = mcpTime("until", in.Until, now, true); err != nil {
		return f, err
	}
	if !f.Since.IsZero() && !f.Until.IsZero() && f.Since.After(f.Until) {
		return f, fmt.Errorf("since %s is after until %s", in.Since, in.Until)
	}
	return f, nil
}

func mcpTime(name, given string, now time.Time, endOfDay bool) (time.Time, error) {
	if given == "" {
		return time.Time{}, nil
	}
	at, err := period.Parse(given, now, endOfDay)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid %s %q (want %s)", name, given, period.Forms)
	}
	return at, nil
}

func (s *mcpServer) kbSearch(ctx context.Context, _ *mcp.CallToolRequest, in kbSearchArgs) (*mcp.CallToolResult, any, error) {
	if in.Limit == 0 {
		in.Limit = kbDefaultLimit
	}
	if in.Limit < 1 || in.Limit > kbMaxLimit {
		return nil, nil, fmt.Errorf("limit must be between 1 and %d", kbMaxLimit)
	}
	f, err := in.filter(time.Now())
	if err != nil {
		return nil, nil, err
	}
	res, err := s.kb.SearchFiltered(ctx, in.Query, in.Limit, f)
	if res == nil {
		return nil, nil, err
	}
	return kbAnswer(res, &res.Error, err)
}

type kbShowArgs struct {
	ID string `json:"id" jsonschema:"the capture's id, whole or short, as kb_search gives it"`
}

func (s *mcpServer) kbShow(ctx context.Context, _ *mcp.CallToolRequest, in kbShowArgs) (*mcp.CallToolResult, any, error) {
	res, err := s.kb.Show(ctx, in.ID)
	if res == nil {
		return nil, nil, err
	}
	return kbAnswer(res, &res.Error, err)
}

// kbAnswer is what the CLI prints with --json (kbOutput): the envelope, with
// the knowledge base's own failure in its error field.
func kbAnswer(res any, field **kb.Error, err error) (*mcp.CallToolResult, any, error) {
	var kerr *kb.Error
	if err != nil && !errors.As(err, &kerr) {
		return nil, nil, err
	}
	*field = kerr
	return &mcp.CallToolResult{IsError: kerr != nil}, res, nil
}
