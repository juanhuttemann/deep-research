package ui

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/microsoft/agent-framework-go/tool"
	"github.com/microsoft/agent-framework-go/tool/functool"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/tools"
)

// LoadMeta reads a finished run's .json sidecar, the record a follow-up
// question is answered from.
func LoadMeta(path string) (*Meta, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return DecodeMeta(data, path)
}

// ErrNotARun reports that a file is not a finished run's .json sidecar.
var ErrNotARun = errors.New("not a run's .json")

// DecodeMeta reads a run's .json already read, name saying which in an
// error. A caller that must read it within a directory (the page's ask,
// through the reports root) reads it itself.
func DecodeMeta(data []byte, name string) (*Meta, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("%s is %w: %w", name, ErrNotARun, err)
	}
	if raw == nil {
		return nil, fmt.Errorf("%s is %w: not a JSON object", name, ErrNotARun)
	}
	var m Meta
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("%s is %w: %w", name, ErrNotARun, err)
	}
	if err := validateMetaShape(raw, &m); err != nil {
		return nil, fmt.Errorf("%s is %w: %w", name, ErrNotARun, err)
	}
	return &m, nil
}

// validateMetaShape rejects JSON objects (plans, clarifications, arbitrary
// files) that happen to unmarshal into Meta with empty run fields.
func validateMetaShape(raw map[string]json.RawMessage, m *Meta) error {
	if strings.TrimSpace(m.Question) == "" {
		return errors.New("missing question")
	}
	hasTimestamp := rawNonNull(raw, "timestamp")
	hasReport := strings.TrimSpace(m.Report) != ""
	_, hasCitations := raw["citations"]
	if !hasTimestamp && !hasReport && !hasCitations {
		return errors.New("missing timestamp, report, or citations")
	}
	return nil
}

func rawNonNull(raw map[string]json.RawMessage, key string) bool {
	v, ok := raw[key]
	return ok && !isJSONNull(v)
}

// RunOverview is what a follow-up conversation knows of the run before it
// reads a page: the question, the report, every claim with what the
// fact-check made of it, and the sources. It is small; the pages, which are
// not, are read through SourceTools.
//
// The report, claims and open questions are fenced: they are the model's
// prose, but can hold the pages' own words.
func RunOverview(m *Meta) string { return overviewWith(m, "") }

// overviewWith is RunOverview with note, the program's own, said of the report.
func overviewWith(m *Meta, note string) string {
	var sb strings.Builder
	sb.WriteString("Research question: ")
	sb.WriteString(m.Question)
	sb.WriteString(agent.ClarifiedBlock(m.Clarifications))
	sb.WriteString("\n\n")
	if a := m.Analysis; a != nil && a.Interpretation != "" {
		sb.WriteString("How it was read: ")
		sb.WriteString(agent.Untrusted(a.Interpretation))
		sb.WriteString("\n\n")
	}
	sb.WriteString("The report:\n")
	sb.WriteString(note)
	sb.WriteString(agent.Untrusted(m.Report))
	sb.WriteString("\n\n")
	if a := m.Analysis; a != nil && len(a.Claims) > 0 {
		sb.WriteString("Claims, with the fact-check's status (only \"supported\" was established):\n")
		for _, c := range a.Claims {
			fmt.Fprintf(&sb, "  %s [%s] %s\n", c.ID, cmp.Or(c.Status, "unchecked"), agent.Untrusted(fmt.Sprintf("%s %v", c.Text, c.Sources)))
		}
		for _, g := range a.Gaps {
			sb.WriteString("  open question: ")
			sb.WriteString(agent.Untrusted(g))
			sb.WriteString("\n")
		}
		sb.WriteString("\n")
	}
	sb.WriteString("Sources (fetched = page read in full, snippet only = only the search result's snippet was read; for a paper, full text, abstract only or not accessible):\n")
	for i, c := range m.Citations {
		fmt.Fprintf(&sb, "  %d. %s %s\n", i+1, agent.Untrusted(fmt.Sprintf("%s (%s)", c.Title, c.URL)), cmp.Or(coverageWords(coverageOf(c.Paper)), pageWords(c.Status)))
	}
	return sb.String()
}

