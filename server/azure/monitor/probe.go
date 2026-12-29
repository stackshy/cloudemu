package monitor

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// resourceMissing reports whether id names a resource the server answers 404
// for with an ARM error. A type with no read handler (501) or a path another
// layer claims gets the benefit of the doubt.
func resourceMissing(r *http.Request, router http.Handler, id string) bool {
	_, _, missing := azurearm.ResourceMissing(r, router, id)
	return missing
}

// resourceLocation returns the location the server reports for id, or "".
func resourceLocation(r *http.Request, router http.Handler, id string) string {
	status, body, ok := azurearm.ReadResource(r, router, id)
	if !ok || status != http.StatusOK {
		return ""
	}

	loc, _ := body["location"].(string)

	return loc
}
