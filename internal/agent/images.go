package agent

import "github.com/juanhuttemann/deep-research/internal/tools"

// ReportImage is a selected illustration. Data is held only until the
// run's artifacts are saved, never serialized into its JSON.
type ReportImage struct {
	tools.CommonsImage
	File          string `json:"file"`
	Hash          string `json:"sha256"`
	Anchor        string `json:"anchor"`
	Caption       string `json:"caption"`
	Alt           string `json:"alt"`
	VerdictReason string `json:"verdict_reason,omitempty"`
	Verdict       string `json:"verdict"`
	Data          []byte `json:"-"`
}

type ImageSelection struct {
	Approved []ReportImage  `json:"approved,omitempty"`
	Rejected map[string]int `json:"rejected,omitempty"`
	Reason   string         `json:"reason,omitempty"`
	// Planned is how many images the report's page target kept room for; 0
	// for a report with no target, or with no image to expect.
	Planned int `json:"planned,omitempty"`
}
