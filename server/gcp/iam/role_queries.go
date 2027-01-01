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

// wantsFullView reports whether view, a RoleView, is FULL. It writes the
// provider's error and returns ok false for a value RoleView does not have.
func (h *Handler) wantsFullView(w http.ResponseWriter, r *http.Request, view string) (full, ok bool) {
	s, ok := h.store(w)
	if !ok {
		return false, false
	}

	full, err := s.RoleViewFull(r.Context(), view)
	if err != nil {
		writeCErr(w, err)
		return false, false
	}

	return full, true
}
