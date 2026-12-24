package cloudlogging

import (
	"encoding/base64"
	"net/http"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// crud is the handler of each method on a REST collection and its items. A nil
// member is not allowed on the resource.
type crud struct {
	list, create, get, patch, put, remove func()
}

// serve runs the member for the request method; id is "" on the collection.
func (c crud) serve(w http.ResponseWriter, r *http.Request, id string) {
	collection := map[string]func(){http.MethodGet: c.list, http.MethodPost: c.create}
	item := map[string]func(){
		http.MethodGet: c.get, http.MethodPatch: c.patch, http.MethodPut: c.put, http.MethodDelete: c.remove,
	}

	methods := item
	if id == "" {
		methods = collection
	}

	if fn := methods[r.Method]; fn != nil {
		fn()
		return
	}

	writeMethodNotAllowed(w)
}

// writeErr maps a backend error. Cloud Logging is a gRPC-transcoded API, so
// FAILED_PRECONDITION is HTTP 400, not 409.
func writeErr(w http.ResponseWriter, err error) {
	if cerrors.IsFailedPrecondition(err) {
		gcprest.WriteError(w, http.StatusBadRequest, "failedPrecondition", cerrors.Message(err))
		return
	}

	gcprest.WriteCErr(w, err)
}

// respond writes the converted resource, or the backend error.
func respond[D, J any](w http.ResponseWriter, v D, err error, convert func(D) J) {
	if err != nil {
		writeErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, convert(v))
}

// respondEmpty writes the Empty body of a delete, or the backend error.
func respondEmpty(w http.ResponseWriter, err error) {
	respond(w, struct{}{}, err, func(v struct{}) struct{} { return v })
}

// respondList writes one page of a list under key.
func respondList[D, J any](
	w http.ResponseWriter, r *http.Request, key string, items []D, err error, convert func(*D) J,
) {
	if err != nil {
		writeErr(w, err)
		return
	}

	start, end, next, ok := page(r, len(items))
	if !ok {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "page_token or page_size is invalid")
		return
	}

	out := make([]J, 0, end-start)
	for i := start; i < end; i++ {
		out = append(out, convert(&items[i]))
	}

	body := map[string]any{}
	if len(out) > 0 {
		body[key] = out
	}

	if next != "" {
		body["nextPageToken"] = next
	}

	gcprest.WriteJSON(w, http.StatusOK, body)
}

// page reads pageSize and pageToken from the query and bounds them to n items.
func page(r *http.Request, n int) (start, end int, next string, ok bool) {
	q := r.URL.Query()
	size := n

	if v := q.Get("pageSize"); v != "" {
		s, err := strconv.Atoi(v)
		if err != nil || s < 0 {
			return 0, 0, "", false
		}

		if s > 0 {
			size = s
		}
	}

	if v := q.Get("pageToken"); v != "" {
		b, err := base64.StdEncoding.DecodeString(v)
		if err != nil {
			return 0, 0, "", false
		}

		if start, err = strconv.Atoi(string(b)); err != nil || start < 0 {
			return 0, 0, "", false
		}
	}

	start = min(start, n)
	end = n

	if size < n-start {
		end = start + size
		next = base64.StdEncoding.EncodeToString([]byte(strconv.Itoa(end)))
	}

	return start, end, next, true
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}

	return t.UTC().Format(time.RFC3339Nano)
}

// maskHas reports whether the comma separated updateMask names field, in
// either lowerCamel or snake case.
func maskHas(mask, field string) bool {
	norm := func(s string) string {
		return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(s), "_", ""))
	}

	for _, p := range strings.Split(mask, ",") {
		if norm(p) == norm(field) {
			return true
		}
	}

	return false
}
