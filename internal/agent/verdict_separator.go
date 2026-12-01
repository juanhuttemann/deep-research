package agent

import (
	"encoding/json"
	"regexp"
	"strings"
)

// Recover only at a boundary inside the top-level verdicts array. A quote,
// a nested example or another top-level field can contain the same characters.
func repairVerdictSeparator(raw string) map[string]any {
	decoder := json.NewDecoder(strings.NewReader(raw))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil
	}
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return nil
		}
		if key == "verdicts" {
			return repairBetweenVerdicts(decoder, raw)
		}
		var skip json.RawMessage
		if decoder.Decode(&skip) != nil {
			return nil
		}
	}
	return nil
}

var brokenVerdictSeparator = regexp.MustCompile(`^(\s*)\](\s*,\s*)\[(\s*"id"\s*:)`)

func repairBetweenVerdicts(decoder *json.Decoder, raw string) map[string]any {
	if token, err := decoder.Token(); err != nil || token != json.Delim('[') {
		return nil
	}
	for decoder.More() {
		var item struct{ ID string }
		if decoder.Decode(&item) != nil || item.ID == "" {
			return nil
		}
		offset := decoder.InputOffset()
		tail := raw[offset:]
		end := brokenVerdictSeparator.FindStringIndex(tail)
		if end == nil {
			continue
		}
		// Replace only the two delimiters. Accept the result only if the
		// entire reply now decodes without any additional repair.
		separator := brokenVerdictSeparator.ReplaceAllString(tail[:end[1]], "${1}${2}{${3}")
		fixed := raw[:offset] + separator + tail[end[1]:]
		var result map[string]any
		if json.Unmarshal([]byte(fixed), &result) != nil {
			return nil
		}
		return result
	}
	return nil
}
