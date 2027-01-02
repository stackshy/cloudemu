package cloudrun

import (
	"net/http"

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
	return h.cr.GetService(k.lookup(r, kindServices, k.name))
}

func serviceScope(s *driver.Service) (project, location string) { return s.Project, s.Location }

func (h *Handler) knListServices(w http.ResponseWriter, r *http.Request, k *knRequest) {
	knListVisible(w, r, k, servingVersion, "Service",
		func() ([]driver.Service, error) { return h.cr.ListServices(r.Context()) },
		serviceScope,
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

	k = k.labeled(body.Metadata.Labels)

	existing, err := h.knService(r, k)
	if err != nil {
		writeErr(w, err)
		return
	}

	cfg := serviceConfigFromV1(k, &body)
	cfg.Name = k.name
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
	opts := driver.DeleteOptions{ValidateOnly: knDryRun(r)}

	ctx, name := k.lookup(r, kindServices, k.name)

	svc, err := h.cr.DeleteServiceWithOptions(ctx, name, opts)
	if err != nil {
		writeErr(w, err)
		return
	}

	h.forgetService(r.Context(), svc, opts.ValidateOnly)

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
		if !k.visible(serviceScope(&svcs[i])) {
			continue
		}

		revs, err := h.cr.ListRevisions(r.Context(), k.path(svcs[i].Location).serviceName(svcs[i].Name))
		if err != nil {
			return nil, err
		}

		for j := range revs {
			out = append(out, revisionToV1(k, &revs[j], revs[j].Location))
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
	rev, err := h.cr.GetRevision(k.lookup(r, kindRevisions, k.name))
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, revisionToV1(k, rev, rev.Location))
}

func (h *Handler) knDeleteRevision(w http.ResponseWriter, r *http.Request, k *knRequest) {
	ctx, name := k.lookup(r, kindRevisions, k.name)
	if _, err := h.cr.GetRevision(ctx, name); err != nil {
		writeErr(w, err)
		return
	}

	if !knDryRun(r) {
		if err := h.cr.DeleteRevision(ctx, name); err != nil {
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
		serviceScope,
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
