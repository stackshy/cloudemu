package cloudrun

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

func (h *Handler) knServices(w http.ResponseWriter, r *http.Request, k *knRequest) {
	if k.name == "" {
		h.knServiceCollection(w, r, k)
		return
	}

	switch r.Method {
	case http.MethodGet:
		h.knGetService(w, r, k)
	case http.MethodPut:
		h.knReplaceService(w, r, k)
	case http.MethodDelete:
		h.knDeleteService(w, r, k)
	default:
		knMethodNotAllowed(w)
	}
}

func (h *Handler) knServiceCollection(w http.ResponseWriter, r *http.Request, k *knRequest) {
	switch r.Method {
	case http.MethodGet:
		h.knListServices(w, r, k)
	case http.MethodPost:
		h.knCreateService(w, r, k)
	default:
		knMethodNotAllowed(w)
	}
}

// knService returns the named service when this regional endpoint serves it.
func (h *Handler) knService(r *http.Request, k *knRequest) (*driver.Service, error) {
	s, err := h.cr.GetService(r.Context(), k.name)
	if err != nil {
		return nil, err
	}

	if err := driver.CheckRegion("service", k.name, s.Location, k.region); err != nil {
		return nil, err
	}

	return s, nil
}

func (h *Handler) knListServices(w http.ResponseWriter, r *http.Request, k *knRequest) {
	knListVisible(w, r, k, servingVersion, "Service",
		func() ([]driver.Service, error) { return h.cr.ListServices(r.Context()) },
		func(s *driver.Service) string { return s.Location },
		func(s *driver.Service) knService { return serviceToV1(k, s) },
		func(s *knService) *knMeta { return &s.Metadata })
}

func (h *Handler) knCreateService(w http.ResponseWriter, r *http.Request, k *knRequest) {
	var body knService
	if !decodeKnative(w, r, &body) {
		return
	}

	cfg := serviceConfigFromV1(k, &body)
	cfg.ValidateOnly = knDryRun(r)

	svc, err := h.cr.CreateService(r.Context(), cfg)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, serviceToV1(k, svc))
}

func (h *Handler) knGetService(w http.ResponseWriter, r *http.Request, k *knRequest) {
	svc, err := h.knService(r, k)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, serviceToV1(k, svc))
}

// knReplaceService is services.replaceService: a full replace guarded by
// metadata.resourceVersion when the manifest carries one.
func (h *Handler) knReplaceService(w http.ResponseWriter, r *http.Request, k *knRequest) {
	var body knService
	if !decodeKnative(w, r, &body) {
		return
	}

	existing, err := h.knService(r, k)
	if err != nil {
		writeErr(w, err)
		return
	}

	body.Metadata.Name = k.name
	cfg := serviceConfigFromV1(k, &body)
	cfg.Location = existing.Location
	cfg.Etag = body.Metadata.ResourceVersion
	cfg.ValidateOnly = knDryRun(r)

	svc, err := h.cr.UpdateService(r.Context(), cfg)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, serviceToV1(k, svc))
}

func (h *Handler) knDeleteService(w http.ResponseWriter, r *http.Request, k *knRequest) {
	if _, err := h.knService(r, k); err != nil {
		writeErr(w, err)
		return
	}

	opts := driver.DeleteOptions{ValidateOnly: knDryRun(r)}
	if _, err := h.cr.DeleteServiceWithOptions(r.Context(), k.name, opts); err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, knStatus())
}

// revisionsOf collects the revisions this endpoint serves.
func (h *Handler) revisionsOf(r *http.Request, k *knRequest) ([]knRevision, error) {
	svcs, err := h.cr.ListServices(r.Context())
	if err != nil {
		return nil, err
	}

	var out []knRevision

	for i := range svcs {
		if !k.visible(svcs[i].Location) {
			continue
		}

		revs, err := h.cr.ListRevisions(r.Context(), svcs[i].Name)
		if err != nil {
			return nil, err
		}

		for j := range revs {
			out = append(out, revisionToV1(k, &revs[j], svcs[i].Location))
		}
	}

	return out, nil
}

func (h *Handler) knRevisions(w http.ResponseWriter, r *http.Request, k *knRequest) {
	switch {
	case k.name == "" && r.Method == http.MethodGet:
		out, err := h.revisionsOf(r, k)
		if err != nil {
			writeErr(w, err)
			return
		}

		knList(w, r, servingVersion, "Revision", out, func(v *knRevision) *knMeta { return &v.Metadata })
	case k.name != "" && r.Method == http.MethodGet:
		h.knGetRevision(w, r, k)
	case k.name != "" && r.Method == http.MethodDelete:
		h.knDeleteRevision(w, r, k)
	default:
		knMethodNotAllowed(w)
	}
}

func (h *Handler) knGetRevision(w http.ResponseWriter, r *http.Request, k *knRequest) {
	rev, err := h.cr.GetRevision(r.Context(), k.name)
	if err != nil {
		writeErr(w, err)
		return
	}

	svc, err := h.cr.GetService(r.Context(), rev.Service)
	if err != nil {
		writeErr(w, cerrors.Newf(cerrors.NotFound, "revision %q not found", k.name))
		return
	}

	if err := driver.CheckRegion("revision", k.name, svc.Location, k.region); err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, revisionToV1(k, rev, svc.Location))
}

func (h *Handler) knDeleteRevision(w http.ResponseWriter, r *http.Request, k *knRequest) {
	if _, err := h.cr.GetRevision(r.Context(), k.name); err != nil {
		writeErr(w, err)
		return
	}

	if !knDryRun(r) {
		if err := h.cr.DeleteRevision(r.Context(), k.name); err != nil {
			writeErr(w, err)
			return
		}
	}

	writeJSON(w, http.StatusOK, knStatus())
}

// knRoutes serves the read-only Route view of each service.
func (h *Handler) knRoutes(w http.ResponseWriter, r *http.Request, k *knRequest) {
	if r.Method != http.MethodGet {
		knMethodNotAllowed(w)
		return
	}

	if k.name != "" {
		svc, err := h.knService(r, k)
		if err != nil {
			writeErr(w, err)
			return
		}

		writeJSON(w, http.StatusOK, routeToV1(k, svc))

		return
	}

	knListVisible(w, r, k, servingVersion, "Route",
		func() ([]driver.Service, error) { return h.cr.ListServices(r.Context()) },
		func(s *driver.Service) string { return s.Location },
		func(s *driver.Service) knRoute { return routeToV1(k, s) },
		func(v *knRoute) *knMeta { return &v.Metadata })
}

func routeToV1(k *knRequest, s *driver.Service) knRoute {
	v := serviceToV1(k, s)
	v.Metadata.SelfLink = servingPrefix + k.project + "/routes/" + s.Name

	return knRoute{
		APIVersion: servingVersion, Kind: "Route", Metadata: v.Metadata,
		Spec: knRouteSpec{Traffic: v.Spec.Traffic}, Status: v.Status,
	}
}
