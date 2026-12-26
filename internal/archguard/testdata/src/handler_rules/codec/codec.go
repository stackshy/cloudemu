// archguard:path server/wire/fixcodec
package fixcodec

import "net/http"

// WriteError writes any error: its callers name the meaning.
func WriteError(w http.ResponseWriter, status int, code, msg string) {
	w.WriteHeader(status)
	_, _ = w.Write([]byte(code + msg))
}

// WriteConflict always writes a 409, so a call of it is a rule.
func WriteConflict(w http.ResponseWriter, msg string) {
	WriteError(w, http.StatusConflict, "conflict", msg)
}
