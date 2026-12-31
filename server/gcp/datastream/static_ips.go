package datastream

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

const staticIPsVerb = ":fetchStaticIps"

type staticIPsResponse struct {
	StaticIPs []string `json:"staticIps"`
}

// staticIPsLocation reads the project and location of
// "/v1/projects/{p}/locations/{l}:fetchStaticIps".
func staticIPsLocation(urlPath string) (project, location string, ok bool) {
	rest, ok := strings.CutPrefix(urlPath, pathPrefix)
	if !ok {
		return "", "", false
	}

	rest, ok = strings.CutSuffix(rest, staticIPsVerb)
	if !ok {
		return "", "", false
	}

	project, location, ok = strings.Cut(rest, "/"+locationsSeg+"/")

	return project, location, ok && !strings.Contains(project+location, "/")
}

func claimsStaticIPs(r *http.Request) bool {
	_, _, ok := staticIPsLocation(r.URL.Path)

	return ok
}

func (h *Handler) fetchStaticIPs(w http.ResponseWriter, r *http.Request, project, location string) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	ips, err := h.db.FetchStaticIPs(r.Context(), project, location)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, staticIPsResponse{StaticIPs: ips})
}
