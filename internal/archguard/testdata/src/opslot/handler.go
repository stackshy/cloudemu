// archguard:path server/gcp/cloudrun/handler.go
package cloudrun

import (
	"context"

	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

func dispatch(ctx context.Context, op opdriver.Operation) {
	ctx = opdriver.WithSlot(ctx) // want

	slot := opdriver.SlotFrom(ctx)
	slot.Fill(op) // want

	if got, ok := slot.Operation(); ok {
		_ = got
	}
}
