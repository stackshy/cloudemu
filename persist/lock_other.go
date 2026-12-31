//go:build !(darwin || dragonfly || freebsd || linux || netbsd || openbsd)

package persist

import (
	"errors"
	"io/fs"
	"os"
)

// lockFile fails: there is no flock here. See StateDir.Warnings.
func lockFile(*os.File) error { return errors.ErrUnsupported }

func sameDevice(fs.FileInfo, fs.FileInfo) bool { return true }
