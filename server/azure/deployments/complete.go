package deployments

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/armdeployments/driver"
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

	// The management locks of a scope, and the api-version that lists them.
	locksPath       = "/providers/Microsoft.Authorization/locks"
	locksAPIVersion = "2020-05-01"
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

// isLocked reports whether a management lock keeps the resource id from being
// deleted: any lock on it, on a scope above it or on a resource below it does.
// A what-if reads the locks, because it must not try the delete.
func (h *Handler) isLocked(r *http.Request, id string) bool {
	for _, filter := range []string{"atScope()", ""} {
		q := url.Values{apiVersionParam: {locksAPIVersion}}
		if filter != "" {
			q.Set("$filter", filter)
		}

		rec := h.callQuery(r, http.MethodGet, id+locksPath, q, nil)

		var page struct {
			Value []json.RawMessage `json:"value"`
		}

		if rec.Code == http.StatusOK && json.Unmarshal(rec.Body.Bytes(), &page) == nil && len(page.Value) > 0 {
			return true
		}
	}

	return false
}

// deleteUndeclared removes the group's resources that the deployment tree
// (the template and every nested or linked deployment) does not declare, and
// records each as a Delete operation. A resource that cannot go yet (another
// one still uses it) is retried after the others. A resource a lock protects
// is kept, as the deployment-modes page says complete mode does not delete
// locked resources; what-if reports it as Ignore.
func (h *Handler) deleteUndeclared(r *http.Request, rt *route, p *prepared, d *driver.Deployment) {
	tree := h.flatten(r, p, 0)

	pending := undeclared(h.groupResources(r, rt), h.declaredIDs(tree))

	for len(pending) > 0 {
		var retry []groupResource

		var failures []driver.Operation

		for _, g := range pending {
			op := h.deleteResource(r, rt, g, apiVersionFor(g.Type, tree))

			switch {
			case op.ErrorCode == codeScopeLocked:
				// Kept: the locks stage refused the delete.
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

func (*Handler) recordDeleteFailures(d *driver.Deployment, failures []driver.Operation) {
	for i := range failures {
		d.Operations = append(d.Operations, failures[i])
		d.ErrorDetails = append(d.ErrorDetails, driver.ErrorDetail{
			Code: failures[i].ErrorCode, Message: failures[i].ErrorMessage, Target: failures[i].ResourceID,
		})
	}

	d.ErrorCode, d.ErrorMessage = codeDeploymentFailed, failedMessage
}

func (h *Handler) deleteResource(r *http.Request, rt *route, g groupResource, apiVersion string) driver.Operation {
	started := h.now()

	op := driver.Operation{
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
