package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// ReaderLiteParse names a PDF's text read by LiteParse's lit command. It is
// not versioned like the built-in reader: its output is another program's,
// which changes with whatever version of it is installed, so its readings are
// never compared.
const ReaderLiteParse = "liteparse"

// LiteParse defaults, for a setting left at zero.
const (
	DefaultLiteParseMaxPages = 50
	DefaultLiteParseTimeout  = 60 * time.Second
)

// docLimit caps a PDF's download. PDFs run much larger than the HTML of a
// page (2 MiB), and a spec or paper of a few MiB is common.
const docLimit = 20 << 20

// litOutputLimit caps what lit may print. The text is cut to
// hostedContentLimit afterwards; this only keeps a runaway parse from
// filling memory first.
const litOutputLimit = 8 << 20

// LiteParse runs LiteParse's lit command on a PDF the built-in reader
// downloaded. lit only ever reads the bytes it is handed on stdin: the
// download, with its address checks and domain scope, stays in DirectClient.
type LiteParse struct {
	// Path is the lit command: a name looked up on PATH, or a path.
	Path     string
	MaxPages int
	Timeout  time.Duration
	// Env is the environment lit runs in and is looked up by; nil for this
	// process's.
	Env []string
}

// NewLiteParse is the parser o asks for, or nil when it names no lit
// command, which leaves the built-in reader as it was.
func NewLiteParse(o Options) *LiteParse {
	path := strings.TrimSpace(o.LiteParsePath)
	if path == "" {
		return nil
	}
	p := &LiteParse{Path: path, MaxPages: o.LiteParseMaxPages, Timeout: o.LiteParseTimeout, Env: o.Env.Vars()}
	if p.MaxPages <= 0 {
		p.MaxPages = DefaultLiteParseMaxPages
	}
	if p.Timeout <= 0 {
		p.Timeout = DefaultLiteParseTimeout
	}
	return p
}

// Parse returns pdf's text as Markdown. OCR is off: a scanned PDF would
// otherwise hold a page's read for minutes, and its text comes out empty,
// which the caller treats as no text. Images are off too: lit's default
// writes a line such as "![](img_p1_2.png)" for each picture, naming a file
// that does not exist, and on a slide deck those lines used up the page limit
// and took the place of the text under a heading.
func (p *LiteParse) Parse(parent context.Context, pdf []byte) (string, error) {
	ctx, cancel := context.WithTimeout(parent, p.Timeout)
	defer cancel()
	bin, err := LookPathIn(p.Path, p.Env)
	if err != nil {
		if perr := parent.Err(); perr != nil {
			return "", perr
		}
		return "", &litStartError{err}
	}
	cmd := exec.CommandContext(ctx, bin, "parse", "-", "--format", "markdown", "--no-ocr",
		"--image-mode", "off", "--max-pages", strconv.Itoa(p.MaxPages))
	cmd.Env = p.Env
	cmd.Stdin = bytes.NewReader(pdf)
	out, stderr := &cappedBuffer{limit: litOutputLimit}, &cappedBuffer{limit: 4 << 10}
	cmd.Stdout, cmd.Stderr = out, stderr
	started, err := runTree(cmd)
	// The caller's stop is returned as it is: a search waiting on this
	// read (scrapeShared) retries a read its leader's cancel or deadline
	// ended, and the killed process's exit error or the timeout message
	// read as the PDF's failure, so it kept the snippet with time left.
	if perr := parent.Err(); perr != nil {
		return "", perr
	}
	// lit's own time running out is the PDF's failure, not a stop: it
	// would take as long again.
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "", fmt.Errorf("liteparse: gave up after %s", p.Timeout)
	}
	if err != nil && !started {
		return "", &litStartError{err}
	}
	if neverRan(err) {
		return "", &litStartError{fmt.Errorf("%w%s", err, firstLine(stderr.String()))}
	}
	if err != nil {
		return "", fmt.Errorf("liteparse: %w%s", err, litMessage(stderr.String()))
	}
	if out.over {
		return "", errors.New("liteparse: output exceeds its limit")
	}
	return out.String(), nil
}

