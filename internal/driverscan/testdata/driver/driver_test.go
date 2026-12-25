package driver

import "context"

// TestOnly is declared in a test file and never scanned.
type TestOnly interface {
	Probe(ctx context.Context) error
}
