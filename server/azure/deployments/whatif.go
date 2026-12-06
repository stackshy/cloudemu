package deployments

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// maxWhatIfResults bounds how many finished what-if results stay pollable.
const maxWhatIfResults = 100

const (
	changeCreate = "Create"
	changeModify = "Modify"
)

// whatIfResult is the WhatIfOperationResult a what-if poll returns.
type whatIfResult struct {
	Status     string `json:"status"`
	Properties struct {
		Changes []whatIfChange `json:"changes"`
	} `json:"properties"`
}

type whatIfChange struct {
	ResourceID string         `json:"resourceId"`
	ChangeType string         `json:"changeType"`
	After      map[string]any `json:"after,omitempty"`
}

// startWhatIf previews a deployment: it evaluates the template and reports, for
// each resource it would deploy, whether the resource would be created or
// modified. It does not diff properties, so an existing resource is always
// reported as Modify. The result is fetched from the Location the 202 returns.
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

	res := whatIfResult{Status: stateSucceeded}
	res.Properties.Changes = make([]whatIfChange, 0, len(p.plan))

	for _, planned := range p.plan {
		change := whatIfChange{ResourceID: planned.ID, ChangeType: changeCreate}

		if rec := h.call(r, http.MethodGet, planned.ID, planned.APIVersion, nil); rec.Code == http.StatusOK {
			change.ChangeType = changeModify
		}

		// A body that cannot be evaluated yet (it reads a resource this
		// deployment has not created) is left out of the preview.
		if body, err := p.session.Body(planned); err == nil {
			change.After = body
		}

		res.Properties.Changes = append(res.Properties.Changes, change)
	}

	id := newGUID()
	h.keepWhatIf(id, res)

	w.Header().Set("Location", absoluteURL(r)+"/subscriptions/"+rt.sub+"/resourcegroups/"+rt.rg+
		"/providers/Microsoft.Resources/deployments/"+rt.name+"/whatIfOperationResults/"+id+"?api-version="+apiVersion(r))
	w.Header().Set("Retry-After", "0")
	w.WriteHeader(http.StatusAccepted)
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
