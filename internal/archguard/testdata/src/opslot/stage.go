// archguard:path features/intercept/operation.go
package intercept

import (
	"context"

	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

func fill(ctx context.Context, op opdriver.Operation) { opdriver.SlotFrom(ctx).Fill(op) }

func fresh(ctx context.Context) context.Context {
	return opdriver.WithSlot(ctx) // want
}
