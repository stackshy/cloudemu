package s3

import (
	"net/http"
	"strconv"
)

// partNumber reads the partNumber query parameter. One that is no number counts
// as 0, which the driver refuses. It writes the error when it returns false.
func (h *Handler) partNumber(w http.ResponseWriter, r *http.Request) (int, bool) {
	n, err := strconv.Atoi(r.URL.Query().Get("partNumber"))
	if err != nil {
		n = 0
	}

	if h.requests != nil {
		if err = h.requests.CheckPartNumber(n); err != nil {
			writeErr(w, err)
			return 0, false
		}
	}

	return n, true
}
