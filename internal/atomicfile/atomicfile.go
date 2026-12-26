// Package atomicfile replaces files so that a crash leaves the old content or
// the new one, never a part.
package atomicfile

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
)

const dirPerm = 0o755

// Write replaces the file at path with what fill writes, and creates its
// directory when needed. When fill or a step after it fails, path is as it was
// and nothing else is left behind. Only the owner can read the new file.
//
// The data is on disk before the rename gives it its name. On macOS that is
// best effort: fsync(2) there does not flush the cache of the drive.
func Write(path string, fill func(w io.Writer) error) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}

	err = fill(tmp)
	if err == nil {
		err = tmp.Sync()
	}

	err = errors.Join(err, tmp.Close())
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}

	if err != nil {
		_ = os.Remove(tmp.Name())

		return err
	}

	return syncDir(dir)
}

// syncDir makes a rename in dir durable. It is best effort: Windows has nothing
// like it, and some file systems refuse it.
func syncDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}

	d, err := os.Open(dir)
	if err != nil {
		return nil
	}

	err = errors.Join(d.Sync(), d.Close())
	if errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.ENOTSUP) {
		return nil
	}

	return err
}
