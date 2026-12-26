// archguard:path server/serverkit/middleware.go
package serverkit

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/intercept"
)

func wait(r *http.Request, o *config.Options) {
	_, _ = intercept.Delay(r.Context(), o.Clock, o.Latency)
}
