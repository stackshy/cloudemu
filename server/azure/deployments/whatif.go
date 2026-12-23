package deployments

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/azure/deployments/template"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// maxWhatIfResults bounds how many finished what-if results stay pollable.
const maxWhatIfResults = 100

// What-if change and property-change types, see
// https://learn.microsoft.com/en-us/rest/api/resources/deployments/what-if.
const (
	changeCreate   = "Create"
	changeModify   = "Modify"
	changeNoChange = "NoChange"
	changeDeploy   = "Deploy"
	changeIgnore   = "Ignore"
	changeDelete   = "Delete"

	resultFormatIDOnly = "ResourceIdOnly"
)

// whatIfResult is the WhatIfOperationResult a what-if poll returns.
type whatIfResult struct {
	Status     string `json:"status"`
	Properties struct {
		Changes []whatIfChange `json:"changes"`
	} `json:"properties"`
}

type whatIfChange struct {
	ResourceID string           `json:"resourceId"`
	ChangeType string           `json:"changeType"`
	Before     map[string]any   `json:"before,omitempty"`
	After      map[string]any   `json:"after,omitempty"`
	Delta      []propertyChange `json:"delta,omitempty"`
}

// startWhatIf previews a deployment. Each template resource is Create when it
// does not exist, and otherwise NoChange or Modify by comparing the template's
// properties with the resource as it is now (properties the template does not
// set are left alone, as ARM leaves read-only and defaulted ones out of the
// delta); a body that needs a resource this deployment would create first is
// Deploy. The group's other resources are Ignore in Incremental mode and
// Delete in Complete mode. The result is fetched from the Location the 202
// returns.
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

	res := whatIfResult{Status: stateSucceeded}
	res.Properties.Changes = make([]whatIfChange, 0, len(tree))

	for _, t := range tree {
		// A nested deployment that expanded is reported through the
		// resources it deploys, which follow it in the tree.
		if t.expanded {
			continue
		}

		res.Properties.Changes = append(res.Properties.Changes, h.previewResource(r, t.p, t.res))
	}

	if !rt.subscriptionScope() {
		res.Properties.Changes = append(res.Properties.Changes, h.previewUndeclared(r, rt, p, tree)...)
	}

	if settings := req.Properties.WhatIfSettings; settings != nil && strings.EqualFold(settings.ResultFormat, resultFormatIDOnly) {
		for i := range res.Properties.Changes {
			c := &res.Properties.Changes[i]
			c.Before, c.After, c.Delta = nil, nil, nil
		}
	}

	id := newGUID()
	h.keepWhatIf(id, res)

	w.Header().Set("Location", absoluteURL(r)+rt.base("resourcegroups")+"/whatIfOperationResults/"+id+"?api-version="+apiVersion(r))
	w.Header().Set("Retry-After", "0")
	w.WriteHeader(http.StatusAccepted)
}

// previewResource predicts the change to one template resource.
func (h *Handler) previewResource(r *http.Request, p *prepared, planned *template.Resource) whatIfChange {
	change := whatIfChange{ResourceID: planned.ID, ChangeType: changeCreate}

	var before map[string]any

	if rec := h.call(r, http.MethodGet, planned.ID, planned.APIVersion, nil); rec.Code == http.StatusOK {
		_ = json.Unmarshal(rec.Body.Bytes(), &before)
		change.Before = before
		change.ChangeType = changeModify
	}

	desired, err := p.session.Body(planned)
	if err != nil {
		// The body reads a resource this deployment has not created yet.
		if before != nil {
			change.ChangeType = changeDeploy
		}

		return change
	}

	identity := map[string]any{"id": planned.ID, "name": planned.Name, "type": planned.Type, "apiVersion": planned.APIVersion}

	if before == nil {
		change.After = mergeInto(identity, desired)
		return change
	}

	change.Delta = diffDesired("", before, desired)
	change.After = mergeInto(mergeInto(map[string]any{}, before), desired)
	change.After["apiVersion"] = planned.APIVersion

	if len(change.Delta) == 0 {
		change.ChangeType = changeNoChange
	}

	return change
}

// previewUndeclared reports the group's resources the deployment tree does
// not declare: Delete in Complete mode, Ignore in Incremental mode or when a
// lock keeps the resource.
func (h *Handler) previewUndeclared(r *http.Request, rt *route, p *prepared, tree []planned) []whatIfChange {
	stray := undeclared(h.groupResources(r, rt), h.declaredIDs(tree))
	out := make([]whatIfChange, 0, len(stray))

	for _, g := range stray {
		changeType := changeIgnore
		if p.req.Properties.Mode == modeComplete && !h.isLocked(g.ID) {
			changeType = changeDelete
		}

		change := whatIfChange{ResourceID: g.ID, ChangeType: changeType}

		if rec := h.call(r, http.MethodGet, g.ID, apiVersionFor(g.Type, tree), nil); rec.Code == http.StatusOK {
			_ = json.Unmarshal(rec.Body.Bytes(), &change.Before)
		}

		out = append(out, change)
	}

	return out
}

// keepWhatIf stores a result for polling, evicting the oldest past the bound.
func (h *Handler) keepWhatIf(id string, res whatIfResult) {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.whatIf[id] = res
	h.whatIfKeys = append(h.whatIfKeys, id)

	if len(h.whatIfKeys) > maxWhatIfResults {
		delete(h.whatIf, h.whatIfKeys[0])
		h.whatIfKeys = h.whatIfKeys[1:]
	}
}

func (h *Handler) whatIfPoll(w http.ResponseWriter, _ *http.Request, rt *route) {
	h.mu.Lock()
	res, ok := h.whatIf[strings.ToLower(rt.id)]
	h.mu.Unlock()

	if !ok {
		azurearm.WriteError(w, http.StatusNotFound, "ResourceNotFound",
			"The what-if operation '"+rt.id+"' could not be found.")

		return
	}

	azurearm.WriteJSON(w, http.StatusOK, res)
}
