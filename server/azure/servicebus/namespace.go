package servicebus

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// provisioningSucceeded is the terminal state of a namespace and its
// operations, which finish before the reply is sent.
const provisioningSucceeded = "Succeeded"

// statusActive is the status of a namespace and the state of a message that can
// be received.
const statusActive = "Active"

const (
	// listPageSize is how many entities a list returns before emitting a nextLink.
	listPageSize = 100
	// skipParam is the query parameter a paged list request carries to resume at
	// an offset, mirroring the $skip nextLink real Azure returns.
	skipParam = "$skip"
	// topParam caps the number of entities a list page returns.
	topParam = "$top"
	// maxTop is the largest $top a list accepts.
	maxTop = 1000
)

func (h *Handler) serveNamespace(w http.ResponseWriter, r *http.Request, sp sbPath) {
	switch r.Method {
	case http.MethodPut:
		h.createNamespace(w, r, sp)
	case http.MethodPatch:
		h.updateNamespace(w, r, sp)
	case http.MethodGet:
		ns, err := h.sb.GetNamespace(r.Context(), sp.ref())
		if err != nil {
			writeErr(w, err)
			return
		}

		azurearm.WriteJSON(w, http.StatusOK, toNamespaceResource(ns))
	case http.MethodDelete:
		existed, err := h.sb.DeleteNamespace(r.Context(), sp.ref())
		writeDeleted(w, existed, err)
	default:
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
	}
}

func (h *Handler) createNamespace(w http.ResponseWriter, r *http.Request, sp sbPath) {
	var req namespaceRequest
	if !decodeBody(w, r, &req) {
		return
	}

	ns, created, err := h.sb.PutNamespace(r.Context(), sp.ref(), toNamespaceInput(&req))
	if err != nil {
		writeErr(w, err)
		return
	}

	// ARM PUT of a new resource returns 201 Created; an in-place update of an
	// existing one returns 200.
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}

	setAsyncOperation(w, r, sp.sub, ns.Location)
	azurearm.WriteJSON(w, status, toNamespaceResource(ns))
}

func toNamespaceInput(req *namespaceRequest) *mqdriver.AzureNamespaceInput {
	in := &mqdriver.AzureNamespaceInput{
		Location: req.Location, Tags: req.Tags, SKU: (*mqdriver.AzureNamespaceSKU)(req.SKU),
	}

	if req.Properties != nil {
		in.Settings = mqdriver.AzureNamespaceSettings(*req.Properties)
	}

	return in
}

// opStatusSegments is the locations/{loc}/operationStatuses/{id} tail of an
// operation-status URL.
const opStatusSegments = 4

// setAsyncOperation adds the Azure-AsyncOperation header a namespace
// createOrUpdate answers with. The namespace is ready as soon as the PUT
// returns, so the operation reports Succeeded on its first poll.
// https://learn.microsoft.com/rest/api/servicebus/controlplane-stable/namespaces/create-or-update
func setAsyncOperation(w http.ResponseWriter, r *http.Request, subscription, location string) {
	loc := strings.ToLower(strings.ReplaceAll(location, " ", ""))
	w.Header()["Azure-AsyncOperation"] = []string{
		azurearm.OperationStatusURL(r, subscription, providerName, loc, idgen.UUID()),
	}
	w.Header().Set("Retry-After", "0")
}

// isOpStatusPath reports whether the segments after the provider name are
// locations/{loc}/operationStatuses/{id}.
func isOpStatusPath(rest []string) bool {
	return len(rest) == opStatusSegments && strings.EqualFold(rest[0], "locations") &&
		strings.EqualFold(rest[2], "operationStatuses")
}

// serveOpStatus answers an operation-status poll. Every Service Bus operation
// finishes before its reply is sent, so a known operation has Succeeded.
func serveOpStatus(w http.ResponseWriter, r *http.Request, sp sbPath) {
	if r.Method != http.MethodGet {
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, map[string]string{
		"id":     r.URL.Path,
		"name":   sp.segs[3],
		"status": provisioningSucceeded,
	})
}

func (h *Handler) updateNamespace(w http.ResponseWriter, r *http.Request, sp sbPath) {
	var req namespaceRequest
	if !decodeBody(w, r, &req) {
		return
	}

	ns, err := h.sb.UpdateNamespace(r.Context(), sp.ref(), toNamespaceInput(&req))
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toNamespaceResource(ns))
}

