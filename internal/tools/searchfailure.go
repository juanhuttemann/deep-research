package tools

import "errors"

// SearchFailure is a failed search as a trace records it. A run stops a topic,
// skips a round or ends incomplete by the way its searches failed, and the
// message alone says none of that: a replay that read it as any failure went on
// asking where the run had stopped.
type SearchFailure struct {
	Message string `json:"message"`
	// Status is SearchStatus of the failure, and the rest what the functions
	// they are named after say of it.
	Status          string `json:"status"`
	Resting         bool   `json:"resting,omitempty"`
	PublicRefused   bool   `json:"public_refused,omitempty"`
	SettingStopped  bool   `json:"setting_stopped,omitempty"`
	SettingStopNote string `json:"setting_stop_note,omitempty"`
	SettingFailure  bool   `json:"setting_failure,omitempty"`
	Unreachable     string `json:"unreachable,omitempty"`
	Fix             string `json:"fix,omitempty"`
	// Engines are the failures of a search with fallbacks, in order.
	Engines []RecordedEngine `json:"engines,omitempty"`
}

// RecordedEngine is an EngineFailure as a trace records it.
type RecordedEngine struct {
	Engine  string        `json:"engine"`
	Failure SearchFailure `json:"failure"`
}

// DescribeFailure is err, a search's, for a trace; nil for none.
func DescribeFailure(err error) *SearchFailure {
	if err == nil {
		return nil
	}
	f := &SearchFailure{
		Message: err.Error(), Status: SearchStatus(err), Resting: SearchResting(err), PublicRefused: PublicSearchRefused(err),
		SettingStopped: SettingStopped(err), SettingStopNote: SettingStopNote(err), SettingFailure: SettingFailure(err),
		Unreachable: UnreachableService(err), Fix: EngineFix(err),
	}
	for _, e := range EngineFailures(err) {
		if one := DescribeFailure(e.Err); one != nil {
			f.Engines = append(f.Engines, RecordedEngine{Engine: e.Engine, Failure: *one})
		}
	}
	return f
}

// Err is the failure as an error that SearchStatus and the functions beside it
// answer for as they did for the one described; nil for none.
func (f *SearchFailure) Err() error {
	if f == nil {
		return nil
	}
	return &recordedFailure{*f}
}

type recordedFailure struct{ SearchFailure }

func (e *recordedFailure) Error() string { return e.Message }

// recorded is the described failure err is, nil for a live one.
func recorded(err error) *recordedFailure {
	r, _ := errors.AsType[*recordedFailure](err)
	return r
}

func (e *recordedFailure) engines() []EngineFailure {
	var out []EngineFailure
	for _, r := range e.Engines {
		out = append(out, EngineFailure{Engine: r.Engine, Err: r.Failure.Err()})
	}
	return out
}
