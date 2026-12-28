package ocm

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/ocmrest"
)

func writeOCMError(w http.ResponseWriter, status int, reason string) {
	ocmrest.WriteError(w, status, reason)
}

func writeCErr(w http.ResponseWriter, err error) {
	ocmrest.WriteCErr(w, err)
}
