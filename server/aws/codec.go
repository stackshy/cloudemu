package aws

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
)

// unroutedCodec answers a request no route claims in the RPC protocol it is
// written in. A service cloudemu does not have still refuses an unsigned
// caller before it says so.
type unroutedCodec struct{}

// WriteError implements server.Codec.
func (unroutedCodec) WriteError(w http.ResponseWriter, r *http.Request, err error) {
	var codec server.Codec = awsquery.Query("", awsquery.QueryErrors())
	if r.Header.Get("X-Amz-Target") != "" {
		codec = awsjson.RPC(awsjson.Errors())
	}

	codec.WriteError(w, r, err)
}

// WriteNotImplemented implements server.Codec.
func (unroutedCodec) WriteNotImplemented(w http.ResponseWriter, r *http.Request) {
	writeUnknownOperation(w, r)
}
