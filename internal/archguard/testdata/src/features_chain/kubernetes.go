// archguard:path server/kubernetes/chain.go
package kubernetes

import (
	"context"

	"github.com/stackshy/cloudemu/v2/features/intercept" // want
)

func request(ctx context.Context) context.Context { return intercept.WithRequest(ctx) }
