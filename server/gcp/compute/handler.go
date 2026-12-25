// Package compute serves GCP Compute Engine REST API requests against a
// CloudEmu compute driver. Real cloud.google.com/go/compute clients
// configured with a custom endpoint hit this handler the same way they hit
// compute.googleapis.com.
//
// Supported operations (instance lifecycle parity with AWS EC2):
//
//	POST   /compute/v1/projects/{p}/zones/{z}/instances              : insert
//	PUT    /compute/v1/projects/{p}/zones/{z}/instances/{name}       : update
//	GET    /compute/v1/projects/{p}/zones/{z}/instances/{name}       : get
//	GET    /compute/v1/projects/{p}/zones/{z}/instances              : list
//	DELETE /compute/v1/projects/{p}/zones/{z}/instances/{name}       : delete
//	POST   /compute/v1/projects/{p}/zones/{z}/instances/{name}/start : start
//	POST   /compute/v1/projects/{p}/zones/{z}/instances/{name}/stop  : stop
//	POST   /compute/v1/projects/{p}/zones/{z}/instances/{name}/reset : reset
//	POST   /compute/v1/projects/{p}/zones/{z}/instances/{name}/{verb} : setLabels/setMetadata/setTags/
//	  setMachineType/attachDisk/detachDisk/addAccessConfig/deleteAccessConfig/setDeletionProtection
//	GET    /compute/v1/projects/{p}/aggregated/instances             : aggregatedList (grouped by zone)
//	GET    /compute/v1/projects/{p}/zones/{z}/operations/{name}      : get operation (always DONE)
package compute

