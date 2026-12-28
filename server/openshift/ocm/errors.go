package ocm

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/ocmrest"
)

func writeCErr(w http.ResponseWriter, err error) {
	ocmrest.WriteCErr(w, err)
}
