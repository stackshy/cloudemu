// Package jsonerror writes the error body of the AWS JSON protocol. It is apart
// from awsjson because wire.DecodeJSON answers with it too, and awsjson
// imports wire.
package jsonerror

import (
	"encoding/json"
	"maps"
	"net/http"
)

// Write answers status with the exception errType in the header and the body.
// The members of extra follow __type and Message.
func Write(w http.ResponseWriter, status int, errType, msg string, extra map[string]any) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.0")
	w.Header().Set("X-Amzn-Errortype", errType)
	w.WriteHeader(status)

	body := map[string]any{"__type": errType, "Message": msg}
	maps.Copy(body, extra)

	json.NewEncoder(w).Encode(body) //nolint:errcheck // best-effort response
}
