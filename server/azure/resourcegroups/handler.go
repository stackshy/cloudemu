// Package resourcegroups implements the Azure Resource Manager resource-group
// API.
//
// Every Azure resource lives in a resource group, so a caller creates one
// before anything else and deletes it last. Without the API the first step of
// any provisioning run fails and nothing behind it is reachable.
//
// The handler models the real lifecycle a client depends on: a create returns
// 201 (an update 200) and requires a location; lookups and updates are case-
// insensitive on the group name; PATCH merges tags; delete is an async
// long-running operation (202 + Location) the SDK polls; exportTemplate
// returns an ARM template skeleton; and moveResources / validateMoveResources
// re-scope resources into another group (see move.go).
package resourcegroups

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	azrg "github.com/stackshy/cloudemu/v2/providers/azure/resourcegroups"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/azure/resourcegraph"
	"github.com/stackshy/cloudemu/v2/server/azure/subscriptions"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
	"github.com/stackshy/cloudemu/v2/services/resourcegroups/driver"
)

// templateAPIVersion is the apiVersion stamped onto every resource entry in an
// exported template. Real ARM resolves this per resource type from the
// provider's registered API versions; the emulator has no such registry, so,
// mirroring the same fixed-apiVersion approach the VM capture template already
// uses (server/azure/virtualmachines/instances.go's captureResult), every
// entry gets one reasonable, recent Resource Manager API version rather than a
// second per-type table to maintain.
const templateAPIVersion = "2021-04-01"

const resourceGroupType = "Microsoft.Resources/resourceGroups"

// Path-segment counts for the routes this handler serves.
const (
	partsCollection = 3 // /subscriptions/{sub}/resourcegroups
	partsGroup      = 4 // /subscriptions/{sub}/resourcegroups/{name}
	partsExport     = 5 // /subscriptions/{sub}/resourcegroups/{name}/{exportTemplate|moveResources|validateMoveResources}
	partsOperation  = 4 // /subscriptions/{sub}/operationresults/{id}
)

// ResourceGroupPurger deletes every resource one service handler owns in a given
// resource group. It backs the resource-group cascade delete: an RG is a pure
// container, so deleting it must delete the resources created under it rather
// than leaving them as globally addressable orphans. A handler joins the
// cascade where server/azure lists it; the completeness tests there fail for a
// handler that implements it without joining, or that neither implements it nor
// has a recorded exemption.
type ResourceGroupPurger interface {
	PurgeResourceGroup(ctx context.Context, subscription, resourceGroup string) error
}

// PurgePhaser is the optional ordering hook for a ResourceGroupPurger. Purgers
// run in ascending phase order; a purger without the method runs at
// PhaseDefault.
type PurgePhaser interface {
	PurgePhase() int
}

// Purge phases. A consumer must be torn down before the resource it holds a
// reference to, otherwise the dependency guard on the referenced resource
// blocks its delete.
const (
	// PhaseCompute runs first: deleting VMs detaches their NICs and disks.
	PhaseCompute = 10
	// PhaseDefault is every purger that declares no phase.
	PhaseDefault = 50
	// PhaseNetworkConsumers holds load balancers, application gateways,
	// firewalls, bastion hosts and Front Door, which reference public IPs and
	// subnets.
	PhaseNetworkConsumers = 80
	// PhaseNetwork runs last: it releases public IPs and deletes virtual
	// networks, subnets and private DNS zones.
	PhaseNetwork = 90
)

// SortPurgers returns purgers stably sorted by PurgePhase. Ties keep the
// given order, so the result is deterministic.
func SortPurgers(purgers []ResourceGroupPurger) []ResourceGroupPurger {
	out := slices.Clone(purgers)

	sort.SliceStable(out, func(i, j int) bool { return purgePhase(out[i]) < purgePhase(out[j]) })

	return out
}

func purgePhase(p ResourceGroupPurger) int {
	if ph, ok := p.(PurgePhaser); ok {
		return ph.PurgePhase()
	}

	return PhaseDefault
}

// Backend is what the handler needs of the resource group provider: the group
// operations, and the lookups the server makes on other requests.
type Backend interface {
	driver.ResourceGroups
	driver.Membership
}

