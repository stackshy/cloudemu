package deployments

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/providers/azure/armdeployments"
)

// Complete mode, see
// https://learn.microsoft.com/en-us/azure/azure-resource-manager/templates/deployment-modes:
// after the template's resources are deployed, Resource Manager deletes the
// resources in the target resource group that the template does not declare.
// A lock on the group (or the resource) keeps a resource, and only
// resource-group deployments support the mode.

const (
	provisioningCreate = "Create"
	provisioningDelete = "Delete"

	codeScopeLocked = "ScopeLocked"
)

// groupResource is one top-level resource of a resource group as the generic
// listing reports it.
type groupResource struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
}

// groupResources lists the top-level resources of the deployment's resource
// group through the ARM router. The listing pages at 100 resources; an
// emulated group larger than that is not expected, so only the first page is
// read.
func (h *Handler) groupResources(r *http.Request, rt *route) []groupResource {
	rec := h.call(r, http.MethodGet, "/subscriptions/"+rt.sub+"/resourceGroups/"+rt.rg+"/resources", groupAPIVersion, nil)
	if rec.Code != http.StatusOK {
		return nil
	}

	var page struct {
		Value []groupResource `json:"value"`
	}

	if json.Unmarshal(rec.Body.Bytes(), &page) != nil {
		return nil
	}

	return page.Value
}

// undeclared returns the resources of the group the deployment tree does
// not declare.
func undeclared(existing []groupResource, declared map[string]bool) []groupResource {
	var out []groupResource

	for _, g := range existing {
		if !declared[strings.ToLower(g.ID)] {
			out = append(out, g)
		}
	}

	return out
}

// apiVersionFor picks the api-version to address a resource of typ with: the
// one the deployment uses for that type, else the Resource Manager default.
func apiVersionFor(typ string, tree []planned) string {
	for _, t := range tree {
		if strings.EqualFold(t.res.Type, typ) && t.res.APIVersion != "" {
			return t.res.APIVersion
		}
	}

	return groupAPIVersion
}

// isLocked reports whether a management lock keeps a resource from being
// deleted.
func (h *Handler) isLocked(id string) bool {
	return h.locked != nil && h.locked(id)
}

// deleteUndeclared removes the group's resources that the deployment tree
// (the template and every nested or linked deployment) does not declare, and
// records each as a Delete operation. A resource that cannot go yet (another
// one still uses it) is retried after the others. A resource a lock protects
// is kept and not attempted, as the deployment-modes page says complete mode
// does not delete locked resources; what-if reports it as Ignore.
func (h *Handler) deleteUndeclared(r *http.Request, rt *route, p *prepared, d *armdeployments.Deployment) {
	tree := h.flatten(r, p, 0)

	var pending []groupResource

	for _, g := range undeclared(h.groupResources(r, rt), h.declaredIDs(tree)) {
		if !h.isLocked(g.ID) {
			pending = append(pending, g)
		}
	}

	for len(pending) > 0 {
		var retry []groupResource

		var failures []armdeployments.Operation

		for _, g := range pending {
			op := h.deleteResource(r, rt, g, apiVersionFor(g.Type, tree))

			switch {
			case op.ErrorCode == codeScopeLocked:
				// Kept, as a pre-checked locked resource is; reached only
				// when no lock check is installed.
			case op.State == stateFailed:
				retry = append(retry, g)
				failures = append(failures, op)
			default:
				d.Operations = append(d.Operations, op)
			}
		}

		if len(retry) == len(pending) {
			h.recordDeleteFailures(d, failures)
			return
		}

		pending = retry
	}
}

func (*Handler) recordDeleteFailures(d *armdeployments.Deployment, failures []armdeployments.Operation) {
	for i := range failures {
		d.Operations = append(d.Operations, failures[i])
		d.ErrorDetails = append(d.ErrorDetails, armdeployments.ErrorDetail{
			Code: failures[i].ErrorCode, Message: failures[i].ErrorMessage, Target: failures[i].ResourceID,
		})
	}

	d.ErrorCode, d.ErrorMessage = codeDeploymentFailed, failedMessage
}

func (h *Handler) deleteResource(r *http.Request, rt *route, g groupResource, apiVersion string) armdeployments.Operation {
	started := h.now()

	op := armdeployments.Operation{
		ProvisioningOperation: provisioningDelete,
		OperationID:           operationID(rt, "delete:"+g.ID),
		ResourceID:            g.ID,
		ResourceType:          g.Type,
		ResourceName:          g.Name,
		Timestamp:             started.UTC(),
		ServiceRequestID:      newGUID(),
		State:                 stateSucceeded,
	}

	rec := h.call(r, http.MethodDelete, g.ID, apiVersion, nil)

	op.DurationMillis = h.now().Sub(started).Milliseconds()
	op.StatusCode = strings.ReplaceAll(http.StatusText(rec.Code), " ", "")

	if rec.Code >= http.StatusMultipleChoices && rec.Code != http.StatusNotFound {
		op.State = stateFailed
		op.ErrorCode, op.ErrorMessage = errorOf(rec.Code, rec.Body.Bytes())
	}

	return op
}
