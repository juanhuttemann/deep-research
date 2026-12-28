package kb

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
)

// A scoped search uses only the validated snapshot. Besides avoiding a scan
// of unrelated runs, this keeps their captures and ranking out of the answer.
func (a Base) searchRun(ctx context.Context, res *SearchResult, terms []string, limit int, filter Filter) (*SearchResult, error) {
	d, err := a.selectedRun(filter.Run)
	if err != nil {
		return nil, fmt.Errorf("--run %q: %w", filter.Run, err)
	}
	db, err := openMemory()
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := prepare(ctx, tx, "memory"); err != nil {
		return nil, err
	}
	w, err := newWriter(ctx, tx)
	if err != nil {
		return nil, err
	}
	defer w.close()
	if err := w.add(ctx, d, stateIndexed); err != nil {
		return nil, err
	}
	res.Results, err = find(ctx, tx, terms, limit, filter)
	return answer(res, err)
}

// CheckRun reports why a search scoped to file would refuse it, nil when it
// would not.
func (a Base) CheckRun(file string) error {
	_, err := a.selectedRun(file)
	return err
}

func (a Base) selectedRun(file string) (decoded, error) {
	dir, err := filepath.Abs(a.Root)
	if err != nil {
		return decoded{}, err
	}
	path, err := filepath.Abs(file)
	if err != nil {
		return decoded{}, err
	}
	rel, err := filepath.Rel(dir, path)
	if err != nil || !validPath(filepath.ToSlash(rel)) {
		return decoded{}, fmt.Errorf("expected a finished run JSON file under --reports %q", a.Root)
	}
	root, err := os.OpenRoot(a.Root)
	if err != nil {
		return decoded{}, err
	}
	defer func() { _ = root.Close() }()
	// Cleaning a path with a symlink before .. can change its destination.
	asked, err := os.Stat(file)
	if err != nil {
		return decoded{}, err
	}
	actual, err := root.Stat(rel)
	if err != nil {
		return decoded{}, err
	}
	if !os.SameFile(asked, actual) {
		return decoded{}, fmt.Errorf("path does not identify the same file under --reports %q", a.Root)
	}
	rel = filepath.ToSlash(rel)
	data, err := readPath(root, rel)
	if err != nil {
		return decoded{}, err
	}
	rec, err := a.Decode(data)
	if err != nil {
		return decoded{}, fmt.Errorf("not a usable finished run: %w", err)
	}
	return decoded{path: rel, sum: digest(data), rec: &rec}, nil
}