// pageWords is a source's status in the words the page marks it with: told
// "degraded", the model answered with a word the reader could find nowhere
// on the page.
func pageWords(status string) string {
	if status == "ok" {
		return "fetched"
	}
	return sourceNote(cmp.Or(status, "unverified"))
}

// readLimit is how much of one page read_source returns: several times a
// run prompt's excerpt, since a follow-up reads few pages and wants the
// passage in its context.
const readLimit = 8000

// SourceTools are the tools a follow-up conversation reads the run's pages
// with: one page's passages about something, and which pages mention it.
func SourceTools(m *Meta) []tool.Tool {
	type readArgs struct {
		URL   string `json:"url" jsonschema:"the source's URL, as the run lists it"`
		About string `json:"about" jsonschema:"what to look for in the page"`
	}
	read := functool.MustNew(functool.Config{Name: "read_source",
		Description: "Read the passages of one of the run's sources about something."},
		func(ctx context.Context, in readArgs) (string, error) {
			if len(m.Pages) == 0 {
				return noPages, nil
			}
			page, ok := pageFor(m, in.URL)
			if !ok {
				return "Not a page this run read. Its pages: " + agent.UntrustedReply(ctx, strings.Join(slices.Sorted(maps.Keys(m.Pages)), ", ")), nil
			}
			return agent.UntrustedReply(ctx, tools.ExcerptFor(page, []string{in.About}, nil, readLimit)), nil
		})
	type searchArgs struct {
		Query string `json:"query" jsonschema:"words the passage would contain"`
	}
	search := functool.MustNew(functool.Config{Name: "search_sources",
		Description: "Find which of the run's sources mention something, with the passage that does."},
		func(ctx context.Context, in searchArgs) (string, error) { return searchPages(ctx, m, in.Query), nil })
	return []tool.Tool{read, search}
}

// noPages answers a tool on a run that kept no page text: one written
// before the .json stored pages.
const noPages = "This run saved no page text, only its report, claims and source list: answer from those."

// pageFor is the stored text of url, matched as the run matched pages. The
// address as saved comes first: an older run can hold a page's http and
// https texts apart.
func pageFor(m *Meta, url string) (string, bool) {
	if page, ok := m.Pages[url]; ok {
		return page, true
	}
	want := tools.CanonicalURL(url)
	for u, page := range m.Pages {
		if tools.CanonicalURL(u) == want {
			return page, true
		}
	}
	return "", false
}

// searchHits and searchPassage bound search_sources' answer: a pointer to
// the pages worth reading, not the pages themselves.
const (
	searchHits    = 5
	searchPassage = 600
)

// searchPages lists the pages that mention query's words, best first.
func searchPages(ctx context.Context, m *Meta, query string) string {
	if len(m.Pages) == 0 {
		return noPages
	}
	type hit struct {
		url   string
		score float64
	}
	var hits []hit
	score := tools.NewPageScorer(query)
	for u, page := range m.Pages {
		if s := score.Score(page); s > 0 {
			hits = append(hits, hit{u, s})
		}
	}
	if len(hits) == 0 {
		return "No page of this run mentions that."
	}
	slices.SortFunc(hits, func(a, b hit) int { return cmp.Or(cmp.Compare(b.score, a.score), strings.Compare(a.url, b.url)) })
	var sb strings.Builder
	for _, h := range hits[:min(len(hits), searchHits)] {
		sb.WriteString(agent.UntrustedReply(ctx, h.url+"\n"+tools.ExcerptFor(m.Pages[h.url], []string{query}, nil, searchPassage)) + "\n\n")
	}
	return sb.String()
}

// ChatLog is where the questions about the run whose .json is at path are
// kept: beside it, one JSON line per question and its answer, appended, so
// a session can be resumed and the run's own files are never rewritten. The
// terminal session, drsh ask and the serve page all keep them there.
//
// A line with an edit note and no question is what was done to the report
// after the question before it, by a command or a button, which asked the
// model nothing (NoteEditInRoot).
func ChatLog(path string) string { return strings.TrimSuffix(path, ".json") + ".chat.jsonl" }