// Handler serves the resource-group collection and its members.
type Handler struct {
	// mu serializes a PATCH read-modify-write against other writes and guards
	// purgers.
	mu    sync.RWMutex
	store Backend
	// engine backs exportTemplate: the emulator tracks group membership by the
	// resource group segment already embedded in each resource's own id, so
	// enumerating "what's in this group" means walking the same cross-service
	// inventory Resource Graph and the generic resources listing already read
	// from. Nil disables exportTemplate's resource enumeration (it still
	// returns a valid, empty template): callers that don't wire discovery.
	engine *resourcediscovery.Engine
	// purgers cascade a resource-group delete into the resources it contains.
	purgers []ResourceGroupPurger
	// movers re-scope the resources a moveResources request lists into the
	// target group.
	movers []ResourceMover
	// moveObserver re-keys server-side state kept by resource id after a
	// resource moves. Nil skips it.
	moveObserver MoveObserver
	// locks are the management locks a move checks on its target group (and,
	// through it, the target subscription). Nil checks none.
	locks LockChecker
	// moveMu serializes move requests, so a move's check and re-scope see the
	// same inventory, and a group delete waits for a move in progress. Unlike
	// Azure, writes to resources inside the source and target groups are not
	// held off during a move; a move runs in memory and is over in
	// microseconds, and a write that does land in between can make a later
	// resource of the move fail, which leaves the move partial as a provider
	// failure does in Azure.
	moveMu sync.RWMutex
	// ops records the outcome of deletes for the Location poll.
	opsMu sync.Mutex
	ops   map[string]operation
	clock config.Clock
}

// New returns a resource-group handler. engine is the cross-service inventory
// engine exportTemplate enumerates a group's resources from; nil is accepted
// (exportTemplate then reports an empty resources[]). purgers cascade a group
// delete into the resources created under it; pass the per-service handlers
// that own resource-group-scoped resources.
func New(engine *resourcediscovery.Engine, purgers ...ResourceGroupPurger) *Handler {
	return NewWithStore(nil, engine, purgers...)
}

// NewWithStore is New backed by store, so groups live wherever store keeps
// them (the provider's snapshottable mock in a served emulator). A nil store
// gets a private in-memory one.
func NewWithStore(store Backend, engine *resourcediscovery.Engine, purgers ...ResourceGroupPurger) *Handler {
	if store == nil {
		store = azrg.New(nil)
	}

	return &Handler{store: store, engine: engine, purgers: purgers, ops: map[string]operation{}, clock: config.RealClock{}}
}

// SetPurgers replaces the purgers a group delete cascades into. The server
// calls it once every handler is registered, with SortPurgers' result.
func (h *Handler) SetPurgers(purgers []ResourceGroupPurger) {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.purgers = purgers
}

// routeKind classifies a resource-group request path.
type routeKind int

const (
	kindNone         routeKind = iota
	kindCollection             // /subscriptions/{sub}/resourcegroups
	kindGroup                  // /subscriptions/{sub}/resourcegroups/{name}
	kindExport                 // /subscriptions/{sub}/resourcegroups/{name}/exportTemplate
	kindOperation              // /subscriptions/{sub}/operationresults/{id}
	kindMove                   // /subscriptions/{sub}/resourcegroups/{name}/moveResources
	kindValidateMove           // /subscriptions/{sub}/resourcegroups/{name}/validateMoveResources
)

// parse classifies urlPath, case-insensitively on the collection segment
// because callers spell "resourceGroups" and "resourcegroups" both ways.
func parse(urlPath string) (kind routeKind, sub, name string) {
	parts := strings.Split(strings.Trim(urlPath, "/"), "/")
	if len(parts) < partsCollection || !strings.EqualFold(parts[0], "subscriptions") {
		return kindNone, "", ""
	}

	sub = parts[1]

	// Async operation-result poll for a resource-group delete.
	if len(parts) == partsOperation && strings.EqualFold(parts[2], "operationresults") {
		return kindOperation, sub, parts[3]
	}

	if !strings.EqualFold(parts[2], "resourcegroups") {
		return kindNone, "", ""
	}

	switch len(parts) {
	case partsCollection:
		return kindCollection, sub, ""
	case partsGroup:
		return kindGroup, sub, parts[3]
	case partsExport:
		return actionKind(parts[4]), sub, parts[3]
	}

	return kindNone, "", ""
}

