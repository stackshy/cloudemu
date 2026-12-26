package compute

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	gcecompute "github.com/stackshy/cloudemu/v2/providers/gcp/compute"
	"github.com/stackshy/cloudemu/v2/providers/gcp/resourcemanager"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const (
	// kindMetadata is the kind of a compute#metadata block.
	kindMetadata = "compute#metadata"

	actionSetCommonMetadata = "setcommoninstancemetadata"
	actionSetNetworkTier    = "setdefaultnetworktier"

	// projectPathParts is len(["projects", "{p}"]); one more segment is the
	// project-level action.
	projectPathParts = 2

	xpnProjectNone = "UNSPECIFIED_XPN_PROJECT_STATUS"
)

// projectSettingsBackend is the provider capability behind compute#project:
// persisted common instance metadata and default network tier.
type projectSettingsBackend interface {
	GetProjectSettingsGCP(project string) *gcecompute.ProjectSettings
	SetCommonInstanceMetadataGCP(project, fingerprint string, items []gcecompute.MetadataItem) error
	SetDefaultNetworkTierGCP(project, tier string) error
}

type projectQuota struct {
	Metric string  `json:"metric"`
	Limit  float64 `json:"limit"`
	Usage  float64 `json:"usage"`
}

type projectResponse struct {
	Kind                   string         `json:"kind"`
	ID                     string         `json:"id"`
	CreationTimestamp      string         `json:"creationTimestamp"`
	Name                   string         `json:"name"`
	CommonInstanceMetadata *metadataBlock `json:"commonInstanceMetadata"`
	Quotas                 []projectQuota `json:"quotas"`
	SelfLink               string         `json:"selfLink"`
	DefaultServiceAccount  string         `json:"defaultServiceAccount"`
	XpnProjectStatus       string         `json:"xpnProjectStatus"`
	DefaultNetworkTier     string         `json:"defaultNetworkTier"`
}

// projectPath parses ".../compute/v1/projects/{p}[/{action}]" (the project
// resource itself and its project-level verbs), which gcprest.ParsePath does
// not model because it has no scope segment.
func projectPath(urlPath string) (project, action string, ok bool) {
	if !strings.HasPrefix(urlPath, gcprest.BasePrefix) {
		return "", "", false
	}

	parts := strings.Split(strings.TrimPrefix(urlPath, gcprest.BasePrefix), "/")
	if parts[0] != segProjects || len(parts) < projectPathParts || parts[1] == "" || len(parts) > projectPathParts+1 {
		return "", "", false
	}

	if len(parts) == projectPathParts {
		return parts[1], "", true
	}

	switch strings.ToLower(parts[2]) {
	case actionSetCommonMetadata, actionSetNetworkTier:
		return parts[1], strings.ToLower(parts[2]), true
	}

	return "", "", false
}

// serveProject routes projects.get, setCommonInstanceMetadata and
// setDefaultNetworkTier.
func (h *Handler) serveProject(w http.ResponseWriter, r *http.Request, project, action string) {
	backend, ok := h.compute.(projectSettingsBackend)
	if !ok {
		writeNotImplemented(w, "projects")
		return
	}

	switch {
	case action == "" && r.Method == http.MethodGet:
		gcprest.WriteJSON(w, http.StatusOK, toProjectResponse(project, hostFromRequest(r), backend.GetProjectSettingsGCP(project)))
	case action == actionSetCommonMetadata && r.Method == http.MethodPost:
		h.setCommonInstanceMetadata(w, r, project, backend)
	case action == actionSetNetworkTier && r.Method == http.MethodPost:
		h.setDefaultNetworkTier(w, r, project, backend)
	default:
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
	}
}

func (h *Handler) setCommonInstanceMetadata(w http.ResponseWriter, r *http.Request, project string, backend projectSettingsBackend) {
	var body metadataBlock
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	items := make([]gcecompute.MetadataItem, 0, len(body.Items))
	for _, it := range body.Items {
		items = append(items, gcecompute.MetadataItem{Key: it.Key, Value: it.Value})
	}

	if err := backend.SetCommonInstanceMetadataGCP(project, body.Fingerprint, items); err != nil {
		if cerrors.ReasonOf(err) == netdriver.GCPReasonConditionNotMet {
			writeConditionNotMet(w, "common instance metadata fingerprint")
			return
		}

		gcprest.WriteCErr(w, err)

		return
	}

	h.writeProjectOp(w, r, project, "setCommonInstanceMetadata")
}

func (h *Handler) setDefaultNetworkTier(w http.ResponseWriter, r *http.Request, project string, backend projectSettingsBackend) {
	var body struct {
		NetworkTier string `json:"networkTier"`
	}

	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	if err := backend.SetDefaultNetworkTierGCP(project, body.NetworkTier); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	h.writeProjectOp(w, r, project, "setDefaultNetworkTier")
}

func (h *Handler) writeProjectOp(w http.ResponseWriter, r *http.Request, project, opType string) {
	op := h.ops.RecordDone(hostFromRequest(r), project, gcprest.ScopeGlobal, "", "projects", project, opType)

	gcprest.WriteJSON(w, http.StatusOK, op)
}

func toProjectResponse(project, host string, st *gcecompute.ProjectSettings) projectResponse {
	items := make([]metadataItem, 0, len(st.Items))
	for _, it := range st.Items {
		items = append(items, metadataItem{Key: it.Key, Value: it.Value})
	}

	return projectResponse{
		Kind:              "compute#project",
		ID:                numericID("project/" + project),
		CreationTimestamp: scopeCreationTimestamp,
		Name:              project,
		CommonInstanceMetadata: &metadataBlock{
			Kind:        kindMetadata,
			Items:       items,
			Fingerprint: st.Fingerprint(),
		},
		Quotas: []projectQuota{
			{Metric: "SNAPSHOTS", Limit: 1000},
			{Metric: "NETWORKS", Limit: 15},
			{Metric: "FIREWALLS", Limit: 200},
			{Metric: "IMAGES", Limit: 2000},
			{Metric: "STATIC_ADDRESSES", Limit: 8},
			{Metric: "ROUTES", Limit: 250},
			{Metric: "GLOBAL_INTERNAL_ADDRESSES", Limit: 5000},
			{Metric: "SUBNETWORKS", Limit: 100},
		},
		SelfLink:              strings.TrimSuffix(host, "/") + "/compute/v1/projects/" + project,
		DefaultServiceAccount: resourcemanager.ImplicitNumber + "-compute@developer.gserviceaccount.com",
		XpnProjectStatus:      xpnProjectNone,
		DefaultNetworkTier:    st.NetworkTier,
	}
}
