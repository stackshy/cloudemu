package datastream

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

const staticIPsVerb = ":fetchStaticIps"

type staticIPsResponse struct {
	StaticIPs     []string `json:"staticIps"`
	NextPageToken string   `json:"nextPageToken,omitempty"`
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

	page, err := pagination.KeyedPage(ips, func(ip string) []string { return []string{ip} },
		pagination.Ascending, r.URL.Query().Get("pageToken"), pageSize(r))
	if err != nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "invalid pageToken"))
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, staticIPsResponse{StaticIPs: page.Items, NextPageToken: page.NextPageToken})
}
