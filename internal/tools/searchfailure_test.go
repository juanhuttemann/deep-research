package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"
)

// everySay is all a run asks of a search's error.
func everySay(err error) map[string]any {
	out := map[string]any{
		"message": err.Error(), "status": SearchStatus(err), "resting": SearchResting(err), "public": PublicSearchRefused(err),
		"stopped": SettingStopped(err), "note": SettingStopNote(err), "setting": SettingFailure(err),
		"unreachable": UnreachableService(err), "fix": EngineFix(err),
	}
	for i, e := range EngineFailures(err) {
		out[fmt.Sprint("engine ", i, " ", e.Engine)] = everySay(e.Err)
	}
	return out
}

// A replay served a refused search as a plain failure, and went on with
// queries the recorded run had stopped short of.
func TestARecordedFailureSaysWhatTheLiveOneDid(t *testing.T) {
	public := &poolError{total: 1, public: true, errs: []error{&httpError{Code: 429}}}
	down := &unreachableError{service: "Exa", url: "https://exa.example", reason: "refused", err: errors.New("refused")}
	for name, err := range map[string]error{
		"limiter":          &httpError{Code: 429},
		"key refused":      &httpError{Code: 401, Keyed: true},
		"paused":           &pausedError{left: time.Minute, public: true},
		"public pool":      public,
		"resting pool":     &poolError{total: 1, skipped: 1, public: true, errs: []error{&httpError{Code: 429}}},
		"unreachable":      down,
		"wrong address":    errNotSearXNG,
		"setting":          &settingError{err: &httpError{Code: 401, Keyed: true}, unasked: "exa"},
		"several engines":  &chainError{failures: []EngineFailure{{Engine: "searxng", Err: public}, {Engine: "exa", Err: down}}},
		"engines all rest": &chainError{failures: []EngineFailure{{Engine: "searxng", Err: public, resting: true}, {Engine: "exa", Err: down, resting: true}}},
		"anything else":    errors.New("bad answer"),
	} {
		t.Run(name, func(t *testing.T) {
			err := fmt.Errorf("search: %w", err)
			b, jerr := json.Marshal(DescribeFailure(err))
			if jerr != nil {
				t.Fatal(jerr)
			}
			var f SearchFailure
			if jerr := json.Unmarshal(b, &f); jerr != nil {
				t.Fatal(jerr)
			}
			if got, want := everySay(f.Err()), everySay(err); !reflect.DeepEqual(got, want) {
				t.Errorf("recorded: %v\nlive:     %v", got, want)
			}
			// A replay with --trace records it once more.
			if again := DescribeFailure(f.Err()); !reflect.DeepEqual(again, &f) {
				t.Errorf("recorded again: %+v, want %+v", again, f)
			}
		})
	}
	if DescribeFailure(nil) != nil || (*SearchFailure)(nil).Err() != nil {
		t.Error("no failure was described as one")
	}
}
