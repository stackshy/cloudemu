// Package virtualmachines serves Azure ARM Microsoft.Compute/virtualMachines
// requests against a CloudEmu compute driver. Real azure-sdk-for-go clients
// configured with a custom endpoint hit this handler the same way they hit
// management.azure.com.
//
// Supported operations (instance lifecycle parity with AWS EC2):
//
//	PUT    .../virtualMachines/{name}        : CreateOrUpdate
//	PATCH  .../virtualMachines/{name}        : Update (merge-patch; dataDisks attach/detach)
//	GET    .../virtualMachines/{name}        : Get
//	GET    .../virtualMachines               : List in resource group
//	GET    .../providers/.../virtualMachines : List in subscription
//	DELETE .../virtualMachines/{name}        : Delete
//	POST   .../virtualMachines/{name}/start  : Start
//	POST   .../virtualMachines/{name}/powerOff : Stop
//	POST   .../virtualMachines/{name}/restart : Restart
//	POST   .../virtualMachines/{name}/redeploy : Redeploy (power-cycle to a new host)
//	POST   .../virtualMachines/{name}/reimage  : Reimage (reset OS disk; VM ends running)
//	POST   .../virtualMachines/{name}/retrieveBootDiagnosticsData : boot-diagnostics URIs
//	GET    .../virtualMachines/{name}/bootDiagnostics/serialConsoleLog : serial-log bytes
//
// Remaining less-used operations return 501 Not Implemented.
package virtualmachines

import (
	"net/http"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// providerName is the ARM provider this handler serves.
const providerName = "Microsoft.Compute"

// resourceType is the ARM resource type this handler serves.
const resourceType = "virtualMachines"

// resourceTypeScaleSets is the ARM resource type for VM Scale Sets, served by
// the same handler when the backing driver exposes scale-set methods.
const resourceTypeScaleSets = "virtualMachineScaleSets"

// resourceTypeLocations is the resource type used for async operation
// status endpoints (Microsoft.Compute/locations/{loc}/operationStatuses/{id}).
const resourceTypeLocations = "locations"

// resourceTypeSKUs is the subscription-scoped Microsoft.Compute/skus listing.
const resourceTypeSKUs = "skus"

// Power-action verbs shared by the single-VM sub-resource dispatch and the
// whole-VMSS power dispatch. Compared case-insensitively (ARM action segments
// arrive as e.g. "powerOff").
const (
	actionStart      = "start"
	actionPowerOff   = "poweroff"
	actionDeallocate = "deallocate"
	actionRestart    = "restart"
	actionReimage    = "reimage"
	actionRedeploy   = "redeploy"
)

// Handler serves ARM JSON requests for Microsoft.Compute/virtualMachines.
type Handler struct {
	compute computedriver.Compute
	// net is the networking driver used to validate that a VM's networkProfile
	// references an existing NIC. It is optional: a nil net (or one that does
	// not implement AzureNetworkInterfaces) skips the existence check.
	net netdriver.Networking
	// keyVault validates a disk encryption set's key vault and key. It is
	// optional: nil skips the check.
	keyVault secretsdriver.Secrets
}

// SetKeyVault wires the Key Vault driver a disk encryption set's activeKey is
// validated against. Without it the key reference is stored unchecked.
func (h *Handler) SetKeyVault(kv secretsdriver.Secrets) { h.keyVault = kv }

// New returns a virtualMachines handler backed by c. net is the networking
// driver used to validate networkProfile NIC references; pass nil to disable
// the check (e.g. when no networking driver is wired).
func New(c computedriver.Compute, net netdriver.Networking) *Handler {
	return &Handler{compute: c, net: net}
}

// Matches reports whether the handler serves r.
func (h *Handler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims returns true for ARM URLs targeting Microsoft.Compute/virtualMachines
// or our async-operation status endpoints.
func (*Handler) claims(r *http.Request) bool {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		return false
	}

	if rp.Provider != providerName {
		return false
	}

	switch rp.ResourceType {
	case resourceType, resourceTypeScaleSets, resourceTypeLocations, resourceTypeAvailabilitySets,
		resourceTypeProximityPlacementGroups, resourceTypeDiskEncryptionSets, resourceTypeSKUs,
		resourceTypeHostGroups, resourceTypeCapacityReservationGroups, resourceTypeGalleries:
		return true
	}

	return false
}

// Routes declares the ARM resource types the handler serves.
func (h *Handler) Routes() []server.Route {
	return server.ARMRoutes(providerName, h.claims,
		resourceType,
		resourceTypeScaleSets,
		resourceTypeLocations,
		resourceTypeAvailabilitySets,
		resourceTypeProximityPlacementGroups,
		resourceTypeDiskEncryptionSets,
		resourceTypeSKUs,
		resourceTypeHostGroups,
		resourceTypeCapacityReservationGroups,
		resourceTypeGalleries,
	)
}

// ServeHTTP routes the request to the matching operation. Unrecognized
// combinations of (method, sub-resource) return 501 so misuse is visible
// rather than swallowed.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		azurearm.WriteError(w, http.StatusBadRequest, "InvalidPath", "malformed ARM path")
		return
	}

	if rp.ResourceType == resourceTypeLocations {
		serveLocation(w, r, rp)
		return
	}

	if rp.ResourceType == resourceTypeSKUs {
		serveSKUs(w, r)
		return
	}

	if rp.ResourceType == resourceTypeScaleSets {
		h.serveScaleSet(w, r, rp)
		return
	}

	switch rp.ResourceType {
	case resourceTypeAvailabilitySets:
		h.serveAvailabilitySet(w, r, rp)
		return
	case resourceTypeProximityPlacementGroups:
		h.serveProximityPlacementGroup(w, r, rp)
		return
	case resourceTypeDiskEncryptionSets:
		h.serveDiskEncryptionSet(w, r, rp)
		return
	case resourceTypeHostGroups:
		h.serveHostGroup(w, r, rp)
		return
	case resourceTypeCapacityReservationGroups:
		h.serveCapacityReservationGroup(w, r, rp)
		return
	case resourceTypeGalleries:
		h.serveGallery(w, r, rp)
		return
	}

	switch {
	case rp.SubResource != "":
		h.serveAction(w, r, rp)
	case rp.ResourceName != "":
		h.serveResource(w, r, rp)
	default:
		h.serveCollection(w, r, rp)
	}
}

