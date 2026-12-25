package grafana

import (
	"net/http"
	"strconv"

	"github.com/stackshy/cloudemu/v2/services/grafana/driver"
)

// maxPageSize is the largest maxResults the list operations accept.
const maxPageSize = 100

// pageParams reads maxResults and nextToken. An out-of-range maxResults is
// answered with a ValidationException and ok is false.
func pageParams(w http.ResponseWriter, r *http.Request) (page driver.Page, ok bool) {
	q := r.URL.Query()
	page.NextToken = q.Get("nextToken")

	raw := q.Get("maxResults")
	if raw == "" {
		return page, true
	}

	n, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || n < 1 || n > maxPageSize {
		msg := "maxResults must be between 1 and " + strconv.Itoa(maxPageSize)
		writeErrorBody(w, http.StatusBadRequest, driver.ExValidation, &errorBody{
			Message: msg, Reason: reasonFieldValidation, FieldList: []errorField{{Name: "maxResults", Message: msg}},
		})

		return page, false
	}

	page.MaxResults = int32(n)

	return page, true
}
