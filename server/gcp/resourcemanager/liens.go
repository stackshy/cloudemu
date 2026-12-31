package resourcemanager

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
)

const (
	liensColl = "liens"
	v1Liens   = "/v1/" + liensColl
	v3Liens   = "/v3/" + liensColl
)

// lienJSON is the Lien wire shape, the same in v1 and v3.
type lienJSON struct {
	Name         string   `json:"name,omitempty"`
	Parent       string   `json:"parent,omitempty"`
	Restrictions []string `json:"restrictions,omitempty"`
	Reason       string   `json:"reason,omitempty"`
	Origin       string   `json:"origin,omitempty"`
	CreateTime   string   `json:"createTime,omitempty"`
}

func toLien(l *driver.Lien) lienJSON {
	return lienJSON{
		Name: l.Name, Parent: l.Parent, Restrictions: l.Restrictions, Reason: l.Reason, Origin: l.Origin,
		CreateTime: gcprest.FormatTime(l.Created),
	}
}

// parseLien reads /v{1,3}/liens and /v{1,3}/liens/{lien}. The id of an item is
// its name.
func parseLien(p string) (route, bool) {
	version, name, _ := strings.Cut(strings.TrimPrefix(p, "/"), "/")
	rt := route{version: version, coll: liensColl}

	if name == liensColl {
		return rt, true
	}

	id, ok := strings.CutPrefix(name, liensColl+"/")
	rt.id = name

	return rt, ok && id != "" && !strings.Contains(id, "/")
}

func (h *Handler) serveLiens(w http.ResponseWriter, r *http.Request, rt route) {
	switch {
	case rt.id == "" && r.Method == http.MethodPost:
		h.createLien(w, r)
	case rt.id == "" && r.Method == http.MethodGet:
		h.listLiens(w, r)
	case rt.id != "" && r.Method == http.MethodGet:
		l, err := h.crm.GetLien(r.Context(), rt.id)
		writeLien(w, l, err)
	case rt.id != "" && r.Method == http.MethodDelete:
		if err := h.crm.DeleteLien(r.Context(), rt.id); err != nil {
			writeCErr(w, err)
			return
		}

		gcprest.WriteJSON(w, http.StatusOK, struct{}{})
	default:
		methodNotAllowed(w)
	}
}

func writeLien(w http.ResponseWriter, l *driver.Lien, err error) {
	if err != nil {
		writeCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toLien(l))
}

func (h *Handler) createLien(w http.ResponseWriter, r *http.Request) {
	var in lienJSON
	if !gcprest.DecodeJSON(w, r, &in) {
		return
	}

	l, err := h.crm.CreateLien(r.Context(), &driver.Lien{
		Parent: in.Parent, Restrictions: in.Restrictions, Reason: in.Reason, Origin: in.Origin,
	})
	writeLien(w, l, err)
}

func (h *Handler) listLiens(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	all, err := h.crm.ListLiens(r.Context(), q.Get("parent"))
	if err != nil {
		writeCErr(w, err)
		return
	}

	page, next := paginate(all, q.Get("pageSize"), q.Get("pageToken"))

	out := make([]lienJSON, 0, len(page))
	for _, l := range page {
		out = append(out, toLien(l))
	}

	body := map[string]any{liensColl: out}
	if next != "" {
		body["nextPageToken"] = next
	}

	gcprest.WriteJSON(w, http.StatusOK, body)
}
