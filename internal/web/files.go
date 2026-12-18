package web

import (
	"io/fs"
	"os"
)

// servedFS is the reports directory as the server reads it: regular files
// and directories only. The directory is the user's, so it can hold a named
// pipe, whose open waits for a writer and would leave the request and its
// handler blocked; a socket or a device is no report either. Each file is
// opened without waiting (openNoWait) and judged by what was opened, not by
// a stat beforehand that a pipe could replace. Links inside the directory
// are followed, as people link reports on purpose; os.Root keeps them from
// leading out of it.
//
// It has Open alone, so fs.ReadFile, fs.Stat and fs.ReadDir all go through
// it, never through the os.Root's own ReadFile, which waits on a pipe.
type servedFS struct{ root *os.Root }

// Open opens name as fs.FS does, refusing anything but a regular file or a
// directory as missing, the way a hidden chat log is.
func (s servedFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	f, err := openNoWait(s.root, name)
	if err != nil {
		return nil, s.refused(name, err)
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !served(fi) {
		_ = f.Close()
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return f, nil
}

// Lstat is fs.Lstat's: it describes a link instead of following it, so
// the listing can tell a run's folder holding a link from one holding the
// run.
func (s servedFS) Lstat(name string) (fs.FileInfo, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "lstat", Path: name, Err: fs.ErrInvalid}
	}
	return s.root.Lstat(name)
}

// ReadLink completes fs.ReadLinkFS, which Lstat is part of.
func (s servedFS) ReadLink(name string) (string, error) {
	if !fs.ValidPath(name) {
		return "", &fs.PathError{Op: "readlink", Path: name, Err: fs.ErrInvalid}
	}
	return s.root.Readlink(name)
}

// refused is the error for name, whose open failed with err. A socket, or a
// device with no driver behind it, fails to open at all (ENXIO, ENODEV,
// EOPNOTSUPP), which the file server would answer as its own failure; it
// is missing as a pipe is. A stat cannot wait, and only names the error.
func (s servedFS) refused(name string, err error) error {
	if fi, serr := s.root.Stat(name); serr == nil && !served(fi) {
		return &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return err
}

// served says whether fi is something the reports directory serves.
func served(fi fs.FileInfo) bool { return fi.Mode().IsRegular() || fi.IsDir() }
