package servicebus

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func (h *Handler) serveNamespace(w http.ResponseWriter, r *http.Request, sp sbPath) {
	switch r.Method {
	case http.MethodPut:
		h.createNamespace(w, r, sp)
	case http.MethodPatch:
		h.updateNamespace(w, r, sp)
	case http.MethodGet:
		h.getNamespace(w, sp)
	case http.MethodDelete:
		h.deleteNamespace(w, sp)
	default:
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
	}
}

func (h *Handler) createNamespace(w http.ResponseWriter, r *http.Request, sp sbPath) {
	if !validNamespaceName(sp.namespace) {
		azurearm.WriteError(w, http.StatusBadRequest, tierErrorCode, invalidNamespaceMsg)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	var req createNamespaceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && err != io.EOF {
		azurearm.WriteError(w, http.StatusBadRequest, "InvalidRequestContent", err.Error())
		return
	}

	location := req.Location
	if location == "" {
		location = "eastus"
	}

	settings := namespaceSettings{}
	settings.merge(req.Properties)

	sku, settings, err := resolveNamespace(req.SKU, settings)
	if err != nil {
		writeRequestError(w, err)
		return
	}

	now := time.Now().UTC()

	h.mu.Lock()

	ns, existed := h.namespaces.Get(nsKey(sp.namespace))
	if existed && (!strings.EqualFold(ns.Subscription, sp.sub) || !strings.EqualFold(ns.ResourceGroup, sp.rg)) {
		h.mu.Unlock()
		writeNamespaceNameTaken(w, sp.namespace)

		return
	}

	if existed {
		if err := checkSKUChange(ns.SKU.Name, sku.Name); err != nil {
			h.mu.Unlock()
			writeRequestError(w, err)

			return
		}
	}

	if !existed {
		ns = &namespaceState{
			Name:          sp.namespace,
			Subscription:  sp.sub,
			ResourceGroup: sp.rg,
			CreatedAt:     now,
			Queues:        map[string]*queueRecord{},
			Topics:        map[string]*topicRecord{},
			AuthRules:     map[string]*authRuleRecord{},
		}
		ns.AuthRules[defaultRootRuleName] = newRootAuthRule()
	}

	ns.Location = location
	ns.Tags = maps.Clone(req.Tags)
	ns.SKU = sku
	ns.Settings = settings
	ns.UpdatedAt = now
	h.namespaces.Set(nsKey(sp.namespace), ns)

	resource := toNamespaceResource(ns)
	h.mu.Unlock()

	// ARM PUT of a new resource returns 201 Created; an in-place update of an
	// existing one returns 200.
	status := http.StatusCreated
	if existed {
		status = http.StatusOK
	}

	setAsyncOperation(w, r, sp.sub, location)
	azurearm.WriteJSON(w, status, resource)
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
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	var req updateNamespaceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && err != io.EOF {
		azurearm.WriteError(w, http.StatusBadRequest, "InvalidRequestContent", err.Error())
		return
	}

	h.mu.Lock()

	ns, ok := h.getNS(sp)
	if !ok {
		h.mu.Unlock()
		writeNSNotFound(w, sp.namespace)

		return
	}

	oldTier := ns.SKU.Name

	skuIn := &ns.SKU
	if req.SKU != nil {
		skuIn = req.SKU
	}

	settings := ns.Settings
	settings.merge(req.Properties)

	sku, settings, err := resolveNamespace(skuIn, settings)
	if err == nil {
		err = checkSKUChange(oldTier, sku.Name)
	}

	if err != nil {
		h.mu.Unlock()
		writeRequestError(w, err)

		return
	}

	if req.Location != "" {
		ns.Location = req.Location
	}

	if req.Tags != nil {
		ns.Tags = maps.Clone(req.Tags)
	}

	ns.SKU = sku
	ns.Settings = settings

	ns.UpdatedAt = time.Now().UTC()
	resource := toNamespaceResource(ns)
	h.mu.Unlock()

	azurearm.WriteJSON(w, http.StatusOK, resource)
}

func (h *Handler) getNamespace(w http.ResponseWriter, sp sbPath) {
	h.mu.RLock()

	ns, ok := h.getNS(sp)
	if !ok {
		h.mu.RUnlock()
		writeNSNotFound(w, sp.namespace)

		return
	}

	resource := toNamespaceResource(ns)
	h.mu.RUnlock()

	azurearm.WriteJSON(w, http.StatusOK, resource)
}

func (h *Handler) deleteNamespace(w http.ResponseWriter, sp sbPath) {
	h.mu.Lock()

	ns, ok := h.getNS(sp)
	if !ok {
		h.mu.Unlock()
		// A delete of a non-existent namespace returns 204 No Content in ARM.
		w.WriteHeader(http.StatusNoContent)

		return
	}

	urls := h.dropNamespaceLocked(nsKey(sp.namespace), ns)
	h.mu.Unlock()

	for _, u := range urls {
		h.deleteBackingQueue(u)
	}

	w.WriteHeader(http.StatusOK)
}

// PurgeResourceGroup deletes every namespace recorded under the resource
// group, with its queues, topics, subscriptions, rules and authorization rules
// and their message stores, backing the resource-group cascade.
func (h *Handler) PurgeResourceGroup(_ context.Context, subscription, resourceGroup string) error {
	h.mu.Lock()

	var urls []string

	for _, key := range h.namespaces.Keys() {
		ns, ok := h.namespaces.Get(key)
		if !ok {
			continue
		}

		sc := scope.Scope{Subscription: ns.Subscription, ResourceGroup: ns.ResourceGroup}
		if sc.InResourceGroup(subscription, resourceGroup) {
			urls = append(urls, h.dropNamespaceLocked(key, ns)...)
		}
	}

	h.mu.Unlock()

	for _, u := range urls {
		h.deleteBackingQueue(u)
	}

	return nil
}

// dropNamespaceLocked removes a namespace and returns the message stores (and
// paired dead-letter stores) of every child queue and subscription, for the
// caller to drop once the lock is released. The caller holds h.mu.
func (h *Handler) dropNamespaceLocked(key string, ns *namespaceState) []string {
	urls := make([]string, 0, len(ns.Queues))
	for _, q := range ns.Queues {
		urls = append(urls, q.DriverURL, q.DLQURL)
	}

	for _, t := range ns.Topics {
		for _, s := range t.Subs {
			urls = append(urls, s.DriverURL, s.DLQURL)
		}
	}

	h.namespaces.Delete(key)

	return urls
}

func (h *Handler) listNamespaces(w http.ResponseWriter, r *http.Request, sp sbPath) {
	h.mu.RLock()

	resources := make([]any, 0)

	for _, ns := range h.namespaces.SortedValues() {
		if !strings.EqualFold(ns.Subscription, sp.sub) {
			continue
		}

		if sp.rg != "" && !strings.EqualFold(ns.ResourceGroup, sp.rg) {
			continue
		}

		resources = append(resources, toNamespaceResource(ns))
	}

	h.mu.RUnlock()

	azurearm.WriteJSON(w, http.StatusOK, paginate(r, resources))
}

func (h *Handler) checkNameAvailability(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	var req checkNameRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && err != io.EOF {
		azurearm.WriteError(w, http.StatusBadRequest, "InvalidRequestContent", err.Error())
		return
	}

	h.mu.RLock()
	_, taken := h.namespaces.Get(nsKey(req.Name))
	h.mu.RUnlock()

	result := checkNameResult{NameAvailable: true, Reason: "None"}

	switch {
	case !validNamespaceName(req.Name):
		result.NameAvailable = false
		result.Reason = "InvalidName"
		result.Message = invalidNamespaceMsg
	case taken:
		result.NameAvailable = false
		result.Reason = "NameInUse"
		result.Message = "The specified name is already in use."
	}

	azurearm.WriteJSON(w, http.StatusOK, result)
}

func newRootAuthRule() *authRuleRecord {
	return &authRuleRecord{
		Name:         defaultRootRuleName,
		Rights:       []string{"Listen", "Send", "Manage"},
		PrimaryKey:   generateKey(),
		SecondaryKey: generateKey(),
	}
}

func toNamespaceResource(ns *namespaceState) namespaceResource {
	created := ns.CreatedAt
	updated := ns.UpdatedAt
	sku := ns.SKU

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
			Status:             "Active",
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

// derefOr returns *p, or def when p is nil (a namespace restored from a
// snapshot taken before the setting existed).
func derefOr[T any](p *T, def T) T {
	if p == nil {
		return def
	}

	return *p
}

func writeNSNotFound(w http.ResponseWriter, name string) {
	azurearm.WriteError(w, http.StatusNotFound, "ResourceNotFound",
		"namespace not found: "+name)
}

// writeNamespaceNameTaken answers a PUT for a namespace name another resource
// group or subscription already owns. Namespace names are global DNS labels,
// so real Azure rejects the PUT with 409 Conflict instead of touching the
// existing namespace.
func writeNamespaceNameTaken(w http.ResponseWriter, name string) {
	azurearm.WriteError(w, http.StatusConflict, "Conflict",
		"Namespace name '"+name+"' is not available. The specified name is already in use.")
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
