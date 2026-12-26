package cloudfunctions

import (
	"net/http"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
)

// runTypePrefix starts the type URL of the response of a Cloud Run operation.
const runTypePrefix = "type.googleapis.com/google.cloud.run."

// listOperationsResponse is the body of the v2 operations list.
type listOperationsResponse struct {
	Operations    []map[string]any `json:"operations"`
	NextPageToken string           `json:"nextPageToken,omitempty"`
}

// callsCloudRun reports whether a request on a path both APIs serve is known to
// be for Cloud Run: it is hinted for it, or gcloud run sent it.
func callsCloudRun(r *http.Request) bool {
	return sharedpath.Is(r, sharedpath.CloudRun) || strings.Contains(r.UserAgent(), "gcloud.run.")
}

// listOperationsV2 serves GET /v2/projects/{p}/locations/{l}/operations. The
// Cloud Run API has the same URL, so a request that names neither API lists the
// operations of both.
func (h *Handler) listOperationsV2(w http.ResponseWriter, r *http.Request, p v2Path) {
	filter, ok := compileFilter(w, r)
	if !ok {
		return
	}

	onlyFunctions := sharedpath.Is(r, sharedpath.CloudFunctions)
	parent := "projects/" + p.project + "/locations/" + p.location

	ops := h.ops.List(parent, func(any) bool { return true })
	ops = slices.DeleteFunc(ops, func(op map[string]any) bool {
		listed := isGen2Operation(op) || (!onlyFunctions && isRunOperation(op))

		return !listed || !filter.Match(op)
	})

	page, next, err := paginate(len(ops), r.URL.Query())
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, listOperationsResponse{Operations: ops[page.start:page.end], NextPageToken: next})
}

func isGen2Operation(op map[string]any) bool {
	name, _ := op["name"].(string)

	return strings.HasPrefix(lastSegment(name), gen2OpPrefix)
}

func isRunOperation(op map[string]any) bool {
	response, _ := op["response"].(map[string]any)
	typeURL, _ := response[anyTypeKey].(string)

	return strings.HasPrefix(typeURL, runTypePrefix)
}