// chatLine is a line of the chat log. Each question carries when it was
// asked: the past runs are listed by their last question, and the file's own
// time is also moved by an edit's note. A question saved before questions
// carried it has the file's time, which the first edit noted on it writes
// down before moving it.
type chatLine struct {
	agent.Turn
	// Run is the RunID of the run it is about: another can be written over
	// that one, with the log left where it was. Lines saved before lines
	// said have none (ofRun).
	Run   string    `json:"run,omitempty"`
	Asked time.Time `json:"asked,omitzero"`
	// Notes are the IDs of the Notes in Edit.
	Notes []string `json:"notes,omitempty"`
}

// noteLine is a chatLine of an edit's note alone; Asked, when set, is the
// question's before it.
type noteLine struct {
	Edit  string    `json:"edit"`
	Run   string    `json:"run,omitempty"`
	Asked time.Time `json:"asked,omitzero"`
	Notes []string  `json:"notes,omitempty"`
}

// Note is what was done to the report, as noted in the run's chat log. Its ID
// is given when it is first written and kept in the line it is in. A
// conversation that is not sure the log has one, as the reply saying so was
// lost or the log replaced since, gives it again with its next write, and
// only the log then written to decides whether it is missing there.
type Note struct{ ID, Edit string }

// WithBefore is a turn's edit note with what was done before the turn ahead.
func WithBefore(before []string, edit string) string {
	if len(before) == 0 {
		return edit
	}
	return strings.TrimSuffix("before it, "+strings.Join(before, "; ")+"; "+edit, "; ")
}

// AppendTurnInRoot adds t to the chat log of the run named name in root, with
// what was done to the report before it. id is the ID of the note that is t's
// own Edit. ours is the RunID of the run it is about, and fails once another is
// there: nothing is then written.
func AppendTurnInRoot(root *os.Root, name string, ours func() (string, error), t agent.Turn, id string, before ...Note) error {
	// Asked before the log is opened too, or one would be made for the other run.
	if _, err := ours(); err != nil {
		return err
	}
	f, err := openChat(root, name, os.O_RDWR|os.O_APPEND|os.O_CREATE)
	if err != nil {
		return err
	}
	err = turnIn(root, name, f, ours, t, id, before)
	if cerr := f.Close(); cerr != nil {
		return cerr
	}
	return err
}

// turnIn is AppendTurnInRoot in the run's chat log, open as f. What the log
// has of before is looked up here, in the file written and under its lock:
// looked up ahead of the model's answer, it could be in a log replaced since,
// or be written by another server meanwhile. ours is asked once the log is
// open and locked: a run written over this one, with a log of its own, had the
// answer about this one added to that.
func turnIn(root *os.Root, name string, f *os.File, ours func() (string, error), t agent.Turn, id string, before []Note) error {
	unlock, held, err := lockChat(f)
	if err != nil {
		return err
	}
	defer unlock()
	run, err := ours()
	if err != nil {
		return err
	}
	c, err := readTurns(f, run)
	if err != nil {
		return err
	}
	edits, ids, wait := c.toAdd(before, held)
	if t.Edit != "" && id != "" {
		ids = append(ids, id)
	}
	t.Edit = WithBefore(edits, t.Edit)
	if err := addChatLine(root, name, f, chatLine{t, run, time.Now(), ids}); err != nil {
		return err
	}
	return wait
}

// NoteEditInRoot notes what was done to the report, did after before, on the
// last question in the chat log of the run named name in root, whichever
// conversation asked it, and reports whether there was one to note it on.
// ours is as for AppendTurnInRoot.
func NoteEditInRoot(root *os.Root, name string, ours func() (string, error), did Note, before ...Note) (bool, error) {
	f, err := openChat(root, name, os.O_RDWR|os.O_APPEND)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	noted, err := noteIn(root, name, f, ours, did, before)
	if cerr := f.Close(); cerr != nil {
		// Not noted, for all that is known: the caller then keeps the note
		// for the conversation's next turn.
		return false, cerr
	}
	return noted, err
}

