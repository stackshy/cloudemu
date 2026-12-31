package alloydb

import (
	"net/http"
	"strconv"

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
}

func (h *Handler) serveFlags(w http.ResponseWriter, r *http.Request, p *alloyPath) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", r.Method)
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

	out := listFlagsResponse{SupportedDatabaseFlags: make([]databaseFlag, 0, len(flags))}
	for i := range flags {
		out.SupportedDatabaseFlags = append(out.SupportedDatabaseFlags, toWireFlag(p, &flags[i]))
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
