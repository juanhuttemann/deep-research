package cli

import (
	"bytes"
	"compress/gzip"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/juanhuttemann/deep-research/internal/ui"
	"github.com/juanhuttemann/deep-research/internal/web"
)

//go:embed demo.json.gz
var demoReportGZ []byte

const demoRunName = "mixture-of-experts"

// demoCmd is drsh demo: an offline trial of drsh's report, audit and browser
// view using a bundled sample run, with no configuration, API key or network.
func demoCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "demo",
		Short: "inspect a bundled sample report offline, without a key or network",
		Long: "Prints a bundled sample report (Mixture-of-Experts inference cost and quantization) from the\n" +
			"binary itself, with no configuration, API key or network. Pass --audit to inspect its fact-check\n" +
			"claim by claim, or --serve to open it in the browser. Full page texts are omitted from the\n" +
			"bundled sample.",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE:         runDemo,
	}
	cmd.Flags().Bool("audit", false, "show the sample run's fact-check audit instead of the report")
	cmd.Flags().Bool("serve", false, "open the sample run in the browser, offline")
	cmd.Flags().String("claims", ui.AuditClaims[0], "claims to list with --audit: "+strings.Join(ui.AuditClaims, " | "))
	cmd.Flags().String("sources", ui.AuditSources[0], "sources to list with --audit: "+strings.Join(ui.AuditSources, " | ")+" (not read in full)")
	cmd.Flags().String("addr", "127.0.0.1:7777", "address to listen on with --serve")
	cmd.Flags().Bool("no-open", false, "do not open the page in the default browser with --serve")
	cmd.Flags().Bool("no-color", false, "print plain Markdown or disable ANSI colour")
	cmd.MarkFlagsMutuallyExclusive("audit", "serve")
	return cmd
}

func runDemo(cmd *cobra.Command, _ []string) error {
	audit, _ := cmd.Flags().GetBool("audit")
	serve, _ := cmd.Flags().GetBool("serve")
	if err := checkDemoFlags(cmd, audit, serve); err != nil {
		return err
	}
	raw, err := demoBytes()
	if err != nil {
		return err
	}
	if serve {
		return serveDemo(cmd, raw)
	}
	m, err := ui.DecodeMeta(raw, "demo")
	if err != nil {
		return err
	}
	noColor, _ := cmd.Flags().GetBool("no-color")
	if audit {
		return auditDemo(cmd, m, noColor)
	}
	return viewDemo(cmd, m, noColor)
}

func checkDemoFlags(cmd *cobra.Command, audit, serve bool) error {
	if !audit && (cmd.Flags().Changed("claims") || cmd.Flags().Changed("sources")) {
		return errors.New("--claims and --sources apply only with --audit")
	}
	if !serve && (cmd.Flags().Changed("addr") || cmd.Flags().Changed("no-open")) {
		return errors.New("--addr and --no-open apply only with --serve")
	}
	return nil
}

func demoBytes() ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(demoReportGZ))
	if err != nil {
		return nil, fmt.Errorf("read bundled sample: %w", err)
	}
	defer func() { _ = zr.Close() }()
	data, err := io.ReadAll(zr)
	if err != nil {
		return nil, fmt.Errorf("read bundled sample: %w", err)
	}
	return data, nil
}

func viewDemo(cmd *cobra.Command, m *ui.Meta, noColor bool) error {
	out := cmd.OutOrStdout()
	if _, err := fmt.Fprintln(out, ui.FormatMarkdown(out, strings.TrimSpace(savedReport("", m, nil)), noColor)); err != nil {
		return fmt.Errorf("the report could not be written: %w", err)
	}
	if isTerminal(out) {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "\nOffline sample (no API key used). Try: drsh demo --audit  or  drsh demo --serve")
	}
	return nil
}

func auditDemo(cmd *cobra.Command, m *ui.Meta, noColor bool) error {
	claims, err := choiceFlag(cmd, "claims", ui.AuditClaims)
	if err != nil {
		return err
	}
	sources, err := choiceFlag(cmd, "sources", ui.AuditSources)
	if err != nil {
		return err
	}
	printAudit(cmd.OutOrStdout(), m, ui.AuditOptions{Claims: claims, Sources: sources}, noColor)
	return nil
}

func serveDemo(cmd *cobra.Command, raw []byte) error {
	dir, err := os.MkdirTemp("", "drsh-demo-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	runDir := filepath.Join(dir, demoRunName)
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(runDir, demoRunName+".json"), raw, 0o600); err != nil {
		return err
	}
	addr, _ := cmd.Flags().GetString("addr")
	noOpen, _ := cmd.Flags().GetBool("no-open")
	noColor, _ := cmd.Flags().GetBool("no-color")
	log := cmd.ErrOrStderr()
	page := "/?run=" + demoRunName + "%2F" + demoRunName + ".json"
	ready := func(url string) {
		full := url + page
		demoServeBanner(log, full, wantsColor(log, noColor))
		if !noOpen {
			openPage(full, log)
		}
	}
	run := func(_ context.Context, _ web.Request, w io.Writer) {
		ui.JSONL{W: w}.Emit(doneEvent(ui.RunResult{}, errors.New("offline demo: run drsh setup and drsh serve to start live runs")))
	}
	ctx, stop := stopOnSignal(cmd, false)
	defer stop()
	kbBase := webKBBase(dir)
	return web.Serve(ctx, addr, dir, run, web.Hooks{
		RunFilters: web.RunFilters{Modes: depthTiers(), Confidences: listConfidences},
		RunID:      webRunID,
		KBSearch:   webKBSearch(kbBase),
		KBShow:     webKBShow(kbBase),
		KBCheck:    webKBCheck(kbBase),
		KBCapture:  webKBCapture(kbBase),
		Open:       func(url string) (bool, error) { return openBrowser(url) },
	}, ready)
}

func demoServeBanner(w io.Writer, url string, color bool) {
	paint := func(code, text string) string {
		if !color {
			return text
		}
		return code + text + "\x1b[0m"
	}
	link := url
	if color {
		link = "\x1b]8;;" + url + "\x1b\\" + url + "\x1b]8;;\x1b\\"
	}
	_, _ = fmt.Fprintf(w, "\n  %s\n\n", paint("\x1b[1;36m", "deep-research")+paint("\x1b[2m", " · demo"))
	_, _ = fmt.Fprintf(w, "  %s %s\n\n", paint("\x1b[32m", "➜"), paint("\x1b[1m", link))
	_, _ = fmt.Fprintf(w, "    %s %s\n", paint("\x1b[2m", "mode    "), "offline sample (no API key)")
	_, _ = fmt.Fprintf(w, "\n  %s\n\n", paint("\x1b[2m", "ctrl+c to stop"))
}