// noteIn is NoteEditInRoot in the run's chat log, open as f. The question is
// looked for and the note written in that one file: opened again for the
// write, a log removed meanwhile was made anew, with a note on no question.
func noteIn(root *os.Root, name string, f *os.File, ours func() (string, error), did Note, before []Note) (bool, error) {
	unlock, held, err := lockChat(f)
	if err != nil {
		return false, err
	}
	defer unlock()
	run, err := ours()
	if err != nil {
		return false, err
	}
	c, err := readTurns(f, run)
	if err != nil || len(c.turns) == 0 {
		return false, err
	}
	edits, ids, wait := c.toAdd(before, held)
	if did.ID != "" {
		ids = append(ids, did.ID)
	}
	line := noteLine{Run: run, Edit: strings.Join(append(edits, did.Edit), "; "), Notes: ids}
	if c.asked.IsZero() && !c.shared {
		fi, err := f.Stat()
		if err != nil {
			return false, err
		}
		line.Asked = fi.ModTime()
	}
	if err := addChatLine(root, name, f, line); err != nil {
		return false, err
	}
	return true, wait
}

// chatLockWait is how long a write waits for another's to finish, which takes
// a moment: past it something else holds the file.
const chatLockWait = 5 * time.Second

// NotesWait is the error of a write that was made, but without those of the
// notes it was given that have IDs: the log does not have them either, and
// they are to be given to the next write.
type NotesWait struct{ IDs []string }

func (*NotesWait) Error() string {
	return "this disk has no file locks, so earlier edits are not noted, as they could be noted twice"
}

// lockChat keeps the run's chat log, open as f, from every other writer, in
// this process or another, until unlock. held is false on a disk that has no
// locks, where a conversation is still saved (savedChat.toAdd).
func lockChat(f *os.File) (unlock func(), held bool, err error) {
	for end := time.Now().Add(chatLockWait); ; time.Sleep(5 * time.Millisecond) {
		unlock, err := tryLockChat(f)
		switch {
		case err == nil:
			return unlock, true, nil
		case errors.Is(err, errors.ErrUnsupported):
			return func() {}, false, nil
		case !errors.Is(err, errChatLocked):
			return nil, false, fmt.Errorf("locking %s: %w", filepath.Base(f.Name()), err)
		case time.Now().After(end):
			return nil, false, fmt.Errorf("%s is locked by another program", filepath.Base(f.Name()))
		}
	}
}

// errChatLocked is tryLockChat's when another open of the file has the lock.
var errChatLocked = errors.New("locked")

// tryLockChat locks a chat log without waiting, by the system's own lock. A
// disk without locks gives errors.ErrUnsupported. Tests stand in for one.
var tryLockChat = flockChat

// LastAsked is when the last question in the run's chat log was asked, zero
// for a run never asked about or a log that cannot be read. A question about
// another run, written over this one or the other way round, is not its.
func LastAsked(root *os.Root, name string) time.Time {
	return lastAsked(root, name, func() (io.ReadCloser, error) { return root.Open(name) })
}

// lastAsked is LastAsked of the run whose .json open opens: one listed by its
// path can be a link out of root.
func lastAsked(root *os.Root, name string, open func() (io.ReadCloser, error)) time.Time {
	// Before the read: an edit noted between the two moves the file's time,
	// and the read then finds the question's written down.
	fi, err := root.Lstat(ChatLog(name))
	if err != nil {
		return time.Time{}
	}
	c, err := readChat(root, name, "")
	if err == nil && c.named {
		var run string
		if run, err = runIDOf(open); err == nil {
			c, err = readChat(root, name, run)
		}
	}
	if err != nil || len(c.turns) == 0 {
		return time.Time{}
	}
	if c.asked.IsZero() && !c.shared {
		return fi.ModTime()
	}
	return c.asked
}

