package errorwriter

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire"
	xml "github.com/stackshy/cloudemu/v2/server/wire/awsrestxml"
)

func handle(w http.ResponseWriter, status int, err error) {
	w.WriteHeader(http.StatusNotFound)                      // want
	w.WriteHeader(410)                                      // want
	http.Error(w, "no", http.StatusBadRequest)              // want
	wire.WriteJSON(w, http.StatusConflict, nil)             // want
	xml.WriteS3Error(w, http.StatusForbidden, "Code", "no") // want
	xml.WriteErrorBody(w, xml.Entry{Status: 409}, "no", 0)  // want

	w.WriteHeader(http.StatusNoContent)
	w.WriteHeader(status)
	wire.WriteJSON(w, http.StatusOK, nil)
	xml.WriteS3CErr(w, xml.S3Errors(), err)
	local(http.StatusNotFound)
}

func local(int) {}
