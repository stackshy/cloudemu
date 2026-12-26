package resourcemanager

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
)

// v3Project is the v3 Project wire shape.
type v3Project struct {
	Name        string            `json:"name,omitempty"`
	Parent      string            `json:"parent,omitempty"`
	ProjectID   string            `json:"projectId,omitempty"`
	State       string            `json:"state,omitempty"`
	DisplayName string            `json:"displayName,omitempty"`
	CreateTime  string            `json:"createTime,omitempty"`
	UpdateTime  string            `json:"updateTime,omitempty"`
	DeleteTime  string            `json:"deleteTime,omitempty"`
	Etag        string            `json:"etag,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
}

func toV3(p *driver.Project) v3Project {
	out := v3Project{
		Name:        "projects/" + p.Number,
		ProjectID:   p.ID,
		State:       p.State,
		DisplayName: p.Name,
		CreateTime:  gcprest.FormatTime(p.Created),
		UpdateTime:  gcprest.FormatTime(p.Updated),
		DeleteTime:  gcprest.FormatTime(p.Deleted),
		Etag:        fmt.Sprintf("W/\"%x\"", p.Updated.UnixNano()),
		Labels:      p.Labels,
	}

	if p.Parent != nil {
		out.Parent = p.Parent.Type + "s/" + p.Parent.ID
	}

	return out
}

// parseParent turns "organizations/1" or "folders/2" into a ResourceID.
func parseParent(s string) (*driver.ResourceID, *apiError) {
	if s == "" {
		return nil, nil
	}

	kind, id, ok := strings.Cut(s, "/")
	if !ok || id == "" || (kind != "organizations" && kind != "folders") {
		return nil, invalid("invalid parent %q: expected organizations/{id} or folders/{id}", s)
	}

	return &driver.ResourceID{Type: strings.TrimSuffix(kind, "s"), ID: id}, nil
}

func (h *Handler) serveV3(w http.ResponseWriter, r *http.Request, rt route) {
	switch {
	case rt.id == "" && rt.verb == searchVerb:
		h.v3Search(w, r)
	case rt.id == "":
		h.v3Collection(w, r)
	case rt.verb == "":
		h.v3Item(w, r, rt.id)
	case r.Method != http.MethodPost:
		methodNotAllowed(w)
	case rt.verb == undeleteVerb:
		h.v3Undelete(w, r, rt.id)
	case rt.verb == moveVerb:
		h.v3Move(w, r, rt.id)
	default:
		gcprest.WriteError(w, http.StatusNotFound, "notFound", "unknown method "+rt.verb)
	}
}

func (h *Handler) v3Collection(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		h.v3Create(w, r)
	case http.MethodGet:
		h.v3List(w, r)
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) v3Item(w http.ResponseWriter, r *http.Request, id string) {
	switch r.Method {
	case http.MethodGet:
		h.v3Get(w, r, id)
	case http.MethodPatch:
		h.v3Patch(w, r, id)
	case http.MethodDelete:
		h.v3Delete(w, r, id)
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) v3Get(w http.ResponseWriter, r *http.Request, id string) {
	p, err := h.crm.GetProject(r.Context(), id)
	if err != nil {
		writeCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toV3(p))
}

func (h *Handler) v3Delete(w http.ResponseWriter, r *http.Request, id string) {
	p, err := h.crm.DeleteProject(r.Context(), id)
	if err != nil {
		writeCErr(w, err)
		return
	}

	h.writeOp(w, r, kindDelete, p)
}

func (h *Handler) writeOp(w http.ResponseWriter, r *http.Request, kind string, p *driver.Project) {
	rec := driver.Operation{Kind: kind, Project: p}
	gcprest.WriteJSON(w, http.StatusOK, operationJSON(h.crm.RecordOperation(r.Context(), rec), rec))
}

func (h *Handler) v3Create(w http.ResponseWriter, r *http.Request) {
	var in v3Project
	if !gcprest.DecodeJSON(w, r, &in) {
		return
	}

	parent, perr := parseParent(in.Parent)

	e := firstErr(validateID(in.ProjectID), validateName(in.DisplayName), perr, validateLabels(in.Labels))
	if e != nil {
		writeAPIError(w, e)
		return
	}

	p, err := h.crm.CreateProject(r.Context(),
		&driver.CreateProjectInput{ID: in.ProjectID, Name: in.DisplayName, Parent: parent, Labels: in.Labels})
	if err != nil {
		writeCErr(w, err)
		return
	}

	h.writeOp(w, r, kindCreate, p)
}

func (h *Handler) v3Patch(w http.ResponseWriter, r *http.Request, id string) {
	var in v3Project
	if !gcprest.DecodeJSON(w, r, &in) {
		return
	}

	mask := parseMask(r.URL.Query().Get("updateMask"))
	all := len(mask) == 0 || mask["*"]

	if e := firstErr(validateName(in.DisplayName), validateLabels(in.Labels)); e != nil {
		writeAPIError(w, e)
		return
	}

	var upd driver.UpdateProjectInput
	if (all || mask["displayName"]) && in.DisplayName != "" {
		upd.Name = &in.DisplayName
	}

	if all || mask["labels"] {
		upd.Labels = &in.Labels
	}

	p, err := h.crm.UpdateProject(r.Context(), id, &upd)
	if err != nil {
		writeCErr(w, err)
		return
	}

	h.writeOp(w, r, kindUpdate, p)
}

func (h *Handler) v3Undelete(w http.ResponseWriter, r *http.Request, id string) {
	p, err := h.crm.UndeleteProject(r.Context(), id)
	if err != nil {
		writeCErr(w, err)
		return
	}

	h.writeOp(w, r, kindUndelete, p)
}

func (h *Handler) v3Move(w http.ResponseWriter, r *http.Request, id string) {
	var in struct {
		DestinationParent string `json:"destinationParent"`
	}

	if !gcprest.DecodeJSON(w, r, &in) {
		return
	}

	parent, e := parseParent(in.DestinationParent)
	if e == nil && parent == nil {
		e = invalid("destinationParent is required")
	}

	if e != nil {
		writeAPIError(w, e)
		return
	}

	p, err := h.crm.MoveProject(r.Context(), id, *parent)
	if err != nil {
		writeCErr(w, err)
		return
	}

	h.writeOp(w, r, kindMove, p)
}

// v3List serves projects.list, which requires a parent.
func (h *Handler) v3List(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	parent, e := parseParent(q.Get("parent"))
	if e != nil || parent == nil {
		writeAPIError(w, invalid("parent is required: organizations/{id} or folders/{id}"))
		return
	}

	all, err := h.crm.ListProjects(r.Context(),
		&driver.ListProjectsInput{Parent: parent, ActiveOnly: q.Get("showDeleted") != "true"})
	writeV3Page(w, r, all, err)
}

func (h *Handler) v3Search(w http.ResponseWriter, r *http.Request) {
	all, err := h.crm.SearchProjects(r.Context(), r.URL.Query().Get("query"))
	writeV3Page(w, r, all, err)
}

// writeV3Page writes the page of all the request asks for, or err.
func writeV3Page(w http.ResponseWriter, r *http.Request, all []*driver.Project, err error) {
	if err != nil {
		writeCErr(w, err)
		return
	}

	q := r.URL.Query()
	page, next := paginate(all, q.Get("pageSize"), q.Get("pageToken"))

	out := make([]v3Project, 0, len(page))
	for i := range page {
		out = append(out, toV3(page[i]))
	}

	body := map[string]any{projectsColl: out}
	if next != "" {
		body["nextPageToken"] = next
	}

	gcprest.WriteJSON(w, http.StatusOK, body)
}

func parseMask(s string) map[string]bool {
	mask := map[string]bool{}

	for _, f := range strings.Split(s, ",") {
		if f = strings.TrimSpace(f); f != "" {
			mask[f] = true
		}
	}

	return mask
}
