package azure

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// writeNotImplemented answers a request no route claims with ARM's 501
// NotImplemented envelope, naming the type of an extension resource.
func writeNotImplemented(w http.ResponseWriter, r *http.Request) {
	if rp, ok := azurearm.ParsePath(r.URL.Path); ok && rp.IsExtension() {
		azurearm.WriteExtensionNotImplemented(w, &rp)
		return
	}

	azurearm.WriteError(w, http.StatusNotImplemented, "NotImplemented",
		"cloudemu does not implement "+r.Method+" "+r.URL.Path+".")
}
