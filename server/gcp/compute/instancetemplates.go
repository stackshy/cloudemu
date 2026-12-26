package compute

import (
	"encoding/json"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	gcecompute "github.com/stackshy/cloudemu/v2/providers/gcp/compute"
	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

const resourceTemplates = "instanceTemplates"

// templateBackend is the GCP-local capability storing instance templates,
// global and regional (an empty region is global), reached by type assertion
// like migBackend.
type templateBackend interface {
	CreateInstanceTemplateGCP(t gcecompute.InstanceTemplate) error
	GetInstanceTemplateGCP(project, region, name string) (gcecompute.InstanceTemplate, bool)
	ListInstanceTemplatesGCP(project, region string) []gcecompute.InstanceTemplate
	AllInstanceTemplatesGCP(project string) []gcecompute.InstanceTemplate
	DeleteInstanceTemplateGCP(project, region, name string) error
}

// templateResponse holds the computed compute#instanceTemplate fields; the rest
// of the stored insert body (properties, description) is echoed under them.
type templateResponse struct {
	Kind              string `json:"kind"`
	ID                string `json:"id"`
	Name              string `json:"name"`
	CreationTimestamp string `json:"creationTimestamp,omitempty"`
	Region            string `json:"region,omitempty"`
	SelfLink          string `json:"selfLink"`

	spec json.RawMessage
}

// MarshalJSON writes the computed fields over the stored insert body.
//
//nolint:gocritic // value receiver so both values and pointers marshal
func (t templateResponse) MarshalJSON() ([]byte, error) {
	type plain templateResponse

	return mergeSpecJSON(t.spec, plain(t))
}

type templateListResponse struct {
	Kind          string             `json:"kind"`
	ID            string             `json:"id"`
	Items         []templateResponse `json:"items"`
	NextPageToken string             `json:"nextPageToken,omitempty"`
	SelfLink      string             `json:"selfLink"`
}

// templateRegion is the region of a templates path: empty for the global
// collection, the region name for regions/{r}/instanceTemplates.
func templateRegion(rp *gcprest.ResourcePath) string {
	if rp.Scope == gcprest.ScopeRegions {
		return rp.ScopeName
	}

	return ""
}

// serveInstanceTemplatesRoute dispatches global and regional instanceTemplates
// insert/get/list/delete plus the aggregated list. Templates are immutable, so
// there is no update.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) serveInstanceTemplatesRoute(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	backend, ok := h.compute.(templateBackend)
	if !ok || (rp.Scope != gcprest.ScopeGlobal && rp.Scope != gcprest.ScopeRegions) {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	route := r.Method + " item"
	if rp.ResourceName == "" {
		route = r.Method + " collection"
	} else if rp.Action != "" {
		route = r.Method + " action"
	}

	switch route {
	case http.MethodPost + " collection":
		h.insertTemplate(w, r, rp, backend)
	case http.MethodGet + " collection":
		listTemplates(w, r, rp, backend)
	case http.MethodGet + " item":
		getTemplate(w, r, rp, backend)
	case http.MethodDelete + " item":
		h.deleteTemplate(w, r, rp, backend)
	default:
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
	}
}

//nolint:gocritic // rp is a request-scoped value
func getTemplate(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath, backend templateBackend) {
	t, found := findTemplate(backend, rp.Project, templateRegion(&rp), rp.ResourceName)
	if !found {
		gcprest.WriteError(w, http.StatusNotFound, "notFound",
			"The resource '"+templatePath(rp.Project, templateRegion(&rp), rp.ResourceName)+"' was not found")

		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toTemplateResponse(&t, rp.Project, hostFromRequest(r)))
}

//nolint:gocritic // rp is a request-scoped value
func listTemplates(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath, backend templateBackend) {
	host := hostFromRequest(r)
	region := templateRegion(&rp)
	items := backend.ListInstanceTemplatesGCP(rp.Project, region)
	out := make([]templateResponse, 0, len(items))

	for i := range items {
		out = append(out, toTemplateResponse(&items[i], rp.Project, host))
	}

	page, next, ok := gcplist.FilterPage(w, r, out, func(t templateResponse) string { return t.Name })
	if !ok {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, templateListResponse{
		Kind:          "compute#instanceTemplateList",
		ID:            "projects/" + rp.Project + "/" + templateScope(region) + "/instanceTemplates",
		Items:         page,
		NextPageToken: next,
		SelfLink:      templateSelfLink(host, rp.Project, region, ""),
	})
}

type templateScopedList struct {
	InstanceTemplates []templateResponse `json:"instanceTemplates,omitempty"`
	Warning           *scopedListWarning `json:"warning,omitempty"`
}

type templateAggregatedListResponse struct {
	Kind          string                        `json:"kind"`
	ID            string                        `json:"id"`
	Items         map[string]templateScopedList `json:"items"`
	NextPageToken string                        `json:"nextPageToken,omitempty"`
	SelfLink      string                        `json:"selfLink"`
}

// aggregatedListTemplates handles GET /aggregated/instanceTemplates, grouping
// templates under "global" and "regions/{region}".
//
//nolint:gocritic // rp is a request-scoped value
func aggregatedListTemplates(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath, backend templateBackend) {
	host := hostFromRequest(r)
	stored := backend.AllInstanceTemplatesGCP(rp.Project)
	all := make([]gcplist.Scoped[templateResponse], 0, len(stored))

	for i := range stored {
		all = append(all, gcplist.Scoped[templateResponse]{
			Scope: templateScope(stored[i].Region),
			Item:  toTemplateResponse(&stored[i], rp.Project, host),
		})
	}

	grouped, next, ok := gcplist.AggregatedPage(w, r, all, func(t templateResponse) string { return t.Name })
	if !ok {
		return
	}

	items := make(map[string]templateScopedList, len(grouped))
	for key, list := range grouped {
		items[key] = templateScopedList{InstanceTemplates: list}
	}

	gcprest.WriteJSON(w, http.StatusOK, templateAggregatedListResponse{
		Kind:          "compute#instanceTemplateAggregatedList",
		ID:            "projects/" + rp.Project + "/aggregated/instanceTemplates",
		Items:         items,
		NextPageToken: next,
		SelfLink:      strings.TrimSuffix(host, "/") + "/compute/v1/projects/" + rp.Project + "/aggregated/instanceTemplates",
	})
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) insertTemplate(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath, backend templateBackend) {
	if rp.Scope == gcprest.ScopeRegions && !h.checkRegion(w, rp.Project, rp.ScopeName) {
		return
	}

	var spec json.RawMessage
	if !gcprest.DecodeJSON(w, r, &spec) {
		return
	}

	var req struct {
		Name       string          `json:"name"`
		Properties json.RawMessage `json:"properties"`
	}

	if err := json.Unmarshal(spec, &req); err != nil {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
		return
	}

	if req.Name == "" || len(req.Properties) == 0 {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "instance template name and properties are required")
		return
	}

	if err := backend.CreateInstanceTemplateGCP(gcecompute.InstanceTemplate{
		Project: rp.Project, Name: req.Name, Region: templateRegion(&rp), Spec: dropNullElements(spec),
	}); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	// targetId carries the template's numeric id: Terraform keys its read on it
	// (self_link_unique), and a get by id resolves like a get by name.
	op := h.ops.RecordDoneTarget(hostFromRequest(r), rp.Project, templateOpScope(&rp), rp.ScopeName,
		resourceTemplates, req.Name, templateID(templateRegion(&rp), req.Name), "insert")
	gcprest.WriteJSON(w, http.StatusOK, op)
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) deleteTemplate(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath, backend templateBackend) {
	h.tmplMu.Lock()
	defer h.tmplMu.Unlock()

	name := rp.ResourceName
	if t, found := findTemplate(backend, rp.Project, templateRegion(&rp), name); found {
		name = t.Name
	}

	if err := backend.DeleteInstanceTemplateGCP(rp.Project, templateRegion(&rp), name); err != nil {
		if cerrors.IsFailedPrecondition(err) {
			gcprest.WriteError(w, http.StatusBadRequest, "resourceInUseByAnotherResource", cerrors.Message(err))
			return
		}

		gcprest.WriteCErr(w, err)

		return
	}

	h.dropPolicy(rp)

	op := h.ops.RecordDone(hostFromRequest(r), rp.Project, templateOpScope(&rp), rp.ScopeName, resourceTemplates, rp.ResourceName, "delete")
	gcprest.WriteJSON(w, http.StatusOK, op)
}

