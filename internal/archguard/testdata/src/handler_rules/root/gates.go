// archguard:path server/gcp
package gcp

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/fixcodec"
)

// The cloud root package holds the gates, not a handler.
func checkVersion(w http.ResponseWriter, r *http.Request) {
	if r.Form.Get("api-version") == "" {
		fixcodec.WriteError(w, http.StatusBadRequest, "MissingApiVersion", "api-version is required")
	}
}
