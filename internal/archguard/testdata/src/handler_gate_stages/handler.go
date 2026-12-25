// archguard:path server/aws/sqs/handler.go
package sqs

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
)

type recorder interface{ RecordEvent(e any) }

type Handler struct {
	rec            recorder
	compartmentChk func(string) bool
	lockChecker    func(string) bool // want
}

func (h *Handler) Matches(r *http.Request) bool {
	return awsquery.CredentialScopeService(r.Header.Get("Authorization")) == "sqs"
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !h.authorized(r) {
		w.WriteHeader(http.StatusForbidden) // want

		return
	}

	if r.Header.Get("X-Amz-Security-Token") == "" { // want
		writeErr(w, 401, "MissingAuthenticationToken") // want
	}

	if h.lockChecker(r.URL.Path) { // want
		writeErr(w, http.StatusConflict, "ScopeLocked")
	}

	h.rec.RecordEvent(r) // want
	writeErr(w, 404, "NotFound")
}

func (h *Handler) authorized(r *http.Request) bool {
	return r.Header.Get("authorization") != "" // want
}

func writeErr(w http.ResponseWriter, status int, code string) { w.WriteHeader(status) }
