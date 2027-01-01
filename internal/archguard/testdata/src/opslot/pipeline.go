// archguard:path server/pipeline.go
package server

import (
	"context"

	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

func slot(ctx context.Context) context.Context { return opdriver.WithSlot(ctx) }
