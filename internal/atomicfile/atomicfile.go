// Package atomicfile replaces files so that a crash leaves the old content or
// the new one, never a part.
package atomicfile

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

const dirPerm = 0o755

// Write replaces the file at path with what fill writes, and creates its
// directory when needed. When fill or a step after it fails, path is as it was
// and nothing else is left behind. Only the owner can read the new file.
//
// The data is on disk before the rename gives it its name.
func Write(path string, fill func(w io.Writer) error) error {
	if err := write(path, fill, (*os.File).Sync); err != nil {
		return err
	}

	return syncDir(filepath.Dir(path), (*os.File).Sync)
}

// WriteLater is Write for many files that nothing refers to yet. A crash may
// lose a new file until SyncDir was called for its directory and Write for the
// file that refers to it.
func WriteLater(path string, fill func(w io.Writer) error) error { return write(path, fill, order) }

// SyncDir makes sure that the files WriteLater put in dir are on disk once a
// later Write returned.
func SyncDir(dir string) error { return syncDir(dir, order) }

func write(path string, fill func(w io.Writer) error, sync func(*os.File) error) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, tempPrefix(path)+"*")
	if err != nil {
		return err
	}

	err = fill(tmp)
	if err == nil {
		err = sync(tmp)
	}

	err = errors.Join(err, tmp.Close())
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}

	if err != nil {
		_ = os.Remove(tmp.Name())
	}

	return err
}

// tempPrefix starts the names of the unfinished files of path.
func tempPrefix(path string) string { return "." + filepath.Base(path) + ".tmp-" }

// RemoveUnfinished removes what a crash during a Write of path left next to it.
// Nothing may write path meanwhile.
func RemoveUnfinished(path string) error {
	dir := filepath.Dir(path)

	files, err := os.ReadDir(dir)
	if err != nil {
		return err
	}

	var errs []error

	for _, f := range files {
		number, ok := strings.CutPrefix(f.Name(), tempPrefix(path))
		if ok && f.Type().IsRegular() && strings.Trim(number, "0123456789") == "" {
			errs = append(errs, os.Remove(filepath.Join(dir, f.Name())))
		}
	}

	return errors.Join(errs...)
}

// syncDir makes the renames in dir durable. It is best effort: Windows has
// nothing like it, and some file systems refuse it.
func syncDir(dir string, sync func(*os.File) error) error {
	if runtime.GOOS == "windows" {
		return nil
	}

	d, err := os.Open(dir)
	if err != nil {
		return nil
	}

	err = errors.Join(sync(d), d.Close())
	if errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.ENOTSUP) {
		return nil
	}

	return err
}
