// archguard:path server/server.go
package server

import (
	"context"

	"github.com/stackshy/cloudemu/v2/features/intercept"
)

func request(ctx context.Context) context.Context { return intercept.WithRequest(ctx) }