import (
	"context"
	"net/http"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/internal/ipalloc"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	gcecompute "github.com/stackshy/cloudemu/v2/providers/gcp/compute"
	"github.com/stackshy/cloudemu/v2/providers/gcp/resourceiam"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpiam"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// Resource type names used in URL routing.
const (
	resourceInstances  = "instances"
	resourceOperations = "operations"
	resourceDisks      = "disks"
	resourceSnapshots  = "snapshots"
	resourceImages     = "images"
	resourceMachineTyp = "machineTypes"
	resourceDiskTypes  = "diskTypes"
	resourceMIGs       = "instanceGroupManagers"
)

// actionSetLabels is the lowercased setLabels verb, shared by the instance,
// disk, image, and snapshot POST-action routers.
const actionSetLabels = "setlabels"

// actionResize is the lowercased resize verb, shared by the disk and instance-
// group-manager POST-action routers.
const actionResize = "resize"

// Instance verbs the compute API exposes as PATCH, lower-cased.
const (
	verbUpdateShielded     = "updateshieldedinstanceconfig"
	verbSetIntegrityPolicy = "setshieldedinstanceintegritypolicy"
	verbUpdateNIC          = "updatenetworkinterface"
	verbUpdateDisplay      = "updatedisplaydevice"
)

// Handler serves GCP Compute Engine REST requests for instances and zone
// operations.
type Handler struct {
	compute computedriver.Compute
	// net resolves the subnetwork an instance references to its CIDR so a
	// launched instance gets a networkIP inside that range. May be nil (no
	// networking driver wired), in which case IP allocation falls back to the
	// compute provider's synthetic allocator.
	net netdriver.Networking
	// reserver, when set, reports subnet IPs held outside compute.
	reserver ipalloc.Reserver
	// groupUsers, when set, names the backend service using a managed group.
	groupUsers GroupUserFinder
	// ops stores the compute#operations this handler mints so get, wait, list
	// and delete read them back. Shared with the networks and load-balancing
	// handlers, which mint compute operations this handler's /operations route
	// serves.
	ops *gcprest.OperationRegistry
	// iam keeps resource policies keyed by full resource name.
	iam gcpiam.Store
	// tmplMu serializes template delete against MIG insert/patch so the
	// template-exists and template-in-use checks cannot interleave with the
	// write they guard. It is always taken before any store lock.
	tmplMu sync.Mutex
}

// New returns a Compute handler backed by c. net (may be nil) lets insert
// allocate an instance's private networkIP from the referenced subnetwork's
// CIDR.
func New(c computedriver.Compute, net netdriver.Networking) *Handler {
	return &Handler{compute: c, net: net, ops: gcprest.NewOperationRegistry(), iam: resourceiam.New()}
}

// SetIPReserver lets instance IP allocation avoid IPs held by other services
// (internal forwarding rules).
func (h *Handler) SetIPReserver(r ipalloc.Reserver) { h.reserver = r }

// GroupUserFinder names the backend service whose backends include an instance
// group, or returns "" when none does. scope is "zones" or "regions".
type GroupUserFinder interface {
	InstanceGroupUser(ctx context.Context, project, scope, scopeName, name string) string
}

// instanceGroupGuard is the optional capability that coordinates unmanaged
// instance groups and backend-service references with managed instance group
// inserts and deletes. Lock ordering: tmplMu -> guard lock.
type instanceGroupGuard interface {
	LockInstanceGroups()
	UnlockInstanceGroups()
	InstanceGroupExists(ctx context.Context, project, scope, scopeName, name string) bool
}

func (h *Handler) lockInstanceGroups() (guard instanceGroupGuard, unlock func()) {
	if g, ok := h.groupUsers.(instanceGroupGuard); ok {
		g.LockInstanceGroups()
		return g, g.UnlockInstanceGroups
	}

	return nil, func() {}
}

// SetGroupUserFinder lets a managed instance group delete refuse a group that a
// backend service still uses.
func (h *Handler) SetGroupUserFinder(f GroupUserFinder) { h.groupUsers = f }

// SetOperationRegistry wires the shared compute-operation registry so this
// handler records the operations it mints and 404s a poll for an operation name
// that was never issued.
func (h *Handler) SetOperationRegistry(reg *gcprest.OperationRegistry) { h.ops = reg }

// Matches returns true for /compute/v1/projects/... URLs targeting instances
// or operations resources. Other resource types fall through so future
// handlers (disks, networks) can register independently.
func (*Handler) Matches(r *http.Request) bool {
	if _, _, ok := isScopeList(r.URL.Path); ok {
		return true
	}

	if _, _, ok := projectPath(r.URL.Path); ok {
		return true
	}

	rp, ok := gcprest.ParsePath(r.URL.Path)
	if !ok {
		return false
	}

	switch rp.ResourceType {
	case resourceInstances, resourceOperations, resourceDisks, resourceSnapshots,
		resourceImages, resourceMachineTyp, resourceDiskTypes, resourceMIGs, resourceTemplates:
		return true
	}

	// A bare zone/region path (.../zones/{z} or .../regions/{r}, no resource
	// type) is the zones.get / regions.get endpoint. Terraform resolves the
	// zone via zones.get before creating an instance.
	if isScopeResource(&rp) {
		return true
	}

	return false
}

// isScopeResource reports whether rp addresses a zone or region resource
// itself (".../zones/{z}" / ".../regions/{r}" with no trailing resource type),
// i.e. the zones.get / regions.get endpoint.
func isScopeResource(rp *gcprest.ResourcePath) bool {
	return rp.ResourceType == "" && rp.ResourceName == "" && rp.Action == "" &&
		rp.ScopeName != "" && (rp.Scope == gcprest.ScopeZones || rp.Scope == gcprest.ScopeRegions)
}

// ServeHTTP routes the parsed path to the matching operation.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if project, scope, ok := isScopeList(r.URL.Path); ok {
		serveScopeList(w, r, project, scope)
		return
	}

	if project, action, ok := projectPath(r.URL.Path); ok {
		h.serveProject(w, r, project, action)
		return
	}

	rp, ok := gcprest.ParsePath(r.URL.Path)
	if !ok {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "malformed path")
		return
	}

	r = r.WithContext(projectctx.WithProject(r.Context(), rp.Project))

	if rp.Scope == gcprest.ScopeAggregated {
		h.serveAggregated(w, r, rp)
		return
	}

	if isScopeResource(&rp) {
		serveScopeResource(w, r, rp)
		return
	}

	if h.serveIAM(w, r, rp) {
		return
	}

	if h.routeResource(w, r, rp) {
		return
	}

	switch {
	case rp.Action != "":
		h.serveInstanceAction(w, r, rp)
	case rp.ResourceName != "":
		h.serveInstance(w, r, rp)
	default:
		h.serveInstanceCollection(w, r, rp)
	}
}

// serveAggregated handles the /aggregated/{type} scope (currently only
// instances, which gcloud uses when no zone is given).
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) serveAggregated(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if r.Method == http.MethodGet {
		switch rp.ResourceType {
		case resourceInstances:
			h.aggregatedListInstances(w, r, rp)
			return
		case resourceDisks:
			h.aggregatedListDisks(w, r, rp)
			return
		case resourceMIGs:
			h.aggregatedListMIGs(w, r, rp)
			return
		case resourceOperations:
			h.aggregatedListOperations(w, r, rp)
			return
		case resourceDiskTypes:
			aggregatedListDiskTypes(w, r, rp)
			return
		case resourceTemplates:
			if backend, ok := h.compute.(templateBackend); ok {
				aggregatedListTemplates(w, r, rp, backend)
				return
			}
		}
	}

	writeNotImplemented(w, r.Method+" "+r.URL.Path)
}

