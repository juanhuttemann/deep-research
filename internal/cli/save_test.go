package cli

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/juanhuttemann/deep-research/internal/ui"
)

// saveMeta writes a run's .json under its question's stem, for tests that
// need a saved run.
func saveMeta(m ui.Meta, dir string) (string, error) {
	data, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, ui.Stem(m.Question)+".json")
	return path, os.WriteFile(path, data, 0o644)
}
