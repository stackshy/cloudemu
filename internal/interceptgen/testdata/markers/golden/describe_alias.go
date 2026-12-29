package golden

import (
	"context"

	records "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// Update is described by a method whose file has other import names.
//
//cloudemu:operation sqladmin
func (*Mock) Update(ctx context.Context, id string) error { return nil }

func (*Mock) updateOperation(_ context.Context, id string) (records.Start, bool) {
	return records.Start{}, false
}