// routeResource dispatches the non-instance resource types (operations, disks,
// snapshots, images, machineTypes), returning true when it handled the request.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) routeResource(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) bool {
	switch rp.ResourceType {
	case resourceOperations:
		h.serveOperations(w, r, rp)
	case resourceDisks:
		h.serveDisksRoute(w, r, rp)
	case resourceSnapshots:
		h.serveSnapshotsRoute(w, r, rp)
	case resourceImages:
		h.serveImagesRoute(w, r, rp)
	case resourceMachineTyp:
		h.serveMachineTypesRoute(w, r, rp)
	case resourceDiskTypes:
		serveDiskTypesRoute(w, r, rp)
	case resourceMIGs:
		h.serveInstanceGroupManagersRoute(w, r, rp)
	case resourceTemplates:
		h.serveInstanceTemplatesRoute(w, r, rp)
	default:
		return false
	}

	return true
}

//nolint:gocritic,dupl // rp is a request-scoped value; route shape is duplicate-by-design across resource types
func (h *Handler) serveSnapshotsRoute(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if rp.ResourceName == "" {
		switch r.Method {
		case http.MethodPost:
			h.insertSnapshot(w, r, rp)
		case http.MethodGet:
			h.listSnapshots(w, r, rp)
		default:
			writeNotImplemented(w, r.Method+" "+r.URL.Path)
		}

		return
	}

	if r.Method == http.MethodPost && strings.EqualFold(rp.Action, "setLabels") {
		h.setSnapshotLabels(w, r, rp)
		return
	}

	switch r.Method {
	case http.MethodGet:
		h.getSnapshot(w, r, rp)
	case http.MethodDelete:
		h.deleteSnapshot(w, r, rp)
	default:
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
	}
}

//nolint:gocritic,dupl // rp is a request-scoped value; route shape is duplicate-by-design across resource types
func (h *Handler) serveImagesRoute(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if gcecompute.IsPublicImageProject(rp.Project) {
		servePublicImages(w, r, rp)
		return
	}

	if r.Method == http.MethodGet && rp.ResourceName == imageFamilySegment && rp.Action != "" {
		h.getImageFromFamily(w, r, rp)
		return
	}

	if rp.ResourceName == "" {
		h.serveImageCollection(w, r, rp)
		return
	}

	if r.Method == http.MethodPost && rp.Action != "" {
		h.serveImageAction(w, r, rp)
		return
	}

	h.serveImageItem(w, r, rp)
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) serveImageCollection(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	switch r.Method {
	case http.MethodPost:
		h.insertImage(w, r, rp)
	case http.MethodGet:
		h.listImages(w, r, rp)
	default:
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
	}
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) serveImageItem(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	switch r.Method {
	case http.MethodGet:
		h.getImage(w, r, rp)
	case http.MethodDelete:
		h.deleteImage(w, r, rp)
	case http.MethodPatch:
		h.patchImage(w, r, rp)
	default:
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
	}
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) serveImageAction(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	switch strings.ToLower(rp.Action) {
	case actionSetLabels:
		h.setImageLabels(w, r, rp)
	case "deprecate":
		h.deprecateImage(w, r, rp)
	default:
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
	}
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) serveDisksRoute(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if rp.ResourceName == "" {
		switch r.Method {
		case http.MethodPost:
			h.insertDisk(w, r, rp)
		case http.MethodGet:
			h.listDisks(w, r, rp)
		default:
			writeNotImplemented(w, r.Method+" "+r.URL.Path)
		}

		return
	}

	if r.Method == http.MethodPost && rp.Action != "" {
		h.serveDiskAction(w, r, rp)
		return
	}

	switch r.Method {
	case http.MethodGet:
		h.getDisk(w, r, rp)
	case http.MethodDelete:
		h.deleteDisk(w, r, rp)
	default:
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
	}
}

