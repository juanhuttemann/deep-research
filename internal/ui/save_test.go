package ui

import (
	"encoding/json"
	"path/filepath"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// saveMeta, saveMarkdown and savePDF write one file of a run under its
// question's slug, over whatever is there: fixtures for tests that need a
// run on disk, where a run's own save never writes over another
// (claimStem).
func saveMeta(m Meta, dir string) (string, error) {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, slug(m.Question)+".json")
	return path, writeAtomic(path, data)
}

func saveMarkdown(res *agent.ResearchResult, dir string) (string, error) {
	path := filepath.Join(dir, slug(res.Question)+".md")
	return path, writeAtomic(path, []byte(MarkdownReport(res)))
}

func savePDF(res *agent.ResearchResult, dir string) (string, error) {
	path := filepath.Join(dir, slug(res.Question)+".pdf")
	_, sub := ReportTitle(res.Title, res.Question)
	return path, writeAtomic(path, buildReportPDF(MarkdownReport(res), sub, drawnCharts(res.Analysis)))
}
