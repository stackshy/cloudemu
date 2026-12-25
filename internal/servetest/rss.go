//go:build unix

package servetest

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
)

const kibibyte = 1024

// ErrNoPeakRSS means /proc had no VmHWM line for serve.
var ErrNoPeakRSS = errors.New("servetest: no VmHWM in /proc status")

// PeakRSS returns the peak resident set size of serve in bytes (VmHWM). It
// reads /proc, so it returns errors.ErrUnsupported outside Linux.
func (i *Instance) PeakRSS(_ context.Context) (int64, error) {
	if runtime.GOOS != "linux" {
		return 0, errors.ErrUnsupported
	}

	if !i.running() {
		return 0, ErrNotReady
	}

	f, err := os.Open(fmt.Sprintf("/proc/%d/status", i.proc.cmd.Process.Pid))
	if err != nil {
		return 0, err
	}

	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		rest, ok := strings.CutPrefix(sc.Text(), "VmHWM:")
		if !ok {
			continue
		}

		kb, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimSpace(rest), " kB"), 10, 64)
		if err != nil {
			return 0, err
		}

		return kb * kibibyte, nil
	}

	if err := sc.Err(); err != nil {
		return 0, err
	}

	return 0, ErrNoPeakRSS
}
