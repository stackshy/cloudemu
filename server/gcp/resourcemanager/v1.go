package resourcemanager

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
)

// v1Project is the v1 Project wire shape.
type v1Project struct {
	ProjectNumber  string             `json:"projectNumber,omitempty"`
	ProjectID      string             `json:"projectId"`
	LifecycleState string             `json:"lifecycleState,omitempty"`
	Name           string             `json:"name,omitempty"`
	CreateTime     string             `json:"createTime,omitempty"`
	Labels         map[string]string  `json:"labels,omitempty"`
	Parent         *driver.ResourceID `json:"parent,omitempty"`
}

func toV1(p *driver.Project) v1Project {
	return v1Project{
		ProjectNumber:  p.Number,
		ProjectID:      p.ID,
		LifecycleState: p.State,
		Name:           p.Name,
		CreateTime:     gcprest.FormatTime(p.Created),
		Labels:         p.Labels,
		Parent:         p.Parent,
	}
}

func (h *Handler) serveV1(w http.ResponseWriter, r *http.Request, rt route) {
	switch {
	case rt.id == "":
		h.v1Collection(w, r)
	case rt.verb == "":
		h.v1Item(w, r, rt.id)
	case r.Method != http.MethodPost:
		methodNotAllowed(w)
	case rt.verb == undeleteVerb:
		h.v1Undelete(w, r, rt.id)
	case rt.verb == ancestryVerb:
		h.v1Ancestry(w, r, rt.id)
	default:
		gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound, "unknown method "+rt.verb))
	}
}

func (h *Handler) v1Collection(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		h.v1Create(w, r)
	case http.MethodGet:
		h.v1List(w, r)
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) v1Item(w http.ResponseWriter, r *http.Request, id string) {
	switch r.Method {
	case http.MethodGet:
		h.v1Get(w, r, id)
	case http.MethodPut:
		h.v1Update(w, r, id)
	case http.MethodDelete:
		if _, err := h.crm.DeleteProject(r.Context(), id); err != nil {
			writeCErr(w, err)
			return
		}

		gcprest.WriteJSON(w, http.StatusOK, struct{}{})
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) v1Get(w http.ResponseWriter, r *http.Request, id string) {
	p, err := h.crm.GetProject(r.Context(), id)
	if err != nil {
		writeCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toV1(p))
}

func (h *Handler) v1Create(w http.ResponseWriter, r *http.Request) {
	var in v1Project
	if !gcprest.DecodeJSON(w, r, &in) {
		return
	}

	e := firstErr(validateID(in.ProjectID), validateName(in.Name), validateParent(in.Parent), validateLabels(in.Labels))
	if e != nil {
		gcprest.WriteCErr(w, e)
		return
	}

	p, err := h.crm.CreateProject(r.Context(), &driver.CreateProjectInput{
		ID: in.ProjectID, Name: in.Name, Parent: in.Parent, Labels: in.Labels, OperationKind: driver.OperationV1Create,
	})
	if err != nil {
		writeCErr(w, err)
		return
	}

	writeOp(w, r, driver.OperationV1Create, p)
}

func (h *Handler) v1Update(w http.ResponseWriter, r *http.Request, id string) {
	var in v1Project
	if !gcprest.DecodeJSON(w, r, &in) {
		return
	}

	if in.ProjectID != "" && in.ProjectID != id {
		gcprest.WriteCErr(w, invalid("project_id is immutable"))
		return
	}

	if e := firstErr(validateName(in.Name), validateLabels(in.Labels)); e != nil {
		gcprest.WriteCErr(w, e)
		return
	}

	upd := &driver.UpdateProjectInput{Labels: &in.Labels}
	if in.Name != "" {
		upd.Name = &in.Name
	}

	p, err := h.crm.UpdateProject(r.Context(), id, upd)
	if err != nil {
		writeCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toV1(p))
}

func (h *Handler) v1Undelete(w http.ResponseWriter, r *http.Request, id string) {
	if _, err := h.crm.UndeleteProject(r.Context(), id); err != nil {
		writeCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, struct{}{})
}

func (h *Handler) v1Ancestry(w http.ResponseWriter, r *http.Request, id string) {
	ids, err := h.crm.GetAncestry(r.Context(), id)
	if err != nil {
		writeCErr(w, err)
		return
	}

	chain := make([]map[string]driver.ResourceID, 0, len(ids))
	for _, rid := range ids {
		chain = append(chain, map[string]driver.ResourceID{keyResourceID: rid})
	}

	gcprest.WriteJSON(w, http.StatusOK, map[string]any{"ancestor": chain})
}

func (h *Handler) v1List(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	all, err := h.crm.ListProjects(r.Context(), &driver.ListProjectsInput{Filter: q.Get("filter")})
	if err != nil {
		writeCErr(w, err)
		return
	}

	page, next := paginate(all, q.Get("pageSize"), q.Get("pageToken"))

	out := make([]v1Project, 0, len(page))
	for i := range page {
		out = append(out, toV1(page[i]))
	}

	body := map[string]any{projectsColl: out}
	if next != "" {
		body["nextPageToken"] = next
	}

	gcprest.WriteJSON(w, http.StatusOK, body)
}

func firstErr(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}

	return nil
}
