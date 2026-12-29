package enginetest

import (
	"testing"
	"time"
)

const (
	// callLimit bounds the wait for the engine call. Only a deadlock reaches it.
	callLimit = 30 * time.Second
	// readLimit is how long a read may take while an engine call runs.
	readLimit = 5 * time.Second
)

// held is one engine call a test stops halfway.
type held struct {
	name             string
	entered, release chan struct{}
}

// hold stops the next call named name until release is closed.
func (r *Recorder) hold(name string) *held {
	h := &held{name: name, entered: make(chan struct{}), release: make(chan struct{})}

	r.mu.Lock()
	defer r.mu.Unlock()

	r.held = h

	return h
}

// During runs op, stops it halfway through its next engine call named call
// (as in Recorder.Calls), and runs read meanwhile. It fails when op never
// makes the call or when read does not return until the engine does: the
// provider then holds its lock over the engine call.
func (r *Recorder) During(tb testing.TB, call string, op, read func() error) {
	tb.Helper()

	h := r.hold(call)

	opDone := make(chan error, 1)
	go func() { opDone <- op() }()

	select {
	case <-h.entered:
	case err := <-opDone:
		tb.Fatalf("the operation returned %v without a %s call", err, call)
	case <-time.After(callLimit):
		tb.Fatalf("the operation made no %s call", call)
	}

	readDone := make(chan error, 1)
	go func() { readDone <- read() }()

	select {
	case err := <-readDone:
		if err != nil {
			tb.Errorf("while %s runs: %v", call, err)
		}
	case <-time.After(readLimit):
		tb.Errorf("a read waits for %s: the provider holds its lock over the engine call", call)
	}

	close(h.release)

	if err := <-opDone; err != nil {
		tb.Fatalf("the operation failed after %s: %v", call, err)
	}
}
