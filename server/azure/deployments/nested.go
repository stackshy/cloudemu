package deployments

import (
	"encoding/json"
	"net/http"
	"strings"

	template "github.com/stackshy/cloudemu/v2/internal/armtemplate"
)

// maxNestingDepth bounds how deep nested deployments are expanded.
const maxNestingDepth = 10

// planned is one resource of a deployment tree with the prepared deployment
// that declares it.
type planned struct {
	res *template.Resource
	p   *prepared
	// expanded marks a nested deployment whose resources follow it.
	expanded bool
}

// flatten expands the deployment tree under p: every resource of the root
// template and, in place of each nested deployment (inner or outer
// expression scope, or a Bicep module), the resources its template declares.
// A nested deployment whose body cannot be evaluated yet (it reads a resource
// the deployment has not created) stays as itself.
func (h *Handler) flatten(r *http.Request, p *prepared, depth int) []planned {
	out := make([]planned, 0, len(p.plan))

	for _, res := range p.plan {
		if depth < maxNestingDepth && strings.EqualFold(res.Type, deploymentType) {
			if inner := h.prepareNested(r, p, res); inner != nil {
				out = append(out, planned{res: res, p: p, expanded: true})
				out = append(out, h.flatten(r, inner, depth+1)...)

				continue
			}
		}

		out = append(out, planned{res: res, p: p})
	}

	return out
}

// prepareNested prepares the deployment a nested deployment resource would
// run, or nil when its body cannot be evaluated or prepared.
func (h *Handler) prepareNested(r *http.Request, p *prepared, res *template.Resource) *prepared {
	body, err := p.session.Body(res)
	if err != nil {
		return nil
	}

	raw, err := json.Marshal(body)
	if err != nil {
		return nil
	}

	var req deploymentRequest
	if json.Unmarshal(raw, &req) != nil || req.Properties == nil {
		return nil
	}

	inner, apiErr := h.prepare(r, &route{sub: res.Subscription, rg: res.ResourceGroup, name: res.Name}, &req)
	if apiErr != nil {
		return nil
	}

	return inner
}

// declaredIDs is the set of resource ids a deployment tree declares,
// lower-cased: the combined collection a Complete deployment compares with
// the resource group, nested and linked templates included.
func (h *Handler) declaredIDs(tree []planned) map[string]bool {
	ids := make(map[string]bool, len(tree))

	for _, t := range tree {
		ids[strings.ToLower(t.res.ID)] = true

		// A nested deployment that expanded is covered by its plan; only one
		// that could not be expanded falls back to what it last created, so
		// what-if still reports a resource dropped from a nested template.
		if strings.EqualFold(t.res.Type, deploymentType) && !t.expanded {
			h.addRecordedOutputs(t.res.Subscription, t.res.ResourceGroup, t.res.Name, ids, 0)
		}
	}

	return ids
}

// addRecordedOutputs adds the resources a stored nested deployment created,
// and those of the deployments it nested in turn, so a resource is kept even
// when its template could not be expanded ahead of time.
func (h *Handler) addRecordedOutputs(sub, rg, name string, ids map[string]bool, depth int) {
	d, ok := h.store.Recorded(sub, rg, name)
	if !ok || depth >= maxNestingDepth {
		return
	}

	for _, id := range d.OutputResources {
		ids[strings.ToLower(id)] = true

		if s, g, n, ok := parseDeploymentID(id); ok {
			h.addRecordedOutputs(s, g, n, ids, depth+1)
		}
	}
}

// parseDeploymentID splits a resource-group deployment id into its parts.
func parseDeploymentID(id string) (sub, rg, name string, ok bool) {
	p := strings.Split(strings.Trim(id, "/"), "/")

	const parts = 8

	if len(p) != parts || !strings.EqualFold(p[0], "subscriptions") || !strings.EqualFold(p[2], "resourcegroups") ||
		!strings.EqualFold(p[5], providerNamespace) || !strings.EqualFold(p[6], "deployments") {
		return "", "", "", false
	}

	return p[1], p[3], p[7], true
}

// registerProviders registers the namespace of every resource the tree
// deploys, as ARM does when a template is deployed.
func (h *Handler) registerProviders(tree []planned) {
	if h.registrar == nil {
		return
	}

	for _, t := range tree {
		if ns, _, ok := strings.Cut(t.res.Type, "/"); ok && !strings.EqualFold(ns, providerNamespace) {
			h.registrar.Register(t.res.Subscription, ns)
		}
	}
}