// litStartError is a lit that never ran, so its failure says nothing of the
// PDF: another reader may still read it.
type litStartError struct{ reason error }

func (e *litStartError) Error() string { return "liteparse: " + e.reason.Error() }
func (e *litStartError) Unwrap() error { return e.reason }

// neverRan reports the exit codes a Unix shell or env gives for a command it
// could not run (126) or find (127). npm's lit is a "#!/usr/bin/env node"
// script: with its Node gone the script itself is found and started, and only
// the code says that lit was not. Windows gives these codes no such meaning.
func neverRan(err error) bool {
	var exit *exec.ExitError
	if runtime.GOOS == "windows" || !errors.As(err, &exit) {
		return false
	}
	return exit.ExitCode() == 126 || exit.ExitCode() == 127
}

// firstLine is ": " and the first line of stderr, which names the program
// that was missing, or "" when there is none. It is shown in the run's log,
// so control characters are left out and its length is held.
func firstLine(stderr string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(stderr), "\n")
	line = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, line)
	if line == "" {
		return ""
	}
	return ": " + truncateUTF8Bare(line, 200)
}

// Version runs lit --version, for drsh doctor.
func (p *LiteParse) Version(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	bin, err := LookPathIn(p.Path, p.Env)
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, bin, "--version")
	cmd.Env = p.Env
	out := &cappedBuffer{limit: 4 << 10}
	cmd.Stdout = out
	if _, err := runTree(cmd); err != nil {
		return "", err
	}
	// A command that exits 0 and says nothing is not lit: doctor would
	// report "liteparse  reads PDFs" for any program that happened to run.
	v := strings.TrimSpace(out.String())
	if v == "" {
		return "", errors.New("printed no version: is this LiteParse's lit?")
	}
	return v, nil
}

// runTree runs cmd as the root of a process tree its cancel ends whole
// (see procTree): lit may be a wrapper, as npm's lit.cmd on Windows is,
// whose parser is its child, and killing the wrapper alone left the parser
// running after the timeout. The wait delay still bounds Wait should a
// process the kill missed hold the pipes open. started is false when the
// command never ran.
func runTree(cmd *exec.Cmd) (started bool, err error) {
	tree := prepareTree(cmd)
	defer tree.release()
	cmd.Cancel = func() error { return tree.kill(cmd.Process) }
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		return false, err
	}
	if err := tree.started(cmd.Process); err != nil {
		_ = tree.kill(cmd.Process)
		_ = cmd.Wait()
		return false, err
	}
	return true, cmd.Wait()
}

// killProcess kills p, which having already exited is no error.
func killProcess(p *os.Process) error {
	if err := p.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	return nil
}

// litMessage is lit's own error line, which says what was wrong with the
// file ("invalid PDF format"); its timing lines are left out.
func litMessage(stderr string) string {
	for _, line := range strings.Split(stderr, "\n") {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "Error:") {
			return ": " + line
		}
	}
	return ""
}

// cappedBuffer keeps the first limit bytes written to it and notes that
// there were more, without failing the write: failing it would make lit die
// of a broken pipe and hide that the output was simply too long. The buffer
// is a field, not embedded: an embedded bytes.Buffer's ReadFrom would let
// exec's copy skip Write and the cap with it.
type cappedBuffer struct {
	buf   bytes.Buffer
	limit int
	over  bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if room := b.limit - b.buf.Len(); room < len(p) {
		b.over = true
		b.buf.Write(p[:max(room, 0)])
		return len(p), nil
	}
	return b.buf.Write(p)
}

func (b *cappedBuffer) String() string { return b.buf.String() }

