package deployments

import (
	"encoding/json"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/armdeployments/driver"
)

// startWhatIf previews a deployment: it evaluates the template, reads every
// resource involved as it is now and leaves the comparison to the provider.
// The result is fetched from the Location the 202 returns.
func (h *Handler) startWhatIf(w http.ResponseWriter, r *http.Request, rt *route) {
	req, ok := decode(w, r)
	if !ok {
		return
	}

	p, apiErr := h.prepare(r, rt, req)
	if apiErr != nil {
		apiErr.write(w)
		return
	}

	tree := h.flatten(r, p, 0)
	h.registerProviders(tree)

	in := &driver.WhatIfInput{Scope: rt.base("resourcegroups"), Mode: req.Properties.Mode, Planned: h.plannedResources(r, tree)}

	if settings := req.Properties.WhatIfSettings; settings != nil {
		in.ResultFormat = settings.ResultFormat
	}

	if !rt.subscriptionScope() {
		in.Undeclared = h.undeclaredResources(r, rt, tree)
	}

	if _, err := h.store.WhatIf(r.Context(), in); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.AcceptAsync(w, r)
	w.WriteHeader(http.StatusAccepted)
}

// plannedResources evaluates the body of every resource of the tree and reads
// the resource it would replace.
func (h *Handler) plannedResources(r *http.Request, tree []planned) []driver.PlannedResource {
	out := make([]driver.PlannedResource, 0, len(tree))

	for _, t := range tree {
		p := driver.PlannedResource{
			ID: t.res.ID, Type: t.res.Type, Name: t.res.Name, APIVersion: t.res.APIVersion, Expanded: t.expanded,
		}

		if !t.expanded {
			p.Before, p.ReadErr = h.current(r, t.res.ID, t.res.APIVersion)
			p.Desired, p.DesiredErr = t.p.session.Body(t.res)
		}

		out = append(out, p)
	}

	return out
}

// undeclaredResources reads the group's resources the tree does not declare.
func (h *Handler) undeclaredResources(r *http.Request, rt *route, tree []planned) []driver.ExistingResource {
	stray := undeclared(h.groupResources(r, rt), h.declaredIDs(tree))
	out := make([]driver.ExistingResource, 0, len(stray))

	for _, g := range stray {
		e := driver.ExistingResource{ID: g.ID, Type: g.Type, Locked: h.isLocked(r, g.ID)}
		e.Before, e.ReadErr = h.current(r, g.ID, apiVersionFor(g.Type, tree))
		out = append(out, e)
	}

	return out
}

// current reads a resource through the ARM router. Only a 404 is NotFound; any
// other failed read keeps the message of the answer.
func (h *Handler) current(r *http.Request, id, apiVersion string) (map[string]any, error) {
	rec := h.call(r, http.MethodGet, id, apiVersion, nil)
	if rec.Code != http.StatusOK {
		code := cerrors.Unavailable
		if rec.Code == http.StatusNotFound {
			code = cerrors.NotFound
		}

		_, msg := errorOf(rec.Code, rec.Body.Bytes())

		return nil, cerrors.New(code, msg)
	}

	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		return nil, cerrors.Newf(cerrors.Internal, "the resource returned an unreadable body: %v", err)
	}

	return body, nil
}