// PurgeResourceGroup deletes the namespaces of a resource group, backing the
// resource-group cascade.
func (h *Handler) PurgeResourceGroup(ctx context.Context, subscription, resourceGroup string) error {
	return h.sb.PurgeResourceGroup(ctx, subscription, resourceGroup)
}

func (h *Handler) listNamespaces(w http.ResponseWriter, r *http.Request, sp sbPath) {
	namespaces, err := h.sb.ListNamespaces(r.Context(), sp.sub, sp.rg)
	if err != nil {
		writeErr(w, err)
		return
	}

	resources := make([]any, 0, len(namespaces))
	for i := range namespaces {
		resources = append(resources, toNamespaceResource(&namespaces[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, paginate(r, resources))
}

func (h *Handler) checkNameAvailability(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
		return
	}

	var req checkNameRequest
	if !decodeBody(w, r, &req) {
		return
	}

	got, err := h.sb.CheckNamespaceName(r.Context(), req.Name)
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, checkNameResult{
		NameAvailable: got.Available, Reason: got.Reason, Message: got.Message,
	})
}

func toNamespaceResource(ns *mqdriver.AzureNamespace) namespaceResource {
	created := ns.CreatedAt
	updated := ns.UpdatedAt
	sku := sbSKU(ns.SKU)

	return namespaceResource{
		ID: azurearm.BuildResourceID(ns.Subscription, ns.ResourceGroup,
			providerName, resourceType, ns.Name),
		Name:     ns.Name,
		Type:     providerName + "/Namespaces",
		Location: ns.Location,
		Tags:     ns.Tags,
		SKU:      &sku,
		SystemData: &systemData{
			CreatedAt:      &created,
			CreatedByType:  "Application",
			LastModifiedAt: &updated,
		},
		Properties: namespaceProperties{
			ProvisioningState:  provisioningSucceeded,
			Status:             statusActive,
			ServiceBusEndpoint: "https://" + ns.Name + sbHost + ":443/",
			MetricID:           ns.Subscription + ":" + ns.Name,
			CreatedAt:          &created,
			UpdatedAt:          &updated,
			MinimumTLSVersion:  ns.Settings.MinimumTLSVersion,

			PublicNetworkAccess:        ns.Settings.PublicNetworkAccess,
			DisableLocalAuth:           derefOr(ns.Settings.DisableLocalAuth, false),
			ZoneRedundant:              derefOr(ns.Settings.ZoneRedundant, false),
			PremiumMessagingPartitions: derefOr(ns.Settings.PremiumMessagingPartitions, 0),
		},
	}
}

// derefOr returns *p, or def when p is nil (premiumMessagingPartitions outside
// the Premium tier).
func derefOr[T any](p *T, def T) T {
	if p == nil {
		return def
	}

	return *p
}

// paginate returns the page of resources that starts at the request's $skip
// offset and holds at most $top entries (listPageSize when $top is absent).
// When more items remain it emits a nextLink (an absolute URL that repeats the
// request with $skip advanced and $top kept) that armservicebus pagers follow
// until the collection is exhausted.
// https://learn.microsoft.com/rest/api/servicebus/controlplane-stable/queues/list-by-namespace
func paginate(r *http.Request, resources []any) listResponse {
	skip := queryInt(r, skipParam, 0)
	if skip >= len(resources) {
		return listResponse{Value: []any{}}
	}

	end := skip + min(queryInt(r, topParam, listPageSize), maxTop)
	if end >= len(resources) {
		return listResponse{Value: resources[skip:]}
	}

	return listResponse{Value: resources[skip:end], NextLink: nextPageLink(r, end)}
}

// queryInt reads a non-negative integer query parameter ($skip) or a positive
// one ($top), falling back to def when it is missing or malformed.
func queryInt(r *http.Request, name string, def int) int {
	n, err := strconv.Atoi(r.URL.Query().Get(name))
	if err != nil || n < 0 || (n == 0 && name == topParam) {
		return def
	}

	return n
}

// nextPageLink builds the absolute URL that continues a listing at offset skip,
// preserving the request path and query (api-version included) and overriding
// $skip. armservicebus pagers GET this URL verbatim, so it must carry scheme and
// host: a server request URL has neither.
func nextPageLink(r *http.Request, skip int) string {
	next := *r.URL
	next.Host = r.Host

	next.Scheme = requestScheme(r)

	q := next.Query()
	q.Set(skipParam, strconv.Itoa(skip))
	next.RawQuery = q.Encode()

	return next.String()
}
