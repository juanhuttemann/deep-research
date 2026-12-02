package agent

import (
	"encoding/json"
	"regexp"
	"strings"
)

// repairVerdictSeparator recovers broken verdict separators inside the
// top-level verdicts array, including fenced replies, prose before the JSON,
// and multiple broken separators in one reply. Trailing prose after the root
// object is intentionally not stripped so ambiguous tails stay rejected.
func repairVerdictSeparator(raw string) (map[string]any, int) {
	candidate := extractLeadingJSON(raw)
	if candidate == "" {
		return nil, 0
	}
	cur := candidate
	repairs := 0
	for range 20 {
		next, ok := repairOneSeparator(cur)
		if !ok {
			break
		}
		cur = next
		repairs++
		var result map[string]any
		if json.Unmarshal([]byte(cur), &result) == nil {
			return result, repairs
		}
	}
	return nil, 0
}

func extractLeadingJSON(raw string) string {
	s := stripCodeFence(strings.TrimSpace(raw))
	i := strings.Index(s, "{")
	if i < 0 {
		return ""
	}
	return s[i:]
}

var brokenVerdictSeparator = regexp.MustCompile(`^(\s*)\](\s*,\s*)\[(\s*"(?:id|evidence|status|reason)"\s*:)`)

func repairOneSeparator(raw string) (string, bool) {
	decoder := json.NewDecoder(strings.NewReader(raw))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return "", false
	}
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return "", false
		}
		if key == "verdicts" {
			return repairBetweenVerdicts(decoder, raw)
		}
		var skip json.RawMessage
		if decoder.Decode(&skip) != nil {
			return "", false
		}
	}
	return "", false
}

func repairBetweenVerdicts(decoder *json.Decoder, raw string) (string, bool) {
	if token, err := decoder.Token(); err != nil || token != json.Delim('[') {
		return "", false
	}
	for decoder.More() {
		var item map[string]any
		if decoder.Decode(&item) != nil || scalar(item["id"]) == "" {
			return "", false
		}
		offset := decoder.InputOffset()
		tail := raw[offset:]
		end := brokenVerdictSeparator.FindStringIndex(tail)
		if end == nil {
			continue
		}
		separator := brokenVerdictSeparator.ReplaceAllString(tail[:end[1]], "${1}${2}{${3}")
		return raw[:offset] + separator + tail[end[1]:], true
	}
	return "", false
}

var validSalvageStatuses = map[string]bool{
	"supported":    true,
	"partial":      true,
	"contradicted": true,
	"disputed":     true,
	"insufficient": true,
}

// salvageVerdicts extracts syntactically complete verdict objects from a
// damaged fact-check reply when full JSON decoding and separator repair fail.
// Only intact objects with a non-empty id and valid status are salvaged.
func salvageVerdicts(raw string) []Verdict {
	s := stripCodeFence(strings.TrimSpace(raw))
	idx := strings.Index(s, `"verdicts"`)
	if idx < 0 {
		return nil
	}
	tail := s[idx:]
	var out []Verdict
	seen := map[string]bool{}
	for pos := 0; pos < len(tail); pos++ {
		if tail[pos] != '{' {
			continue
		}
		vd, advance, ok := decodeSalvageVerdict(tail[pos:], seen)
		if !ok {
			continue
		}
		seen[vd.ID] = true
		out = append(out, vd)
		pos += advance - 1
	}
	return out
}

func decodeSalvageVerdict(s string, seen map[string]bool) (Verdict, int, bool) {
	dec := json.NewDecoder(strings.NewReader(s))
	var m map[string]any
	if dec.Decode(&m) != nil {
		return Verdict{}, 0, false
	}
	id := scalar(m["id"])
	st := strings.ToLower(scalar(m["status"]))
	if id == "" || !validSalvageStatuses[st] || seen[id] {
		return Verdict{}, 0, false
	}
	vs := parseVerdicts([]any{m})
	if len(vs) != 1 {
		return Verdict{}, 0, false
	}
	return vs[0], int(dec.InputOffset()), true
}
