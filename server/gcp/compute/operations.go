package compute

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/computeop"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// orgOperationsPath holds the operations of hierarchical firewall policies,
// which belong to no project.
const orgOperationsPath = gcprest.BasePrefix + computeop.ScopeOrganization + "/" + resourceOperations + "/"

// operationItem is a listed operation. seq keeps the creation order.
type operationItem struct {
	gcprest.Operation
	seq uint64
}

// operationList is the compute#operationList wire shape.
type operationList struct {
	Kind          string          `json:"kind"`
	ID            string          `json:"id"`
	Items         []operationItem `json:"items"`
	NextPageToken string          `json:"nextPageToken,omitempty"`
	SelfLink      string          `json:"selfLink"`
}

// operationScopedList is one scope's entry in an aggregated operation list.
type operationScopedList struct {
	Operations []operationItem `json:"operations"`
}

// operationAggregatedList is the compute#operationAggregatedList wire shape.
type operationAggregatedList struct {
	Kind          string                         `json:"kind"`
	ID            string                         `json:"id"`
	Items         map[string]operationScopedList `json:"items"`
	NextPageToken string                         `json:"nextPageToken,omitempty"`
	SelfLink      string                         `json:"selfLink"`
}

// OperationsHandler serves the zone, region, global, organization and
// aggregated operations of the Compute API: get, the POST wait verb, list and
// delete. The compute, networking and load balancing providers record them.
// Every record is DONE, so wait returns at once. gcloud and the typed google
// clients confirm a change with wait, and Terraform polls get and reads
// targetLink.
type OperationsHandler struct {
	ops opdriver.Operations
}

// NewOperations returns the compute operations handler over ops.
func NewOperations(ops opdriver.Operations) *OperationsHandler { return &OperationsHandler{ops: ops} }

// Matches reports whether the handler serves r.
func (h *OperationsHandler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims accepts the operations collections below /compute/v1/.
func (*OperationsHandler) claims(r *http.Request) bool {
	if strings.HasPrefix(r.URL.Path, orgOperationsPath) {
		return true
	}

	rp, ok := gcprest.ParsePath(r.URL.Path)

	return ok && rp.ResourceType == resourceOperations
}

// Routes declares the operations of every scope and of an organization.
func (h *OperationsHandler) Routes() []server.Route {
	return append(sharedpath.ComputeRoutes(h.claims, resourceOperations), server.Route{
		Service: sharedpath.Compute, Match: server.Match{PathPrefix: orgOperationsPath}, Owns: h.claims,
	})
}

// ServeHTTP answers one operations call. A name that was never issued, or was
// deleted, is 404 as on real GCP.
func (h *OperationsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if rest, ok := strings.CutPrefix(r.URL.Path, orgOperationsPath); ok {
		name, action, _ := strings.Cut(rest, "/")
		h.serveOperation(w, r, computeop.ScopeOrganization, name, action)

		return
	}

	rp, _ := gcprest.ParsePath(r.URL.Path)
	parent := "projects/" + rp.Project + "/" + strings.TrimSuffix(rp.Scope+"/"+rp.ScopeName, "/")

	switch {
	case rp.ResourceName != "" && rp.Scope != gcprest.ScopeAggregated:
		h.serveOperation(w, r, parent, rp.ResourceName, rp.Action)
	case r.Method != http.MethodGet || rp.ResourceName != "":
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
	case rp.Scope == gcprest.ScopeAggregated:
		h.aggregatedList(w, r, rp.Project)
	default:
		h.list(w, r, parent)
	}
}

func (h *OperationsHandler) serveOperation(w http.ResponseWriter, r *http.Request, parent, name, action string) {
	full := parent + "/" + resourceOperations + "/" + name

	op, err := h.ops.GetOperation(r.Context(), full)
	if err != nil || op.Kind != opdriver.KindCompute {
		writeOperationNotFound(w, name)
		return
	}

	switch {
	case action == "" && r.Method == http.MethodGet, strings.EqualFold(action, "wait") && r.Method == http.MethodPost:
		gcprest.WriteJSON(w, http.StatusOK, gcprest.ComputeOperation(op, hostFromRequest(r)))
	case action == "" && r.Method == http.MethodDelete:
		if err := h.ops.DeleteOperation(r.Context(), full); err != nil {
			gcprest.WriteCErr(w, err)
			return
		}

		// Real GCP answers with an empty body.
		gcprest.WriteJSON(w, http.StatusOK, map[string]any{})
	default:
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
	}
}

// writeOperationNotFound answers a name that was never issued, or was deleted.
func writeOperationNotFound(w http.ResponseWriter, name string) {
	gcprest.WriteError(w, http.StatusNotFound, "notFound", "The resource 'operations/"+name+"' was not found")
}

// list answers GET .../{scope}/operations, filtered and paged in creation order.
func (h *OperationsHandler) list(w http.ResponseWriter, r *http.Request, parent string) {
	recs, err := h.ops.ListOperations(r.Context(), parent, opdriver.Filter{Kind: opdriver.KindCompute})
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	items := make([]operationItem, len(recs))
	for i := range recs {
		items[i] = toOperationItem(&recs[i], hostFromRequest(r))
	}

	page, next, ok := gcplist.FilterPage(w, r, items, operationOrder)
	if !ok {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, operationList{
		Kind:          "compute#operationList",
		ID:            parent + "/" + resourceOperations,
		Items:         page,
		NextPageToken: next,
		SelfLink:      hostFromRequest(r) + gcprest.BasePrefix + parent + "/" + resourceOperations,
	})
}

// aggregatedList answers GET .../aggregated/operations: every operation of the
// project grouped under "zones/{z}", "regions/{r}" or "global".
func (h *OperationsHandler) aggregatedList(w http.ResponseWriter, r *http.Request, project string) {
	parent := "projects/" + project

	recs, err := h.ops.ListOperations(r.Context(), parent, opdriver.Filter{Kind: opdriver.KindCompute, ParentPrefix: true})
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	all := make([]gcplist.Scoped[operationItem], len(recs))
	for i := range recs {
		all[i] = gcplist.Scoped[operationItem]{
			Scope: strings.TrimPrefix(recs[i].Parent, parent+"/"), Item: toOperationItem(&recs[i], hostFromRequest(r)),
		}
	}

	grouped, next, ok := gcplist.AggregatedPage(w, r, all, operationOrder)
	if !ok {
		return
	}

	items := make(map[string]operationScopedList, len(grouped))
	for key, list := range grouped {
		items[key] = operationScopedList{Operations: list}
	}

	gcprest.WriteJSON(w, http.StatusOK, operationAggregatedList{
		Kind:          "compute#operationAggregatedList",
		ID:            parent + "/aggregated/" + resourceOperations,
		Items:         items,
		NextPageToken: next,
		SelfLink:      hostFromRequest(r) + gcprest.BasePrefix + parent + "/aggregated/" + resourceOperations,
	})
}

func toOperationItem(op *opdriver.Operation, host string) operationItem {
	return operationItem{Operation: gcprest.ComputeOperation(op, host), seq: op.Seq}
}

// operationOrder keys an operation so lists and their page tokens follow
// creation order.
//
//nolint:gocritic // the key function gcplist takes
func operationOrder(op operationItem) string { return fmt.Sprintf("%020d", op.seq) }
