//go:build !darwin

package atomicfile

import "os"

// order puts what f holds on disk.
func order(f *os.File) error { return f.Sync() }
