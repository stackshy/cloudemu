package resourcemanager

import (
	"fmt"
	"net/http"
	"strings"

	rm "github.com/stackshy/cloudemu/v2/providers/gcp/resourcemanager"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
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

func toV3(p *project) v3Project {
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

// parseParent turns "organizations/1" or "folders/2" into a parentRef.
func parseParent(s string) (*parentRef, *apiError) {
	if s == "" {
		return nil, nil
	}

	kind, id, ok := strings.Cut(s, "/")
	if !ok || id == "" || (kind != "organizations" && kind != "folders") {
		return nil, invalid("invalid parent %q: expected organizations/{id} or folders/{id}", s)
	}

	return &parentRef{Type: strings.TrimSuffix(kind, "s"), ID: id}, nil
}

func (h *Handler) serveV3(w http.ResponseWriter, r *http.Request, rt route) {
	switch {
	case rt.id == "" && rt.verb == searchVerb:
		h.v3List(w, r, true)
	case rt.id == "":
		h.v3Collection(w, r)
	case rt.verb == "":
		h.v3Item(w, r, rt.id)
	case r.Method != http.MethodPost:
		methodNotAllowed(w)
	case rt.verb == undeleteVerb:
		h.v3Undelete(w, rt.id)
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
		h.v3List(w, r, false)
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) v3Item(w http.ResponseWriter, r *http.Request, id string) {
	switch r.Method {
	case http.MethodGet:
		gcprest.WriteJSON(w, http.StatusOK, toV3(h.st.get(id)))
	case http.MethodPatch:
		h.v3Patch(w, r, id)
	case http.MethodDelete:
		h.v3Delete(w, id)
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) v3Delete(w http.ResponseWriter, id string) {
	op, e := h.st.remove(id, rm.OperationDelete)
	if e != nil {
		writeAPIError(w, e)
		return
	}

	writeOperation(w, op)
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

	op, e := h.st.create(&project{ID: in.ProjectID, Name: in.DisplayName, Parent: parent, Labels: in.Labels}, rm.OperationCreate)
	if e != nil {
		writeAPIError(w, e)
		return
	}

	writeOperation(w, op)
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

	_, op, e := h.st.update(id, rm.OperationUpdate, func(p *project) {
		if (all || mask["displayName"]) && in.DisplayName != "" {
			p.Name = in.DisplayName
		}

		if all || mask["labels"] {
			p.Labels = in.Labels
		}
	})
	if e != nil {
		writeAPIError(w, e)
		return
	}

	writeOperation(w, op)
}

func (h *Handler) v3Undelete(w http.ResponseWriter, id string) {
	op, e := h.st.undelete(id, rm.OperationUndelete)
	if e != nil {
		writeAPIError(w, e)
		return
	}

	writeOperation(w, op)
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

	_, op, e := h.st.update(id, rm.OperationMove, func(p *project) { p.Parent = parent })
	if e != nil {
		writeAPIError(w, e)
		return
	}

	writeOperation(w, op)
}

// v3List serves projects.list (parent required) and projects.search.
func (h *Handler) v3List(w http.ResponseWriter, r *http.Request, search bool) {
	q := r.URL.Query()
	terms := strings.Fields(q.Get("query"))
	showDeleted := q.Get("showDeleted") == "true"

	if !search {
		parent := q.Get("parent")
		if _, e := parseParent(parent); e != nil || parent == "" {
			writeAPIError(w, invalid("parent is required: organizations/{id} or folders/{id}"))
			return
		}

		terms = []string{"parent:" + parent}
	}

	all := h.st.list(func(p *project) bool {
		if !search && !showDeleted && p.State != stateActive {
			return false
		}

		return matchTerms(p, terms)
	})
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
