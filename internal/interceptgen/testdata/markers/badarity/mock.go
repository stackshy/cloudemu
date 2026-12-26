// Package badarity marks a method whose result list no recording helper has.
package badarity

import (
	"context"

	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// Mock stores items.
type Mock struct{}

// Create returns three values.
//
//cloudemu:operation lro
func (*Mock) Create(ctx context.Context) (a, b, c int, err error) { return 0, 0, 0, nil }

func (*Mock) createOperation(ctx context.Context, a, b, c int) (opdriver.Start, bool) {
	return opdriver.Start{}, false
}
