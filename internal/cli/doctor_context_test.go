package cli

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/config"
)

// Doctor compares what LM Studio takes at once with the configured
// concurrency, the default when none is set. A warning still exits zero.
func TestDoctorComparesConcurrencyWithLMStudio(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"test"}]}`)
		case "/api/v1/models":
			fmt.Fprint(w, `{"models":[{"key":"test","loaded_instances":[{"id":"test","config":{"context_length":65536,"parallel":4}}]}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", t.TempDir())
	for concurrency, want := range map[int]string{
		0: "! context  65536 tokens in LM Studio; up to 4 calls at once may share it, and drsh's concurrency is 3\n",
		2: "! context  65536 tokens in LM Studio; up to 4 calls at once may share it, and drsh's concurrency is 2\n",
		1: "✓ context  65536 tokens in LM Studio\n",
	} {
		cmd := doctorOn(t, func() (Deps, error) {
			return Deps{Config: config.Config{Concurrency: concurrency, Config: agent.Config{OpenAIAPIKey: "k", OpenAIModel: "test",
				OpenAIBaseURL: srv.URL + "/v1", SearchEngine: "off", Scraper: "none", ModelCallTimeout: time.Second}}}, nil
		})
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(io.Discard)
		cmd.SetArgs([]string{"doctor"})
		if err := cmd.Execute(); err != nil || !strings.Contains(out.String(), want) {
			t.Errorf("concurrency %d: err = %v, printed:\n%s", concurrency, err, out.String())
		}
	}
}