// actionKind classifies the POST action segment after a resource group.
func actionKind(action string) routeKind {
	switch {
	case strings.EqualFold(action, "exportTemplate"):
		return kindExport
	case strings.EqualFold(action, "moveResources"):
		return kindMove
	case strings.EqualFold(action, "validateMoveResources"):
		return kindValidateMove
	}

	return kindNone
}

// Matches reports whether the handler serves r.
func (h *Handler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims accepts resource-group requests and the delete operation-result poll.
// A path that continues into /providers/... is a resource inside the group (and
// a .../resources path is the generic resources list); both belong elsewhere.
func (*Handler) claims(r *http.Request) bool {
	kind, _, _ := parse(r.URL.Path)

	return kind != kindNone
}

// Routes declares the resource group paths. Their keywords compare
// case-insensitively, so the route is a shape the router tries in declared
// order.
func (h *Handler) Routes() []server.Route {
	return []server.Route{{Service: "Microsoft.Resources", Owns: h.claims}}
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	kind, sub, name := parse(r.URL.Path)

	switch kind {
	case kindCollection:
		h.serveCollection(w, r, sub)
	case kindGroup:
		h.serveGroup(w, r, sub, name)
	case kindExport:
		h.serveExport(w, r, sub, name)
	case kindMove:
		h.serveMove(w, r, sub, name, true)
	case kindValidateMove:
		h.serveMove(w, r, sub, name, false)
	case kindOperation:
		// The operation (a delete or a move) already ran synchronously; the
		// poll is always terminal. A move's poll answers 204, as Azure
		// documents.
		h.pollOperation(w, sub, name)
	case kindNone:
		azurearm.WriteError(w, http.StatusNotFound, "NotFound", "unknown resource-group path")
	}
}

func (h *Handler) serveCollection(w http.ResponseWriter, r *http.Request, sub string) {
	if r.Method != http.MethodGet {
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
		return
	}

	h.list(w, r, sub)
}

func (h *Handler) serveGroup(w http.ResponseWriter, r *http.Request, sub, name string) {
	switch r.Method {
	case http.MethodPut:
		h.put(w, r, sub, name)
	case http.MethodPatch:
		h.patch(w, r, sub, name)
	case http.MethodGet:
		h.get(w, r, sub, name)
	case http.MethodHead:
		h.checkExistence(w, r, sub, name)
	case http.MethodDelete:
		h.remove(w, r, sub, name)
	default:
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
	}
}

func (h *Handler) put(w http.ResponseWriter, r *http.Request, sub, name string) {
	var body map[string]any
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	if !validGroupName(name) {
		azurearm.WriteError(w, http.StatusBadRequest, "InvalidResourceGroupName",
			"Resource group name '"+name+"' is invalid. The name must be 1 to 90 characters of "+
				"alphanumerics, underscores, hyphens, periods and parentheses, and cannot end with a period.")

		return
	}

	// A resource group requires a location that cannot be changed later; real
	// ARM rejects a create/update with no location.
	loc, _ := body["location"].(string)
	if strings.TrimSpace(loc) == "" {
		azurearm.WriteError(w, http.StatusBadRequest, "LocationRequired",
			"The location property is required for this definition.")

		return
	}

	if !subscriptions.IsRegion(loc) {
		azurearm.WriteError(w, http.StatusBadRequest, "LocationNotAvailableForResourceGroup",
			"The provided location '"+loc+"' is not available for resource group. "+
				"List of available regions can be found at the locations API.")

		return
	}

	group := map[string]any{
		"id":         azureGroupID(sub, name),
		"name":       name,
		"type":       resourceGroupType,
		"location":   subscriptions.CanonicalLocation(loc),
		"properties": map[string]any{"provisioningState": "Succeeded"},
	}

	if tags, ok := body["tags"]; ok {
		group["tags"] = tags
	}

	if mb, ok := body["managedBy"].(string); ok && mb != "" {
		group["managedBy"] = mb
	}

	existed, oldLoc, err := h.putGroup(r.Context(), sub, name, group)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	if oldLoc != "" {
		azurearm.WriteError(w, http.StatusConflict, "InvalidResourceGroupLocation",
			"Invalid resource group location '"+loc+"'. The Resource group already exists in location '"+oldLoc+"'.")

		return
	}

	status := http.StatusCreated
	if existed {
		status = http.StatusOK
	}

	azurearm.WriteJSON(w, status, group)
}

func (h *Handler) patch(w http.ResponseWriter, r *http.Request, sub, name string) {
	var body map[string]any
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	// PATCH replaces the tags and managedBy fields when supplied and leaves the
	// rest (location, provisioningState) untouched.
	changes := map[string]any{}

	if tags, present := body["tags"]; present {
		changes["tags"] = tags
	}

	if mb, present := body["managedBy"].(string); present {
		changes["managedBy"] = mb
	}

	group, err := h.store.UpdateResourceGroup(r.Context(), sub, name, changes)
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, group)
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request, sub, name string) {
	group, err := h.store.GetResourceGroup(r.Context(), sub, name)
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, group)
}

