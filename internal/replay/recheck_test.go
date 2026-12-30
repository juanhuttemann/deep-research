package replay

import (
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

type recheckingAssistant struct{ agent.Assistant }

func (recheckingAssistant) Rechecks() bool { return true }

// Every real run goes through a wrapper: one that hides the setting would
// turn models.recheck off with nothing said.
func TestWrappersForwardRechecks(t *testing.T) {
	a := recheckingAssistant{}
	for name, w := range map[string]interface{ Rechecks() bool }{
		"recorder": &Recorder{Assistant: a}, "resumer": &Resumer{Assistant: a}, "player": &Player{Assistant: a},
	} {
		if !w.Rechecks() {
			t.Errorf("%s hides Rechecks", name)
		}
	}
	if (&Recorder{}).Rechecks() {
		t.Error("an assistant without it rechecks")
	}
}
