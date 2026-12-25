package driver

import "context"

// Runner runs documents.
type Runner interface {
	// RunDocument runs one document.
	RunDocument(ctx context.Context, name string) error
}
