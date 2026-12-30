package pubsub

import (
	"encoding/json"
	"net/http"
)

const (
	maxBodyBytes = 5 << 20
	// maxPublishBodyBytes leaves room for a 10 MB payload in base64.
	maxPublishBodyBytes = 16 << 20
)

func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	return decodeJSONLimit(w, r, v, maxBodyBytes)
}

func decodeJSONLimit(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	r.Body = http.MaxBytesReader(w, r.Body, limit)

	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, reasonInvalidArgument, "invalid JSON: "+err.Error())
		return false
	}

	return true
}
