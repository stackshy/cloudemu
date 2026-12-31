// archguard:path features/intercept/other.go
package intercept

import "context"

func again(ctx context.Context) {
	_, _ = Delay(ctx, nil, 0) // want
}
