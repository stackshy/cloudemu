package resourcemanager

import (
	"net/http"
	"strings"

	rm "github.com/stackshy/cloudemu/v2/providers/gcp/resourcemanager"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// v1Project is the v1 Project wire shape.
type v1Project struct {
	ProjectNumber  string            `json:"projectNumber,omitempty"`
	ProjectID      string            `json:"projectId"`
	LifecycleState string            `json:"lifecycleState,omitempty"`
	Name           string            `json:"name,omitempty"`
	CreateTime     string            `json:"createTime,omitempty"`
	Labels         map[string]string `json:"labels,omitempty"`
	Parent         *parentRef        `json:"parent,omitempty"`
}

func toV1(p *project) v1Project {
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
		h.v1Undelete(w, rt.id)
	case rt.verb == ancestryVerb:
		h.v1Ancestry(w, rt.id)
	default:
		gcprest.WriteError(w, http.StatusNotFound, "notFound", "unknown method "+rt.verb)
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
		gcprest.WriteJSON(w, http.StatusOK, toV1(h.st.get(id)))
	case http.MethodPut:
		h.v1Update(w, r, id)
	case http.MethodDelete:
		if _, e := h.st.remove(id, rm.NoOperation); e != nil {
			writeAPIError(w, e)
			return
		}

		gcprest.WriteJSON(w, http.StatusOK, struct{}{})
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) v1Create(w http.ResponseWriter, r *http.Request) {
	var in v1Project
	if !gcprest.DecodeJSON(w, r, &in) {
		return
	}

	e := firstErr(validateID(in.ProjectID), validateName(in.Name), validateParent(in.Parent), validateLabels(in.Labels))
	if e != nil {
		writeAPIError(w, e)
		return
	}

	op, e := h.st.create(&project{ID: in.ProjectID, Name: in.Name, Parent: in.Parent, Labels: in.Labels}, rm.OperationV1Create)
	if e != nil {
		writeAPIError(w, e)
		return
	}

	writeOperation(w, op)
}

func (h *Handler) v1Update(w http.ResponseWriter, r *http.Request, id string) {
	var in v1Project
	if !gcprest.DecodeJSON(w, r, &in) {
		return
	}

	if in.ProjectID != "" && in.ProjectID != id {
		writeAPIError(w, invalid("project_id is immutable"))
		return
	}

	if e := firstErr(validateName(in.Name), validateLabels(in.Labels)); e != nil {
		writeAPIError(w, e)
		return
	}

	p, _, e := h.st.update(id, rm.NoOperation, func(p *project) {
		if in.Name != "" {
			p.Name = in.Name
		}

		p.Labels = in.Labels
	})
	if e != nil {
		writeAPIError(w, e)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toV1(p))
}

func (h *Handler) v1Undelete(w http.ResponseWriter, id string) {
	if _, e := h.st.undelete(id, rm.NoOperation); e != nil {
		writeAPIError(w, e)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, struct{}{})
}

func (h *Handler) v1Ancestry(w http.ResponseWriter, id string) {
	p := h.st.get(id)
	chain := []map[string]any{{keyResourceID: map[string]string{keyTypeField: "project", keyID: p.ID}}}

	if p.Parent != nil {
		chain = append(chain, map[string]any{keyResourceID: map[string]string{keyTypeField: p.Parent.Type, keyID: p.Parent.ID}})
	}

	gcprest.WriteJSON(w, http.StatusOK, map[string]any{"ancestor": chain})
}

func (h *Handler) v1List(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	terms := strings.Fields(q.Get("filter"))
	all := h.st.list(func(p *project) bool { return matchTerms(p, terms) })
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

func firstErr(errs ...*apiError) *apiError {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}

	return nil
}

// matchTerms applies list filter terms (key:value, ANDed). Keys are id, name,
// lifecycleState/state, parent.type, parent.id and labels.{key}; a bare word
// matches the id or name.
func matchTerms(p *project, terms []string) bool {
	for _, t := range terms {
		k, v, ok := strings.Cut(t, ":")
		if !ok {
			k, v = "", t
		}

		if !matchTerm(p, strings.ToLower(k), strings.Trim(v, `"`)) {
			return false
		}
	}

	return true
}

func matchTerm(p *project, k, v string) bool {
	switch {
	case k == "":
		return globMatch(p.ID, v) || globMatch(p.Name, v)
	case strings.HasPrefix(k, "labels."):
		got, ok := p.Labels[strings.TrimPrefix(k, "labels.")]
		return ok && globMatch(got, v)
	case strings.HasPrefix(k, "parent"):
		return matchParent(p.Parent, k, v)
	}

	return matchField(p, k, v)
}

// matchField handles the plain id, name and state terms.
func matchField(p *project, k, v string) bool {
	switch k {
	case keyID:
		return globMatch(p.ID, v)
	case keyName, "displayname":
		return globMatch(p.Name, v)
	case "lifecyclestate", "state":
		return strings.EqualFold(p.State, v)
	}

	return false
}

// matchParent handles parent, parent.type and parent.id terms.
func matchParent(par *parentRef, k, v string) bool {
	if par == nil {
		return false
	}

	switch k {
	case "parent.type":
		return par.Type == v
	case "parent.id":
		return par.ID == v
	case "parent":
		return par.Type+"s/"+par.ID == v
	}

	return false
}

// globMatch is a case-insensitive match where a trailing '*' is a prefix wildcard.
func globMatch(got, want string) bool {
	got, want = strings.ToLower(got), strings.ToLower(want)
	if pre, ok := strings.CutSuffix(want, "*"); ok {
		return strings.HasPrefix(got, pre)
	}

	return got == want
}
