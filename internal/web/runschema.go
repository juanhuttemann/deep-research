package web

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// Finished-run and checkpoint schema rules below mirror internal/ui/ask.go
// (sessionQuestion/finishedRunQuestion/CheckpointQuestion) and isRunMeta
// in static/js/run.js; web stays decoupled from ui, so keep all three in sync.
//
// maxHeadBytes bounds how much of a .json file directory listing reads when
// checking whether it is a finished run or checkpoint: both put their
// identifying keys ahead of megabytes of pages and searches.
const maxHeadBytes = 512 << 10

// head is what a listing needs of a run's .json. drsh writes the title and the
// question ahead of the timestamp, where the fast read stops; the full read
// takes them wherever they are.
type head struct {
	title, question, model string
	// Compare needs the exact question and distinguishes a report from a failure notice.
	rawQuestion, failure string
	hasBody              bool
}

type runHeadState struct {
	head
	hasTimestamp bool
	hasMarker    bool
}

// runHead reads a finished run's headline and question from the head of its
// .json and reports whether the file matches a finished run's schema.
// Stopping at timestamp once question is seen avoids reading megabytes of
// findings and timeline during directory listing.
func (s *Server) runHead(name string) (head, bool) {
	f, err := s.reports.Open(name)
	if err != nil {
		return head{}, false
	}
	defer func() { _ = f.Close() }()
	return readRunHead(bufio.NewReader(io.LimitReader(f, maxHeadBytes)), true)
}

// isReplay reports whether the run name, whose .json r reads, is a replay (or
// a reshape of one), which the page does not delete. One saved before its
// .json said either is taken by its directory's name, as serving
// <dir>/replay gives its runs bare names.
func (s *Server) isReplay(name string, r io.Reader) bool {
	if said := readReplay(bufio.NewReader(r)); said != nil {
		return *said
	}
	dir := path.Dir(name)
	if dir == "." && s.reportsDir != "" {
		if abs, err := filepath.Abs(s.reportsDir); err == nil {
			dir = filepath.Base(abs)
		}
	}
	return dir == replayDir
}

// replays is isReplay for a listed run.
func (s *Server) replays(name string) bool {
	f, err := s.reports.Open(name)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	return s.isReplay(name, f)
}

// readReplay is what a run's .json says of being a replay, nil for nothing.
// The evidence and the pages, most of the file, come after it (ui.Meta) and
// are not read.
func readReplay(r io.Reader) *bool {
	dec := json.NewDecoder(r)
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil
	}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil
		}
		var raw json.RawMessage
		switch tok {
		case "topics", "analysis", "fact_check", "citations":
			return nil
		}
		if dec.Decode(&raw) != nil {
			return nil
		}
		if tok == "replay" {
			var said *bool
			_ = json.Unmarshal(raw, &said)
			return said
		}
	}
	return nil
}

// validCheckpoint reports whether name's head matches a resumable checkpoint
// (a JSON object with a non-empty question and a non-empty plan array).
func (s *Server) validCheckpoint(name string) bool {
	f, err := s.reports.Open(name)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	return isCheckpointHead(bufio.NewReader(io.LimitReader(f, maxHeadBytes)))
}

// checkRun verifies that name exists in s.reports as a regular finished-run
// .json file, returning an HTTP status code and message on failure.
func (s *Server) checkRun(name string) (int, string) {
	_, code, msg := s.checkedHead(name)
	return code, msg
}

func (s *Server) checkedHead(name string) (head, int, string) {
	f, err := s.reports.Open(name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return head{}, http.StatusNotFound, err.Error()
		}
		return head{}, http.StatusInternalServerError, err.Error()
	}
	defer func() { _ = f.Close() }()
	if info, err := f.Stat(); err != nil {
		return head{}, http.StatusInternalServerError, err.Error()
	} else if info.IsDir() {
		return head{}, http.StatusBadRequest, fmt.Sprintf("%s is not a finished research run", name)
	}
	h, ok := readRunHead(bufio.NewReader(f), false)
	if !ok {
		return head{}, http.StatusBadRequest, fmt.Sprintf("%s is not a finished research run", name)
	}
	return h, 0, ""
}

// runErrorStatus maps a hook error after checkRun already validated the file.
// web cannot import ui.ErrNotARun, so matching DecodeMeta's wording is a
// defensive fallback when s.Active rejects a file checkRun could not catch.
func runErrorStatus(err error) int {
	if errors.Is(err, fs.ErrNotExist) {
		return http.StatusNotFound
	}
	if strings.Contains(err.Error(), "not a run's .json") {
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}

func readRunHead(r io.Reader, fast bool) (head, bool) {
	dec := json.NewDecoder(r)
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return head{}, false
	}
	var st runHeadState
	for dec.More() {
		done, ok := st.nextField(dec, fast)
		if !ok {
			return head{}, false
		}
		if done {
			return st.head, true
		}
	}
	if !closedObject(dec, !fast) {
		return head{}, false
	}
	return st.head, st.question != "" && st.hasMarker
}

func (st *runHeadState) nextField(dec *json.Decoder, fast bool) (done, ok bool) {
	tok, err := dec.Token()
	if err != nil {
		return false, false
	}
	key, _ := tok.(string)
	if fast && st.question != "" && st.hasMarker && isTrailingRunKey(key) {
		return true, true
	}
	var raw json.RawMessage
	if err := dec.Decode(&raw); err != nil {
		return false, false
	}
	if !st.apply(key, raw) {
		return false, false
	}
	return fast && st.question != "" && st.hasTimestamp, true
}

