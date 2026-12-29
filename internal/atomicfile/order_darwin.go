package atomicfile

import (
	"errors"
	"os"
	"syscall"
)

// order hands what f holds to the drive. os.File.Sync also empties the cache of
// the drive, which takes milliseconds for each file; the Sync of the file that
// refers to f does that for all of them.
func order(f *os.File) error {
	for {
		if err := syscall.Fsync(int(f.Fd())); !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}
