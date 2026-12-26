package iam

import (
	"net/http"
	"net/url"
	"strconv"
)

// queryBool reads a boolean query parameter, false when it is absent or empty.
// It writes a 400 and returns ok false for any other value.
func queryBool(w http.ResponseWriter, q url.Values, name string) (value, ok bool) {
	raw := q.Get(name)
	if raw == "" {
		return false, true
	}

	value, err := strconv.ParseBool(raw)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT",
			"Invalid value at '"+protoName(name)+"' (TYPE_BOOL), "+strconv.Quote(raw))
		return false, false
	}

	return value, true
}

// wantsFullView reports whether view, a RoleView, is FULL. An empty view is
// BASIC. It writes a 400 and returns ok false for a value RoleView does not have.
// https://cloud.google.com/iam/docs/reference/rest/v1/RoleView
func wantsFullView(w http.ResponseWriter, view string) (full, ok bool) {
	switch view {
	case "", viewBasic:
		return false, true
	case viewFull:
		return true, true
	}

	writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT",
		"Invalid value at 'view' (type.googleapis.com/google.iam.admin.v1.RoleView), "+strconv.Quote(view))

	return false, false
}