func closedObject(dec *json.Decoder, checkEOF bool) bool {
	if _, err := dec.Token(); err != nil {
		return false
	}
	if !checkEOF {
		return true
	}
	_, err := dec.Token()
	return err == io.EOF
}

func (st *runHeadState) apply(key string, raw json.RawMessage) bool {
	switch key {
	case "question":
		return st.applyQuestion(raw)
	case "title":
		return st.applyTitle(raw)
	case "model":
		st.model, _ = decodeJSONStringOrNull(raw)
	case "timestamp":
		return st.applyTimestamp(raw)
	case "report":
		return st.applyReport(raw)
	case "error":
		st.failure, _ = decodeJSONStringOrNull(raw)
	case "citations":
		if !isJSONNullOrArray(raw) {
			return false
		}
		st.hasMarker = true
		return true
	case "depth", "version":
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
	st.rawQuestion = s
	st.question = strings.TrimSpace(s)
	return true
}

func (st *runHeadState) applyTitle(raw json.RawMessage) bool {
	s, ok := decodeJSONStringOrNull(raw)
	if !ok {
		return false
	}
	st.title = strings.Join(strings.Fields(s), " ")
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
	st.hasBody = strings.TrimSpace(s) != ""
	if st.hasBody {
		st.hasMarker = true
	}
	return true
}

func isCheckpointHead(r io.Reader) bool {
	dec := json.NewDecoder(r)
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return false
	}
	var question string
	var hasPlan bool
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return false
		}
		key, _ := tok.(string)
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return false
		}
		if !applyCheckpointField(key, raw, &question, &hasPlan) {
			return false
		}
		if question != "" && hasPlan {
			return true
		}
	}
	return false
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

// quality is a finished run's model, confidence and how many of its conclusions
// and recommendations the fact-check blocked, mirroring ui.QualityIn (web
// stays decoupled from ui), with its depth tier, the time it recorded and
// whether it ended with an error, for a filter. blocked is nil without an analysis to count.
type quality struct {
	model      string
	hasModel   bool // the head has the key, whatever its value
	confidence string
	blocked    *int
	depth      string
	incomplete bool
	recorded   time.Time // zero when the file has none
}

// runQuality reads name's quality. It is read only for the runs sent, or for
// all when a filter asks, as it reads past the report, and a value it cannot
// read is left out.
func (s *Server) runQuality(name string) quality {
	f, err := s.reports.Open(name)
	if err != nil {
		return quality{}
	}
	defer func() { _ = f.Close() }()
	q := readQuality(bufio.NewReader(io.LimitReader(f, maxHeadBytes)))
	if !q.hasModel {
		q.model = s.lateModel(name)
	}
	return q
}

// lateModel is the model name's .json records past where readQuality stops,
// as a file another program rewrote can have it. It reads to that key or the
// file's end, so it is only for a run whose head has none: drsh writes the
// model near the top.
func (s *Server) lateModel(name string) string {
	f, err := s.reports.Open(name)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	return readModel(bufio.NewReader(f))
}

func readModel(r io.Reader) string {
	dec := json.NewDecoder(r)
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return ""
	}
	// One buffer for every value passed over: none but the model is decoded.
	var raw json.RawMessage
	for dec.More() {
		key, err := dec.Token()
		if err != nil || dec.Decode(&raw) != nil {
			return ""
		}
		if key == "model" {
			return modelIn(raw)
		}
	}
	return ""
}

func modelIn(raw json.RawMessage) string {
	m, _ := decodeJSONString(raw)
	return strings.TrimSpace(m)
}

func readQuality(r io.Reader) quality {
	var q quality
	dec := json.NewDecoder(r)
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return q
	}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return q
		}
		key, _ := tok.(string)
		if key == "fact_check" || key == "citations" || isTrailingRunKey(key) {
			return q
		}
		var raw json.RawMessage
		if dec.Decode(&raw) != nil {
			return q
		}
		q.apply(key, raw)
	}
	return q
}

func (q *quality) apply(key string, raw json.RawMessage) {
	switch key {
	case "model":
		q.model, q.hasModel = modelIn(raw), true
	case "confidence":
		c, _ := decodeJSONString(raw)
		if c = strings.Join(strings.Fields(c), " "); len([]rune(c)) <= 20 {
			q.confidence = c
		}
	case "depth":
		if d, _ := decodeJSONString(raw); d != "" {
			q.depth = strings.TrimSpace(d)
		}
	case "instant":
		// An instant run that names no tier is of the instant one, as
		// `drsh list` has it. The key comes after depth.
		if q.depth == "" && string(raw) == "true" {
			q.depth = "instant"
		}
	case "timestamp":
		var at time.Time
		if json.Unmarshal(raw, &at) == nil {
			q.recorded = at
		}
	case "error":
		e, _ := decodeJSONString(raw)
		q.incomplete = e != ""
	case "analysis":
		q.blocked = blockedIn(raw)
	}
}

// blockedIn counts the blocked units of a saved analysis, as the run page's
// "Not established" does; nil for one not of the analysis's shape.
func blockedIn(raw json.RawMessage) *int {
	var a *struct {
		Recommendations, Conclusions []struct {
			Blocked string `json:"blocked"`
		}
	}
	if json.Unmarshal(raw, &a) != nil || a == nil {
		return nil
	}
	n := 0
	for _, u := range append(a.Recommendations, a.Conclusions...) {
		if u.Blocked != "" {
			n++
		}
	}
	return &n
}