// isPDF reports a response that is a PDF: served as one, or served as
// generic bytes that begin as one. Any other binary is never handed to lit.
// The media type is parsed and matched whole: a substring match let
// "application/pdfx", or a PNG whose parameters named application/pdf,
// through.
func isPDF(kind string, head []byte) bool {
	media, _, err := mime.ParseMediaType(kind)
	if err != nil {
		return false
	}
	switch media {
	case "application/pdf":
		return true
	case "application/octet-stream":
		return bytes.HasPrefix(head, []byte("%PDF-"))
	}
	return false
}

// routeDocument sends a response that is not HTML or text to lit, and
// returns the media type of one that is. The type is parsed before the
// branch: matching "text/plain" as a substring sent a PDF whose type named
// text in a parameter (`application/pdf; name="text/plain.pdf"`) down the
// text path as raw bytes. Without Docs the reader matches as it always has.
func (c *DirectClient) routeDocument(ctx context.Context, target string, resp *http.Response, kind string) (string, *ScrapedContent, error) {
	media, _, _ := mime.ParseMediaType(kind)
	if media == "text/html" || media == "text/plain" {
		return media, nil, nil
	}
	page, err := c.readPDF(ctx, target, resp.Body, kind)
	if err != nil {
		return kind, nil, err
	}
	page.FinalURL = resp.Request.URL.String()
	return kind, page, nil
}

// readPDF reads a PDF response's body under docLimit and hands it to LiteParse
// when configured, or to the built-in pure-Go parser otherwise (see parsePDF).
func (c *DirectClient) readPDF(ctx context.Context, target string, resp io.Reader, kind string) (*ScrapedContent, error) {
	if media, _, _ := mime.ParseMediaType(kind); media != "application/pdf" && media != "application/octet-stream" {
		return nil, fmt.Errorf("%w: direct extraction does not support %q", errUnsupportedContentType, kind)
	}
	body, err := io.ReadAll(io.LimitReader(resp, docLimit+1))
	if err != nil {
		return nil, err
	}
	if len(body) > docLimit {
		return nil, fmt.Errorf("document exceeds extraction limit")
	}
	if !isPDF(kind, body) {
		return nil, fmt.Errorf("%w: direct extraction does not support %q", errUnsupportedContentType, kind)
	}
	title, text, reader, err := c.parsePDF(ctx, body)
	if errors.Is(err, errEmptyScrape) {
		return nil, errEmptyPDF
	}
	if err != nil {
		return nil, err
	}
	text = cleanPageText(text)
	if strings.TrimSpace(text) == "" {
		return nil, errEmptyPDF
	}
	if reader == ReaderLiteParse {
		title = litTitle(text)
	}
	return &ScrapedContent{URL: target, Title: title, Content: truncateUTF8Bare(text, hostedContentLimit), Reader: reader}, nil
}

// parsePDF reads body with lit when it is set. A lit that did not start leaves
// the PDF to the built-in parser: with the setting removed that one would have
// read it, so a lit lost with its Node version was worse than none. One that
// ran and failed, or timed out, is the PDF's failure and is returned.
func (c *DirectClient) parsePDF(ctx context.Context, body []byte) (title, text, reader string, err error) {
	if c.Docs != nil {
		text, err = c.Docs.Parse(ctx, body)
		if err == nil {
			return "", text, ReaderLiteParse, nil
		}
		var down *litStartError
		if c.BuiltinPDF == nil || !errors.As(err, &down) {
			return "", "", "", err
		}
		reportLitSkipped(ctx, err)
		reportLitDown(ctx, down)
	}
	title, text, err = c.BuiltinPDF.Parse(ctx, body)
	if err != nil {
		return "", "", "", err
	}
	return title, text, ReaderDirectPDF, nil
}

// litTitle is the document's first heading, which lit writes as a Markdown
// heading: a PDF has no title the response gives.
func litTitle(text string) string {
	for _, line := range strings.SplitN(text, "\n", 20) {
		if t := strings.TrimSpace(strings.TrimLeft(line, "#")); strings.HasPrefix(line, "#") && t != "" {
			return t
		}
	}
	return ""
}