func toTemplateResponse(t *gcecompute.InstanceTemplate, project, host string) templateResponse {
	resp := templateResponse{
		Kind:              "compute#instanceTemplate",
		ID:                templateID(t.Region, t.Name),
		Name:              t.Name,
		CreationTimestamp: t.CreatedAt,
		SelfLink:          templateSelfLink(host, project, t.Region, t.Name),
		spec:              t.Spec,
	}

	if t.Region != "" {
		resp.Region = strings.TrimSuffix(host, "/") + "/compute/v1/projects/" + project + "/regions/" + t.Region
	}

	return resp
}

func templateID(region, name string) string {
	return numericID("instanceTemplates/" + gcecompute.TemplateRef(region, name))
}

// templateScope is the path scope of a template: "global" or "regions/{r}".
func templateScope(region string) string {
	if region == "" {
		return gcprest.ScopeGlobal
	}

	return gcprest.ScopeRegions + "/" + region
}

func templatePath(project, region, name string) string {
	p := "projects/" + project + "/" + templateScope(region) + "/instanceTemplates"
	if name != "" {
		p += "/" + name
	}

	return p
}

func templateSelfLink(host, project, region, name string) string {
	link := gcprest.SelfLink(host, project, gcprest.ScopeGlobal, "", resourceTemplates, name)
	if region != "" {
		link = gcprest.SelfLink(host, project, gcprest.ScopeRegions, region, resourceTemplates, name)
	}

	return strings.TrimSuffix(link, "/")
}

// templateOpScope is the operation scope of a template request: global or
// regions/{r}.
func templateOpScope(rp *gcprest.ResourcePath) string {
	if rp.Scope == gcprest.ScopeRegions {
		return gcprest.ScopeRegions
	}

	return gcprest.ScopeGlobal
}

// findTemplate resolves a template by name or by numeric id, as GCP accepts
// either in the path.
func findTemplate(backend templateBackend, project, region, nameOrID string) (gcecompute.InstanceTemplate, bool) {
	if t, ok := backend.GetInstanceTemplateGCP(project, region, nameOrID); ok {
		return t, true
	}

	for _, t := range backend.ListInstanceTemplatesGCP(project, region) {
		if templateID(region, t.Name) == nameOrID {
			return t, true
		}
	}

	return gcecompute.InstanceTemplate{}, false
}
