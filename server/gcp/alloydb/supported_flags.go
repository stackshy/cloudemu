package alloydb

import (
	"net/http"
	"strconv"

	"github.com/stackshy/cloudemu/v2/internal/pagination"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

const collectionFlags = "supportedDatabaseFlags"

type integerRestrictions struct {
	MinValue string `json:"minValue"`
	MaxValue string `json:"maxValue"`
}

type stringRestrictions struct {
	AllowedValues []string `json:"allowedValues"`
}

type databaseFlag struct {
	Name                string               `json:"name"`
	FlagName            string               `json:"flagName"`
	ValueType           string               `json:"valueType"`
	RequiresDBRestart   bool                 `json:"requiresDbRestart,omitempty"`
	SupportedDBVersions []string             `json:"supportedDbVersions"`
	StringRestrictions  *stringRestrictions  `json:"stringRestrictions,omitempty"`
	IntegerRestrictions *integerRestrictions `json:"integerRestrictions,omitempty"`
}

type listFlagsResponse struct {
	SupportedDatabaseFlags []databaseFlag `json:"supportedDatabaseFlags"`
	NextPageToken          string         `json:"nextPageToken,omitempty"`
}

func (h *Handler) serveFlags(w http.ResponseWriter, r *http.Request, p *alloyPath) {
	if p.extra {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "unsupported AlloyDB request")
		return
	}

	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", r.Method)
		return
	}

	// Connection pooler flags are not served.
	switch r.URL.Query().Get("scope") {
	case "", "SCOPE_UNSPECIFIED", "DATABASE":
	default:
		writeError(w, http.StatusNotImplemented, "UNIMPLEMENTED", "only database flags are served")
		return
	}

	c, ok := h.alloyCap()
	if !ok {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "unsupported AlloyDB request")
		return
	}

	flags, err := c.SupportedDatabaseFlags(r.Context())
	if err != nil {
		writeCErr(w, err)
		return
	}

	size, _ := strconv.Atoi(r.URL.Query().Get("pageSize"))

	page, err := pagination.KeyedPage(flags,
		func(f rdsdriver.AlloyDBDatabaseFlag) []string { return []string{f.Name} },
		pagination.Ascending, r.URL.Query().Get("pageToken"), size)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid pageToken")
		return
	}

	out := listFlagsResponse{
		SupportedDatabaseFlags: make([]databaseFlag, 0, len(page.Items)), NextPageToken: page.NextPageToken,
	}
	for i := range page.Items {
		out.SupportedDatabaseFlags = append(out.SupportedDatabaseFlags, toWireFlag(p, &page.Items[i]))
	}

	writeJSON(w, http.StatusOK, out)
}

func toWireFlag(p *alloyPath, f *rdsdriver.AlloyDBDatabaseFlag) databaseFlag {
	out := databaseFlag{
		Name:     "projects/" + p.project + "/locations/" + p.location + "/flags/" + f.Name,
		FlagName: f.Name, ValueType: f.ValueType, RequiresDBRestart: f.RequiresDBRestart,
		SupportedDBVersions: f.DBVersions,
	}

	if f.AllowedValues != nil {
		out.StringRestrictions = &stringRestrictions{AllowedValues: f.AllowedValues}
	}

	if f.Max != 0 {
		out.IntegerRestrictions = &integerRestrictions{
			MinValue: strconv.FormatInt(f.Min, 10), MaxValue: strconv.FormatInt(f.Max, 10),
		}
	}

	return out
}