// serveDiskAction routes the POST disk verbs (resize/setLabels/createSnapshot).
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) serveDiskAction(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	switch strings.ToLower(rp.Action) {
	case actionResize:
		h.resizeDisk(w, r, rp)
	case actionSetLabels:
		h.setDiskLabels(w, r, rp)
	case "createsnapshot":
		h.createSnapshotFromDisk(w, r, rp)
	default:
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
	}
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) serveInstance(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	switch r.Method {
	case http.MethodGet:
		h.getInstance(w, r, rp)
	case http.MethodDelete:
		h.deleteInstance(w, r, rp)
	case http.MethodPut:
		h.updateInstance(w, r, rp)
	default:
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
	}
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) serveInstanceCollection(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	switch r.Method {
	case http.MethodPost:
		h.insertInstance(w, r, rp)
	case http.MethodGet:
		h.listInstances(w, r, rp)
	default:
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
	}
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) serveInstanceAction(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	// getSerialPortOutput is the one instance action read with GET; the
	// lifecycle actions (start/stop/reset) are POSTs.
	if strings.EqualFold(rp.Action, "serialPort") {
		if r.Method != http.MethodGet {
			writeNotImplemented(w, r.Method+" "+r.URL.Path)
			return
		}

		h.getSerialPortOutput(w, r, rp)

		return
	}

	// A few verbs are PATCH in the compute API; every other one is POST.
	isPatch := r.Method == http.MethodPatch && isPatchVerb(strings.ToLower(rp.Action))
	if r.Method != http.MethodPost && !isPatch {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	h.dispatchInstanceVerb(w, r, rp)
}

func isPatchVerb(action string) bool {
	switch action {
	case verbUpdateShielded, verbSetIntegrityPolicy, verbUpdateNIC, verbUpdateDisplay:
		return true
	default:
		return false
	}
}

// dispatchInstanceVerb routes the POST instance verbs (lifecycle + GCP-specific
// mutations) to their handlers. Split across two switches (lifecycle, then
// GCP-specific mutations) to keep either one's cyclomatic complexity low as
// the verb set grows.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) dispatchInstanceVerb(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	action := strings.ToLower(rp.Action)

	switch action {
	case "start":
		h.startInstance(w, r, rp)
	case "stop":
		h.stopInstance(w, r, rp)
	case "reset":
		h.resetInstance(w, r, rp)
	case "suspend":
		h.suspendInstance(w, r, rp)
	case "resume":
		h.resumeInstance(w, r, rp)
	default:
		h.dispatchInstanceMutationVerb(w, r, rp, action)
	}
}

// dispatchInstanceMutationVerb routes the GCP-specific instance mutation verbs
// (as opposed to the AWS-style lifecycle verbs dispatchInstanceVerb handles
// directly): label/metadata/tag/machine-type updates, disk attach/detach,
// external-IP accessConfig add/delete, and deletion-protection toggling.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) dispatchInstanceMutationVerb(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath, action string) {
	verb, ok := instanceMutationVerbs[action]
	if !ok {
		writeNotImplemented(w, "action: "+rp.Action)

		return
	}

	verb(h, w, r, rp)
}

// instanceVerb is one instance mutation handler, keyed by lower-cased action.
type instanceVerb func(h *Handler, w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath)

//nolint:gochecknoglobals // static dispatch table
var instanceMutationVerbs = map[string]instanceVerb{
	actionSetLabels:         (*Handler).setLabels,
	"setmetadata":           (*Handler).setMetadata,
	"settags":               (*Handler).setTags,
	"setmachinetype":        (*Handler).setMachineType,
	"attachdisk":            (*Handler).attachDisk,
	"detachdisk":            (*Handler).detachDisk,
	"addaccessconfig":       (*Handler).addAccessConfig,
	"deleteaccessconfig":    (*Handler).deleteAccessConfig,
	"setdeletionprotection": (*Handler).setDeletionProtection,
	"setdiskautodelete":     (*Handler).setDiskAutoDelete,
	"setscheduling":         (*Handler).setScheduling,
	verbUpdateShielded:      (*Handler).updateShieldedInstanceConfig,

	"setserviceaccount":        (*Handler).setServiceAccount,
	"setmincpuplatform":        (*Handler).setMinCPUPlatform,
	"setname":                  (*Handler).setName,
	"simulatemaintenanceevent": (*Handler).simulateMaintenanceEvent,
	verbSetIntegrityPolicy:     (*Handler).setShieldedIntegrityPolicy,
	verbUpdateNIC:              (*Handler).updateNetworkInterface,
	"updateaccessconfig":       (*Handler).updateAccessConfig,
	verbUpdateDisplay:          (*Handler).updateDisplayDevice,
}

func writeNotImplemented(w http.ResponseWriter, what string) {
	gcprest.WriteError(w, http.StatusNotImplemented, "notImplemented", "not implemented: "+what)
}

// hostFromRequest returns the scheme://host of the incoming request, so
// selfLink and targetLink in operations point back at the test server.
func hostFromRequest(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}

	return scheme + "://" + r.Host
}
