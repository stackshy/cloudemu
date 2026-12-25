//go:build unix

package main

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// errMismatch means a value a row checks after the round trip is not the one
// it wrote.
var errMismatch = errors.New("value changed across the round trip")

// TestServeStateRoundTrip runs every state row through every round-trip mode
// against the binary or the Docker image: create, read, carry the state
// across the mode (admin restore, rewind, cross-process restore, graceful
// restart, crash, Docker volume), read again and compare. Cells are
// TestServeStateRoundTrip/<mode>/<cloud>/<service>/<resource>; one row in
// every mode: go test -run 'TestServeStateRoundTrip//aws/s3/bucket'.
func TestServeStateRoundTrip(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and execs a binary; skipped in -short")
	}

	servetest.Run(t, stateRows())
}

// stateRows is every round-trip table; Run checks that the names are unique
// across them.
func stateRows() []servetest.Case {
	return slices.Concat(awsRows(), ociRows())
}

// deref reads an optional SDK string.
func deref(s *string) string {
	if s == nil {
		return ""
	}

	return *s
}

// unquote decodes a JSON string leaf of flatJSON.
func unquote(leaf string, out *string) error {
	return json.Unmarshal([]byte(leaf), out)
}
