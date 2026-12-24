package cloudfunctions

import (
	"net/http"
	"time"

	cfprov "github.com/stackshy/cloudemu/v2/providers/gcp/cloudfunctions"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpfilter"
)

// runtimeLister is the backend's runtime catalog, which has no equivalent in
// the portable serverless driver.
type runtimeLister interface {
	Runtimes() []cfprov.Runtime
}

type runtimeResource struct {
	Name             string      `json:"name"`
	DisplayName      string      `json:"displayName"`
	Stage            string      `json:"stage"`
	Environment      string      `json:"environment"`
	DeprecationDate  *googleDate `json:"deprecationDate,omitempty"`
	DecommissionDate *googleDate `json:"decommissionDate,omitempty"`
}

// googleDate is google.type.Date.
type googleDate struct {
	Year  int `json:"year"`
	Month int `json:"month"`
	Day   int `json:"day"`
}

type listRuntimesResponse struct {
	Runtimes []runtimeResource `json:"runtimes"`
}

// listRuntimes serves GET /v2/projects/{p}/locations/{l}/runtimes, which gcloud
// calls to check the runtime of a deploy.
func (h *Handler) listRuntimes(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}

	lister, ok := h.fn.(runtimeLister)
	if !ok {
		writeError(w, http.StatusNotImplemented, "UNIMPLEMENTED", "runtimes are not available from this backend")
		return
	}

	filter, ok := compileFilter(w, r)
	if !ok {
		return
	}

	all := lister.Runtimes()
	out := listRuntimesResponse{Runtimes: make([]runtimeResource, 0, len(all))}

	for i := range all {
		rt := runtimeResource{
			Name:             all[i].Name,
			DisplayName:      all[i].DisplayName,
			Stage:            all[i].Stage,
			Environment:      all[i].Environment,
			DeprecationDate:  toGoogleDate(all[i].DeprecationDate),
			DecommissionDate: toGoogleDate(all[i].DecommissionDate),
		}

		if filter.Match(rt) {
			out.Runtimes = append(out.Runtimes, rt)
		}
	}

	writeJSON(w, http.StatusOK, out)
}

// compileFilter reads the AIP-160 filter parameter, writing a 400 for one that
// does not parse.
func compileFilter(w http.ResponseWriter, r *http.Request) (*gcpfilter.Filter, bool) {
	expr := r.URL.Query().Get("filter")

	f, err := gcpfilter.Compile(expr)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid filter: "+expr)
		return nil, false
	}

	return f, true
}

func toGoogleDate(t time.Time) *googleDate {
	if t.IsZero() {
		return nil
	}

	return &googleDate{Year: t.Year(), Month: int(t.Month()), Day: t.Day()}
}
