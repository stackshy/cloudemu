package ucstorage

import (
	"encoding/json"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// splitPath strips surrounding slashes and returns the path segments.
// Path /api/2.1/unity-catalog/metastores/abc →
// [api, 2.1, unity-catalog, metastores, abc].
func splitPath(p string) []string {
	trimmed := strings.Trim(p, "/")
	if trimmed == "" {
		return nil
	}

	return strings.Split(trimmed, "/")
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonDatabricksMalformedRequest, "invalid JSON: "+err.Error()))

		return false
	}

	return true
}

// writeErr writes err as the API answers it.
func writeErr(w http.ResponseWriter, err error) {
	azurearm.WriteJSONDataPlaneCErr(w, azurearm.DatabricksErrors(), err)
}

func methodNotAllowed(w http.ResponseWriter) {
	writeErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
}
