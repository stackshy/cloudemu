// Package wire provides shared HTTP wire-format helpers for service handlers:
// XML and JSON encoding, JSON decoding, and HTTP-date formatting.
package wire

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/internal/jsonerror"
)

// ToHTTPDate converts an ISO8601 timestamp to HTTP-date format (RFC1123).
// The AWS SDK expects Last-Modified as "Mon, 02 Jan 2006 15:04:05 GMT".
func ToHTTPDate(iso string) string {
	t, err := time.Parse(time.RFC3339, iso)
	if err != nil {
		return iso
	}

	return t.UTC().Format(http.TimeFormat)
}

// WriteXML writes an XML response with the given status code.
func WriteXML(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	fmt.Fprint(w, xml.Header)
	xml.NewEncoder(w).Encode(v) //nolint:errcheck // best-effort response
}

// DecodeJSON reads a JSON request body into v. Returns false and writes an
// error response if decoding fails.
func DecodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		const code = "SerializationException"

		msg := "invalid JSON: " + err.Error()

		NoteError(w, code, msg)
		jsonerror.Write(w, http.StatusBadRequest, code, msg, nil)

		return false
	}

	return true
}

// WriteJSON writes a JSON response with a 200 status code.
func WriteJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.0")
	json.NewEncoder(w).Encode(v) //nolint:errcheck // best-effort response
}

const (
	schemeHTTP  = "http"
	schemeHTTPS = "https"
)

// RequestScheme is the scheme the client used. Behind a proxy that terminates
// TLS the request reaches the emulator over plain HTTP, so the proxy's first
// X-Forwarded-Proto value wins when it names http or https.
func RequestScheme(r *http.Request) string {
	forwarded, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Proto"), ",")

	switch strings.ToLower(strings.TrimSpace(forwarded)) {
	case schemeHTTP:
		return schemeHTTP
	case schemeHTTPS:
		return schemeHTTPS
	}

	if r.TLS != nil {
		return schemeHTTPS
	}

	return schemeHTTP
}

// NotImplementedError is the error of a request no operation of cloudemu serves.
func NotImplementedError(r *http.Request) error {
	return cerrors.Newf(cerrors.Unimplemented, "cloudemu does not implement %s %s.", r.Method, r.URL.Path)
}