// runIDOf is the RunID of the .json open opens. It is decoded whole, pages and
// all, as DecodeMeta does it: read only as far as its parts, a run with one of
// them given again after the pages had two names.
func runIDOf(open func() (io.ReadCloser, error)) (string, error) {
	f, err := open()
	if err != nil {
		return "", err
	}
	data, err := io.ReadAll(f)
	if err := errors.Join(err, f.Close()); err != nil {
		return "", err
	}
	// Of the Meta's fields only those RunID reads, by the same names.
	var m struct {
		Timestamp time.Time `json:"timestamp"`
		Question  string    `json:"question"`
		Report    string    `json:"report"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return "", err
	}
	return RunID(&Meta{Timestamp: m.Timestamp, Question: m.Question, Report: m.Report}), nil
}

// openChat opens the run's chat log, made when flag says to and there is
// none. Only a regular file is opened. root follows a symlink that stays in
// it, and one to another run's log mixed the two conversations, or to a
// run's .json had questions appended to that; a named pipe held up every
// listing of the past runs, which reads each log.
func openChat(root *os.Root, name string, flag int) (*os.File, error) {
	log := ChatLog(name)
	was, err := root.Lstat(log)
	if errors.Is(err, fs.ErrNotExist) && flag&os.O_CREATE != 0 {
		// O_EXCL follows no link put there since.
		f, err := root.OpenFile(log, flag|os.O_EXCL, 0o644)
		if !errors.Is(err, fs.ErrExist) {
			return f, err
		}
		// Another session's first question made it meanwhile.
		return openChat(root, name, flag&^os.O_CREATE)
	}
	if err != nil {
		return nil, err
	}
	if !was.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", log)
	}
	return openSame(root, log, flag&^os.O_CREATE, was)
}

// openSame opens log, which must still be the file was describes: what
// replaced it since could be a link or a pipe.
func openSame(root *os.Root, log string, flag int, was fs.FileInfo) (*os.File, error) {
	in, base, done, err := openRunFolder(root, log)
	if err != nil {
		return nil, err
	}
	defer done()
	f, err := openNoFollow(in, base, flag)
	if err != nil {
		return nil, err
	}
	if is, err := f.Stat(); err != nil || !os.SameFile(was, is) {
		return nil, errors.Join(fmt.Errorf("%s was replaced while it was opened", log), err, f.Close())
	}
	return f, nil
}

// openRunFolder opens the folder of root that file is in, and returns it with
// file's bare name and the func that closes it: openNoFollow takes a bare
// name, and a run saved in a folder of its own has its chat log in it,
// "<stem>/<stem>.chat.jsonl". The folder must be one, not a link to one,
// and the one opened must be the one looked at.
func openRunFolder(root *os.Root, file string) (*os.Root, string, func(), error) {
	dir := filepath.Dir(file)
	if dir == "." {
		return root, file, func() {}, nil
	}
	fi, err := root.Lstat(dir)
	if err != nil {
		return nil, "", nil, err
	}
	if !fi.IsDir() {
		return nil, "", nil, fmt.Errorf("%s is not a folder", dir)
	}
	sub, err := root.OpenRoot(dir)
	if err != nil {
		return nil, "", nil, err
	}
	if st, err := sub.Stat("."); err != nil || !os.SameFile(fi, st) {
		return nil, "", nil, errors.Join(fmt.Errorf("%s was replaced while it was opened", dir), err, sub.Close())
	}
	return sub, filepath.Base(file), func() { _ = sub.Close() }, nil
}

// addChatLine adds v to the run's chat log, open as f, which must still be
// the run's once it is written: a line in a log removed or replaced since it
// was opened is in no conversation, and was said to be saved.
func addChatLine(root *os.Root, name string, f *os.File, v any) error {
	if err := writeChatLine(f, v); err != nil {
		return err
	}
	was, err := f.Stat()
	if err != nil {
		return err
	}
	if is, err := root.Lstat(ChatLog(name)); err != nil || !os.SameFile(was, is) {
		return errors.Join(fmt.Errorf("%s was replaced while it was written", ChatLog(name)), err)
	}
	return nil
}

// writeChatLine adds v to the chat log open as f as a line of JSON.
func writeChatLine(f *os.File, v any) error {
	line, err := json.Marshal(v)
	if err != nil {
		return err
	}
	// A line a crash cut short is ended first, or this turn would be glued
	// to it and lost with it.
	last := make([]byte, 1)
	if fi, err := f.Stat(); err == nil && fi.Size() > 0 {
		if _, err := f.ReadAt(last, fi.Size()-1); err == nil && last[0] != '\n' {
			line = append([]byte{'\n'}, line...)
		}
	}
	_, err = f.Write(append(line, '\n'))
	return err
}

// LoadTurns reads what the chat log beside path has of the run whose RunID is
// run; a run never asked about has none. A line that does not parse, cut short
// by a crash, is skipped.
func LoadTurns(path, run string) ([]agent.Turn, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return LoadTurnsInRoot(root, filepath.Base(path), run)
}

// LoadTurnsInRoot is LoadTurns for the run named name in root.
func LoadTurnsInRoot(root *os.Root, name, run string) ([]agent.Turn, error) {
	c, err := readChat(root, name, run)
	return c.turns, err
}

// savedChat is a chat log's text: its turns, when the last was asked, zero
// when no line says, and the IDs of the notes in it.
type savedChat struct {
	turns []agent.Turn
	asked time.Time
	notes map[string]bool
	// named is set when a line says which run it is about.
	named bool
	// shared is set when the log has another run's lines too, which move the
	// file's time.
	shared bool
}

// toAdd are the notes of before that c does not have, and their IDs. With no
// lock held on the log there are none to add, as another writer could be
// adding them too: wait then names them.
func (c savedChat) toAdd(before []Note, held bool) (edits, ids []string, wait error) {
	for _, n := range before {
		if c.notes[n.ID] {
			continue
		}
		edits = append(edits, n.Edit)
		if n.ID != "" {
			ids = append(ids, n.ID)
		}
	}
	if len(edits) > 0 && !held {
		return nil, nil, &NotesWait{IDs: ids}
	}
	return edits, ids, nil
}

// readChat is the named run's chat log, empty when there is none: the lines
// that are about run, or with "" all of them.
func readChat(root *os.Root, name, run string) (savedChat, error) {
	f, err := openChat(root, name, os.O_RDONLY)
	if errors.Is(err, fs.ErrNotExist) {
		return savedChat{}, nil
	}
	if err != nil {
		return savedChat{}, err
	}
	c, err := readTurns(f, run)
	return c, errors.Join(err, f.Close())
}

// readTurns is readChat of a chat log's text.
func readTurns(r io.Reader, run string) (savedChat, error) {
	c := savedChat{notes: map[string]bool{}}
	data, err := io.ReadAll(r)
	if err != nil {
		return c, err
	}
	var lines []chatLine
	for line := range bytes.Lines(data) {
		var l chatLine
		if json.Unmarshal(line, &l) == nil {
			lines = append(lines, l)
		}
	}
	own := ofRun(lines, run)
	c.shared = len(own) < len(lines)
	c.named = slices.ContainsFunc(lines, func(l chatLine) bool { return l.Run != "" })
	for _, l := range own {
		switch n := len(c.turns); {
		case l.Question != "":
			c.turns, c.asked = append(c.turns, l.Turn), l.Asked
		case l.Edit != "" && n > 0:
			c.turns[n-1].AddEdit(l.Edit)
			if c.asked.IsZero() {
				c.asked = l.Asked
			}
		default:
			continue
		}
		for _, id := range l.Notes {
			c.notes[id] = true
		}
	}
	return c, nil
}

// ofRun are the lines about run, or with "" all of them. One that does not say
// is about the run the line before it is, or, with none before that says, the
// first that does: a log goes on being written for its run. Where no line
// says, all are the run's that is there.
func ofRun(lines []chatLine, run string) []chatLine {
	if run == "" {
		return lines
	}
	about := ""
	if i := slices.IndexFunc(lines, func(l chatLine) bool { return l.Run != "" }); i >= 0 {
		about = lines[i].Run
	}
	var out []chatLine
	for _, l := range lines {
		about = cmp.Or(l.Run, about)
		if about == "" || about == run {
			out = append(out, l)
		}
	}
	return out
}

// Session is a run in the reports directory: a finished one, asked about
// by resuming it, or an interrupted one's checkpoint, resumed by running it.
type Session struct {
	Path        string
	Title       string
	Modified    time.Time
	Interrupted bool
	// Number is the run's among the runs listed of its question: 1 for
	// "<slug>.json", N for a rerun's "<slug>-N.json" (claimStem); 0 when
	// it is the only one, and for a checkpoint.
	Number int
	// Quality is a finished run's confidence and blocked count.
	Quality Quality
}

// slugRun matches a run's .json named by claimStem: the slug, which ends
// in a 32-digit hash, and a rerun's "-N".
var slugRun = regexp.MustCompile(`^(.*-[0-9a-f]{32})(?:-([0-9]+))?\.json$`)

// numberRuns sets each run's Number where its question has more than one
// run listed. Several runs of one question had one title and times a
// minute apart, nothing to tell them by.
func numberRuns(out []Session) {
	bases := map[string]int{}
	parts := make([][]string, len(out))
	for i, s := range out {
		if !s.Interrupted {
			if parts[i] = slugRun.FindStringSubmatch(filepath.Base(s.Path)); parts[i] != nil {
				bases[parts[i][1]]++
			}
		}
	}
	for i, p := range parts {
		if p == nil || bases[p[1]] < 2 {
			continue
		}
		out[i].Number = 1
		if p[2] != "" {
			out[i].Number, _ = strconv.Atoi(p[2])
		}
	}
}

// Sessions lists the runs in dir, the last run or asked about first: those
// in folders of their own ("<stem>/<stem>.json") and those saved straight in
// dir, as runs once were. Traces hold no report, and a replay's runs are
// under dir/replay, not in dir.
// When locked is non-nil, checkpoints for which locked(path) is true (active
// runs in this or another process) are omitted.
func Sessions(dir string, locked func(path string) bool) ([]Session, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	var out []Session
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() {
			name = RunInFolder(root, name)
		}
		if name == "" || !strings.HasSuffix(name, ".json") || strings.HasSuffix(name, ".trace.json") || strings.HasSuffix(name, ReceiptSuffix) {
			continue
		}
		if s, ok := session(root, dir, name, locked); ok {
			out = append(out, s)
		}
	}
	slices.SortFunc(out, func(a, b Session) int { return b.Modified.Compare(a.Modified) })
	numberRuns(out)
	return out, nil
}

// RunInFolder is the name in root of the run saved in its folder dir,
// "<dir>/<dir>.json", or "" when dir holds none: a folder that is a link
// is not followed, and neither is a .json that is not a plain file. A
// checkpoint is never in a folder.
func RunInFolder(root *os.Root, dir string) string {
	if dir == "replay" || strings.HasPrefix(dir, ".") {
		return ""
	}
	if fi, err := root.Lstat(dir); err != nil || !fi.IsDir() {
		return ""
	}
	name := filepath.Join(dir, dir+".json")
	if fi, err := root.Lstat(name); err != nil || !fi.Mode().IsRegular() {
		return ""
	}
	return name
}

// session is the run whose .json is name in root, at dir, and whether it is
// one to list.
func session(root *os.Root, dir, name string, locked func(path string) bool) (Session, bool) {
	path := filepath.Join(dir, name)
	fi, err := root.Lstat(name)
	if err != nil {
		return Session{}, false
	}
	interrupted := strings.HasSuffix(name, ".partial.json")
	if interrupted && (!fi.Mode().IsRegular() || (locked != nil && locked(path))) {
		return Session{}, false
	}
	q, ok := sessionQuestion(path, interrupted)
	if !ok {
		return Session{}, false
	}
	s := Session{Path: path, Modified: fi.ModTime(), Interrupted: interrupted}
	if at := lastAsked(root, name, func() (io.ReadCloser, error) { return root.Open(name) }); at.After(s.Modified) {
		s.Modified = at
	}
	s.Title = OneLine(q)
	if !interrupted {
		s.Quality = qualityOf(path)
	}
	return s, true
}

// maxHeadBytes bounds how much of a .json file discovery reads when checking
// whether it is a finished run or checkpoint: both put their identifying keys
// ahead of megabytes of pages and searches.
const maxHeadBytes = 512 << 10

// sessionQuestion reads the question from a run's .json or checkpoint head,
// rejecting helper files (plans, clarifications, arbitrary or corrupt JSON).
// Keep the schema rules below in sync with internal/web/runschema.go (which
// stays decoupled from ui) and isRunMeta in internal/web/static/js/run.js.
func sessionQuestion(path string, interrupted bool) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer func() { _ = f.Close() }()
	r := bufio.NewReader(io.LimitReader(f, maxHeadBytes))
	if interrupted {
		return CheckpointQuestion(r)
	}
	return finishedRunQuestion(r)
}

type runHeadState struct {
	question     string
	hasTimestamp bool
	hasMarker    bool
}

func finishedRunQuestion(r io.Reader) (string, bool) {
	dec := json.NewDecoder(r)
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return "", false
	}
	var st runHeadState
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return "", false
		}
		key, _ := tok.(string)
		if st.question != "" && st.hasMarker && isTrailingRunKey(key) {
			return st.question, true
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return "", false
		}
		if !st.apply(key, raw) {
			return "", false
		}
		if st.question != "" && st.hasTimestamp {
			return st.question, true
		}
	}
	if _, err := dec.Token(); err != nil {
		return "", false
	}
	return st.question, st.question != "" && st.hasMarker
}

func (st *runHeadState) apply(key string, raw json.RawMessage) bool {
	switch key {
	case "question":
		return st.applyQuestion(raw)
	case "timestamp":
		return st.applyTimestamp(raw)
	case "report":
		return st.applyReport(raw)
	case "citations":
		if !isJSONNullOrArray(raw) {
			return false
		}
		st.hasMarker = true
		return true
	case "depth", "version", "title":
		_, ok := decodeJSONStringOrNull(raw)
		return ok
	}
	return true
}

func (st *runHeadState) applyQuestion(raw json.RawMessage) bool {
	s, ok := decodeJSONString(raw)
	if !ok {
		return false
	}
	st.question = strings.TrimSpace(s)
	return true
}

func (st *runHeadState) applyTimestamp(raw json.RawMessage) bool {
	if isJSONNull(raw) {
		return true
	}
	var ts time.Time
	if json.Unmarshal(raw, &ts) != nil {
		return false
	}
	st.hasTimestamp = true
	st.hasMarker = true
	return true
}

func (st *runHeadState) applyReport(raw json.RawMessage) bool {
	s, ok := decodeJSONStringOrNull(raw)
	if !ok {
		return false
	}
	if strings.TrimSpace(s) != "" {
		st.hasMarker = true
	}
	return true
}

// CheckpointQuestion is the question of the .partial.json r reads, false when
// its head does not match a replay.Trace checkpoint (non-empty question and
// non-empty plan array of objects).
func CheckpointQuestion(r io.Reader) (string, bool) {
	dec := json.NewDecoder(r)
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return "", false
	}
	var question string
	var hasPlan bool
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return "", false
		}
		key, _ := tok.(string)
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return "", false
		}
		if !applyCheckpointField(key, raw, &question, &hasPlan) {
			return "", false
		}
		if question != "" && hasPlan {
			return question, true
		}
	}
	return "", false
}

func applyCheckpointField(key string, raw json.RawMessage, question *string, hasPlan *bool) bool {
	switch key {
	case "question":
		s, ok := decodeJSONString(raw)
		if !ok {
			return false
		}
		*question = strings.TrimSpace(s)
	case "plan":
		if !isNonEmptyObjectArray(raw) {
			return false
		}
		*hasPlan = true
	case "version":
		if isJSONNull(raw) {
			return false
		}
		var n int
		if json.Unmarshal(raw, &n) != nil {
			return false
		}
	}
	return true
}

func isTrailingRunKey(key string) bool {
	return key == "pages" || key == "passages" || key == "sub_agent_notes" || key == "timeline"
}

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func decodeJSONString(raw json.RawMessage) (string, bool) {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 || b[0] != '"' {
		return "", false
	}
	var s string
	if json.Unmarshal(b, &s) != nil {
		return "", false
	}
	return s, true
}

func decodeJSONStringOrNull(raw json.RawMessage) (string, bool) {
	if isJSONNull(raw) {
		return "", true
	}
	return decodeJSONString(raw)
}

func isJSONNullOrArray(raw json.RawMessage) bool {
	b := bytes.TrimSpace(raw)
	return bytes.Equal(b, []byte("null")) || (len(b) > 0 && b[0] == '[')
}

func isNonEmptyObjectArray(raw json.RawMessage) bool {
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) != nil || len(items) == 0 {
		return false
	}
	for _, item := range items {
		b := bytes.TrimSpace(item)
		if len(b) == 0 || b[0] != '{' {
			return false
		}
	}
	return true
}