// serveLocation routes the Microsoft.Compute/locations/{l}/... endpoints:
// async operation status/results, the per-location vmSizes listing and the
// marketplace VM image catalog.
//
//nolint:gocritic // rp is a request-scoped value
func serveLocation(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	switch strings.ToLower(rp.SubResource) {
	case "operationstatuses":
		serveOperationStatus(w, r, rp)
	case resultSegment:
		serveOperationResult(w, rp.SubResourceName)
	case "vmsizes":
		serveLocationVMSizes(w, r)
	case "publishers":
		serveImageCatalog(w, r, rp.Subscription, rp.ResourceName, catalogSegments(r.URL.Path))
	default:
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
	}
}

// catalogSegments returns the path segments following ".../publishers".
func catalogSegments(urlPath string) []string {
	parts := strings.Split(strings.Trim(urlPath, "/"), "/")

	for i, p := range parts {
		if strings.EqualFold(p, "publishers") {
			return parts[i+1:]
		}
	}

	return nil
}

// serveOperationStatus answers the async-operation polling endpoint that the
// Azure SDK hits after we 202-Accepted a long-running op. Since our backing
// driver is synchronous, we always return Succeeded, and the operation ended
// when it was issued. The issue time comes from the operation registry; a poll
// that did not go through it carries no times.
//
//nolint:gocritic // rp is a request-scoped value
func serveOperationStatus(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	if r.Method != http.MethodGet {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	body := map[string]string{"name": rp.SubResourceName, "status": provisioningSucceeded}

	if start, ok := azurearm.OperationStart(r.Context()); ok {
		body["startTime"] = start.UTC().Format(time.RFC3339)
		body["endTime"] = body["startTime"]
	}

	azurearm.WriteJSON(w, http.StatusOK, body)
}

//nolint:gocritic // rp travels through the dispatch chain once per request
func (h *Handler) serveResource(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	switch r.Method {
	case http.MethodPut:
		h.createOrUpdate(w, r, rp)
	case http.MethodPatch:
		h.update(w, r, rp)
	case http.MethodGet:
		h.get(w, r, rp)
	case http.MethodDelete:
		h.delete(w, r, rp)
	default:
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
	}
}

//nolint:gocritic // rp travels through the dispatch chain once per request
func (h *Handler) serveCollection(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	if r.Method == http.MethodGet {
		h.list(w, r, rp)
		return
	}

	writeNotImplemented(w, r.Method+" "+r.URL.Path)
}

//nolint:gocritic // rp travels through the dispatch chain once per request
func (h *Handler) serveAction(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	if strings.EqualFold(rp.SubResource, subExtensions) {
		h.serveExtensions(w, r, rp)
		return
	}

	// Boot-diagnostics serial-log download is a GET sub-path, unlike the POST
	// lifecycle/retrieve actions.
	if strings.EqualFold(rp.SubResource, "bootDiagnostics") {
		h.serveBootDiagnostics(w, r, rp)
		return
	}

	if strings.EqualFold(rp.SubResource, "vmSizes") {
		if r.Method != http.MethodGet {
			writeNotImplemented(w, r.Method+" "+r.URL.Path)
			return
		}

		h.vmSizes(w, r, rp)

		return
	}

	// instanceView is a GET sub-resource, not a POST action.
	if strings.EqualFold(rp.SubResource, "instanceView") {
		if r.Method != http.MethodGet {
			writeNotImplemented(w, r.Method+" "+r.URL.Path)
			return
		}

		h.instanceView(w, r, rp)

		return
	}

	if r.Method != http.MethodPost {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	h.servePostAction(w, r, rp)
}

// servePostAction dispatches the POST sub-resource actions on a named VM.
//
//nolint:gocritic // rp travels through the dispatch chain once per request
func (h *Handler) servePostAction(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	switch strings.ToLower(rp.SubResource) {
	case actionStart:
		h.start(w, r, rp)
	case actionPowerOff:
		h.powerOff(w, r, rp)
	case actionDeallocate:
		h.deallocate(w, r, rp)
	case actionRestart:
		h.restart(w, r, rp)
	case actionRedeploy:
		h.redeploy(w, r, rp)
	case actionReimage:
		h.reimage(w, r, rp)
	case "generalize":
		h.generalize(w, r, rp)
	case "capture":
		h.capture(w, r, rp)
	case "retrievebootdiagnosticsdata":
		h.retrieveBootDiagnosticsData(w, r, rp)
	default:
		h.serveGuestAction(w, r, rp)
	}
}

// serveGuestAction dispatches the guest-agent and maintenance POST actions.
//
//nolint:gocritic // rp travels through the dispatch chain once per request
func (h *Handler) serveGuestAction(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	switch strings.ToLower(rp.SubResource) {
	case "runcommand":
		h.runCommand(w, r, rp)
	case "reapply":
		h.reapply(w, r, rp)
	case "assesspatches":
		h.assessPatches(w, r, rp)
	case "simulateeviction":
		h.simulateEviction(w, r, rp)
	default:
		writeNotImplemented(w, "action: "+rp.SubResource)
	}
}

// serveBootDiagnostics serves the serial-log blob download that
// retrieveBootDiagnosticsData points its serialConsoleLogBlobUri at.
//
//nolint:gocritic // rp travels through the dispatch chain once per request
func (h *Handler) serveBootDiagnostics(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	if r.Method == http.MethodGet && strings.EqualFold(rp.SubResourceName, "serialConsoleLog") {
		h.serialConsoleLog(w, r, rp)
		return
	}

	writeNotImplemented(w, r.Method+" "+r.URL.Path)
}

func writeNotImplemented(w http.ResponseWriter, what string) {
	azurearm.WriteError(w, http.StatusNotImplemented, "NotImplemented", "not implemented: "+what)
}