// writeErr writes a driver error. A missing group has its own ARM code.
func writeErr(w http.ResponseWriter, err error) {
	if cerrors.IsNotFound(err) {
		azurearm.WriteError(w, http.StatusNotFound, "ResourceGroupNotFound", cerrors.Message(err))
		return
	}

	azurearm.WriteCErr(w, err)
}

// checkExistence answers a HEAD request (armresources'
// ResourceGroupsClient.CheckExistence): real ARM replies 204 with no body
// when the group exists and 404 with no body otherwise: the SDK's response
// handler only accepts those two codes and errors on any other status,
// including a 200 carrying a JSON body.
func (h *Handler) checkExistence(w http.ResponseWriter, r *http.Request, sub, name string) {
	exists, err := h.store.CheckResourceGroupExistence(r.Context(), sub, name)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	if !exists {
		w.WriteHeader(http.StatusNotFound)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request, sub string) {
	all, err := h.store.ListResourceGroups(r.Context(), sub)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	groups := filterByTag(all, r.URL.Query().Get("$filter"))
	page, next := azurearm.Paginate(r, groups, azurearm.DefaultPageSize)

	resp := map[string]any{"value": page}
	if next != "" {
		resp["nextLink"] = next
	}

	azurearm.WriteJSON(w, http.StatusOK, resp)
}

func (h *Handler) remove(w http.ResponseWriter, r *http.Request, sub, name string) {
	// A delete waits for a move in progress, and a move waits for the delete,
	// the way Azure locks both groups for a move: otherwise a resource could
	// be moved into a group being deleted and outlive it.
	h.moveMu.RLock()
	defer h.moveMu.RUnlock()

	h.mu.Lock()
	group, _ := h.store.Get(sub, name)
	existed, err := h.store.DeleteResourceGroup(r.Context(), sub, name)
	h.mu.Unlock()

	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	// Real ARM answers a delete of a group that does not exist with 404
	// ResourceGroupNotFound (az group delete fails with it); the SDK delete
	// poller surfaces that as an error.
	if !existed {
		azurearm.WriteError(w, http.StatusNotFound, "ResourceGroupNotFound",
			"Resource group '"+name+"' could not be found.")

		return
	}

	// Cascade: a resource group is a container, so deleting it deletes every
	// resource created under it. Each purger tears down its own service's
	// resources in this group. A purger that fails does not stop the others, and
	// the failure is reported on the operation poll.
	op := operation{status: http.StatusOK}

	if err := h.cascade(r.Context(), sub, name); err != nil {
		// Real ARM rolls the group back when part of it could not be deleted.
		h.mu.Lock()
		h.store.Put(sub, name, group)
		h.mu.Unlock()

		op.code = codeDeletionBlocked
		op.message = "Deletion of resource group '" + name + "' failed as resources in it could not be deleted: " +
			err.Error() + ". The provisioning state of the resource group will be rolled back."
	}

	h.recordOp(sub, strings.ToLower(name), op)

	// Real ARM deletes a resource group asynchronously: 202 with a Location the
	// SDK polls until it returns a terminal status. The delete already ran in
	// memory, so the poll endpoint reports the outcome immediately.
	w.Header().Set("Location", absoluteURL(r, "/subscriptions/"+sub+"/operationresults/"+strings.ToLower(name)))
	w.Header().Set("Retry-After", "0")
	w.WriteHeader(http.StatusAccepted)
}

// cascade fans a resource-group delete out to every registered purger so the
// resources created under the group are torn down with it. Every purger runs
// even when an earlier one fails; the errors are joined.
//
// Known limit: the delete is not transactional. A purger has no dry run, so
// there is no way to ask all of them "would you block?" before any resource is
// removed, and adding one means widening every ResourceGroupPurger (over two
// hundred of them). When a purger fails, the group record is restored and the
// operation reports ResourceGroupDeletionBlocked, but resources removed by the
// purgers that ran before it stay removed, as with a real partial teardown. The
// management-lock gate runs before dispatch and is the one blocker checked
// before anything is deleted.
func (h *Handler) cascade(ctx context.Context, sub, name string) error {
	h.mu.RLock()
	purgers := h.purgers
	h.mu.RUnlock()

	var errs []error

	for _, p := range purgers {
		if err := p.PurgeResourceGroup(ctx, sub, name); err != nil {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

// exportTemplateRequest is the exportTemplate POST body: see
// https://learn.microsoft.com/en-us/rest/api/resources/resource-groups/export-template
// ("ExportTemplateRequest"). Resources is an allowlist of resource IDs to
// export, or a single "*" entry for the whole group; Options is a CSV of
// parameterization flags this emulator does not act on (the export already
// bakes in literal names rather than parameterizing them).
type exportTemplateRequest struct {
	Resources []string `json:"resources"`
	Options   string   `json:"options"`
}

func (h *Handler) serveExport(w http.ResponseWriter, r *http.Request, sub, name string) {
	if r.Method != http.MethodPost {
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "POST required")
		return
	}

	if !h.store.Exists(sub, name) {
		azurearm.WriteError(w, http.StatusNotFound, "ResourceGroupNotFound",
			"Resource group '"+name+"' could not be found.")

		return
	}

	req := decodeExportRequest(r)

	resources, err := h.exportResources(r.Context(), name, req.Resources)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, map[string]any{
		"template": map[string]any{
			"$schema":        "https://schema.management.azure.com/schemas/2015-01-01/deploymentTemplate.json#",
			"contentVersion": "1.0.0.0",
			"parameters":     map[string]any{},
			"variables":      map[string]any{},
			"resources":      resources,
			"outputs":        map[string]any{},
		},
	})
}

// decodeExportRequest best-effort decodes the exportTemplate POST body. Both
// fields are optional per the ARM contract (a bare POST with no body is a
// valid "export everything" request), so a missing or malformed body is
// treated as no filter rather than failing the request.
func decodeExportRequest(r *http.Request) exportTemplateRequest {
	var req exportTemplateRequest
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}

	return req
}

// exportResources enumerates the resources belonging to group, rendered as
// ARM template resource entries. The emulator has no dedicated group-
// membership store: group ownership is read off the same resource-group
// segment already embedded in every resource's id, via the cross-service
// discovery engine that Resource Graph and the generic resources listing
// (GET .../resourceGroups/{rg}/resources) already read from, so exportTemplate
// stays consistent with what those two report the group contains. A nil
// engine (discovery not wired) yields an empty slice, matching the previous
// always-empty behavior for callers who don't opt in to discovery.
func (h *Handler) exportResources(ctx context.Context, group string, filter []string) ([]map[string]any, error) {
	out := []map[string]any{}

	if h.engine == nil {
		return out, nil
	}

	all, err := h.engine.ListAll(ctx)
	if err != nil {
		return nil, err
	}

	byID := !wantsAllResources(filter)

	for i := range all {
		res := &all[i]
		if !strings.EqualFold(resourcegraph.ResourceGroupOf(res.ARN), group) {
			continue
		}

		if byID && !containsFold(filter, res.ARN) {
			continue
		}

		out = append(out, exportResourceEntry(res))
	}

	return out, nil
}

// wantsAllResources reports whether an exportTemplate request's resources
// filter selects the whole group: no filter was supplied, or it names the "*"
// wildcard the ARM contract documents for "export everything".
func wantsAllResources(resources []string) bool {
	if len(resources) == 0 {
		return true
	}

	for _, id := range resources {
		if id == "*" {
			return true
		}
	}

	return false
}

// containsFold reports whether want is present in list, case-insensitively:
// ARM resource IDs are case-insensitive.
func containsFold(list []string, want string) bool {
	for _, s := range list {
		if strings.EqualFold(s, want) {
			return true
		}
	}

	return false
}

// exportResourceEntry renders one discovered resource as an ARM template
// resource entry: type + apiVersion + name + location + properties, the
// fields every real exportTemplate response carries (id/subscriptionId are
// not part of a template resource: a template is meant to be redeployable
// under any subscription/resource group). properties defaults to an empty
// object rather than being omitted, matching the shape of a real response.
func exportResourceEntry(r *resourcediscovery.Resource) map[string]any {
	entry := map[string]any{
		"type":       resourcegraph.AzureType(r.Service, r.Type),
		"apiVersion": templateAPIVersion,
		"name":       r.ID,
		"properties": map[string]any{},
	}

	if r.Region != "" {
		entry["location"] = r.Region
	}

	if len(r.Properties) > 0 {
		entry["properties"] = r.Properties
	}

	// Drop the internal "cloudemu:" ARM-bookkeeping tags so the exported template
	// carries only real user tags, matching what Resource Graph renders.
	if tags := resourcegraph.StripInternalTags(r.Tags); len(tags) > 0 {
		entry["tags"] = tags
	}

	return entry
}

// putGroup writes the group and reports whether a group of that name already
// existed (an update rather than a create). When the existing group lives in a
// different location nothing is written and conflictLoc is that location.
func (h *Handler) putGroup(ctx context.Context, sub, name string, group map[string]any) (existed bool, conflictLoc string, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if cur, ok := h.store.Get(sub, name); ok {
		curLoc, _ := cur["location"].(string)
		newLoc, _ := group["location"].(string)

		if subscriptions.NormalizeLocation(curLoc) != subscriptions.NormalizeLocation(newLoc) {
			return true, curLoc, nil
		}

		// The location is fixed at creation; keep the stored spelling.
		group["location"] = curLoc
	}

	existed, err = h.store.CreateOrUpdateResourceGroup(ctx, sub, name, group)

	return existed, "", err
}

var (
	groupNameRe = regexp.MustCompile(`^[\p{L}\p{N}_.()-]{1,90}$`)
	tagFilterRe = regexp.MustCompile(`^\s*tagName\s+eq\s+'([^']*)'(?:\s+and\s+tagValue\s+eq\s+'([^']*)')?\s*$`)
)

// validGroupName reports whether name is a legal resource group name: 1 to 90
// letters, digits, underscores, hyphens, periods or parentheses, not ending in
// a period.
func validGroupName(name string) bool {
	return groupNameRe.MatchString(name) && !strings.HasSuffix(name, ".")
}

// filterByTag applies the list $filter "tagName eq 'k' [and tagValue eq 'v']".
// An empty or unrecognized filter returns groups unchanged.
func filterByTag(groups []map[string]any, filter string) []map[string]any {
	m := tagFilterRe.FindStringSubmatch(filter)
	if m == nil {
		return groups
	}

	hasValue := strings.Contains(filter, "tagValue")
	out := make([]map[string]any, 0, len(groups))

	for _, g := range groups {
		if v, ok := tagValue(g["tags"], m[1]); ok && (!hasValue || v == m[2]) {
			out = append(out, g)
		}
	}

	return out
}

func tagValue(tags any, key string) (string, bool) {
	switch t := tags.(type) {
	case map[string]any:
		v, ok := t[key]
		s, _ := v.(string)

		return s, ok
	case map[string]string:
		v, ok := t[key]

		return v, ok
	}

	return "", false
}

// Exists reports whether a resource group of the given name exists in the
// subscription, case-insensitively as ARM resolves it.
func (h *Handler) Exists(sub, name string) bool {
	return h.store.Exists(sub, name)
}

// Tags returns the tag set of every group in subscription sub that has tags.
func (h *Handler) Tags(sub string) []map[string]string {
	var out []map[string]string

	for _, g := range h.store.List(sub) {
		tags := map[string]string{}

		switch raw := g["tags"].(type) {
		case map[string]string:
			maps.Copy(tags, raw)
		case map[string]any:
			for k, v := range raw {
				if s, ok := v.(string); ok {
					tags[k] = s
				}
			}
		}

		if len(tags) > 0 {
			out = append(out, tags)
		}
	}

	return out
}

func azureGroupID(sub, name string) string {
	return "/subscriptions/" + sub + "/resourceGroups/" + name
}

// absoluteURL builds an absolute URL for path from the incoming request, so a
// Location header the SDK poller follows resolves correctly.
func absoluteURL(r *http.Request, path string) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}

	return scheme + "://" + r.Host + path
}
