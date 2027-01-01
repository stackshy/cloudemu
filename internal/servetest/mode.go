//go:build unix

package servetest

import "testing"

// SkipInDocker skips a row in Docker mode. A row whose serve must call back a
// listener of the test process (a webhook or API destination sink) needs it:
// the test listens on 127.0.0.1 only, which a container cannot reach.
func (i *Instance) SkipInDocker(tb testing.TB, why string) {
	tb.Helper()

	if i.docker != nil {
		skipf(tb, markerOtherMode, "binary mode only: %s", why)
	}
}
