// Package vpc implements the GCP Compute Engine networking REST API
// (networks, subnetworks, firewalls) against a CloudEmu networking driver.
// Real cloud.google.com/go/compute clients hit this handler the same way
// they hit compute.googleapis.com.
//
// Supported operations (parity with AWS EC2 VPC):
//
//	POST   /compute/v1/projects/{p}/global/networks                       : insert network
//	GET    /compute/v1/projects/{p}/global/networks/{name}                : get
//	GET    /compute/v1/projects/{p}/global/networks                       : list
//	DELETE /compute/v1/projects/{p}/global/networks/{name}                : delete
//
//	POST   /compute/v1/projects/{p}/regions/{r}/subnetworks               : insert subnet
//	GET    /compute/v1/projects/{p}/regions/{r}/subnetworks/{name}        : get
//	GET    /compute/v1/projects/{p}/regions/{r}/subnetworks               : list
//	DELETE /compute/v1/projects/{p}/regions/{r}/subnetworks/{name}        : delete
//	POST   /compute/v1/projects/{p}/regions/{r}/subnetworks/{name}/setPrivateIpGoogleAccess : toggle PGA
//
//	POST   /compute/v1/projects/{p}/global/firewalls                      : insert firewall
//	GET    /compute/v1/projects/{p}/global/firewalls/{name}               : get
//	GET    /compute/v1/projects/{p}/global/firewalls                      : list
//	DELETE /compute/v1/projects/{p}/global/firewalls/{name}               : delete
package vpc

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"hash/fnv"
	"math"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/ipalloc"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	"github.com/stackshy/cloudemu/v2/providers/gcp/resourceiam"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpiam"
	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const (
	resourceNetworks    = "networks"
	resourceSubnetworks = "subnetworks"
	resourceFirewalls   = "firewalls"
	resourceRouters     = "routers"
	resourceAddresses   = "addresses"
	resourceRoutes      = "routes"
	netNameTag          = netdriver.GCPNetworkNameTag
	subnetNameTag       = "cloudemu:gcpSubnetName"
	subnetNetworkTag    = "cloudemu:gcpSubnetNet"
	autoSubnetTag       = "cloudemu:gcpAutoSubnet"
	legacyNetTag        = "cloudemu:gcpLegacyNet"
	createdAtTag        = "cloudemu:gcpCreatedAt"
	netDescTag          = "cloudemu:gcpNetDesc"
	netRoutingModeTag   = "cloudemu:gcpNetRoutingMode"
	netMtuTag           = "cloudemu:gcpNetMtu"
	netFwOrderTag       = "cloudemu:gcpNetFwOrder"
	subnetPurposeTag    = "cloudemu:gcpSubnetPurpose"
	subnetStackTag      = "cloudemu:gcpSubnetStack"
	subnetPGATag        = "cloudemu:gcpSubnetPGA"
	subnetDescTag       = "cloudemu:gcpSubnetDesc"
	subnetSecondaryTag  = "cloudemu:gcpSubnetSecondary"
	firewallNameTag     = "cloudemu:gcpFwName"
	firewallSpecTag     = "cloudemu:gcpFwSpec"
	trueValue           = "true"

	expandAction       = "expandIpCidrRange"
	setPGAAction       = "setPrivateIpGoogleAccess"
	listUsableAction   = "listUsable"
	noResultsOnPageStr = "NO_RESULTS_ON_PAGE"
	noGlobalResultsMsg = "There are no results for scope 'global' on this page."

	defaultSubnetPurpose = "PRIVATE"
	defaultStackType     = "IPV4_ONLY"
	internalNetCIDR      = "10.0.0.0/16"

	directionIngress         = "INGRESS"
	directionEgress          = "EGRESS"
	defaultFirewallDirection = directionIngress
	defaultFirewallPriority  = 1000
	defaultFirewallNetwork   = "global/networks/default"

	// A modern (non-legacy) GCP network always reads back a routing mode and an
	// MTU: a network created without them defaults to REGIONAL dynamic routing
	// and a 1460-byte MTU. These are the values compute.googleapis.com returns.
	defaultRoutingMode       = "REGIONAL"
	defaultNetworkMTU  int32 = 1460
)

// nowRFC3339 returns the current time formatted the way GCP stamps
// creationTimestamp on every resource.
func nowRFC3339() string { return time.Now().UTC().Format(time.RFC3339) }

// instanceLister is the minimal, optional compute-side lookup the subnetwork
// delete guard needs: it lists instances so the handler can reject deleting a
// subnet that still has instances attached. Kept as a local interface (satisfied
// by the shared compute driver) so the VPC handler gains no hard dependency on
// the compute package and stays usable when no compute driver is wired.
type instanceLister interface {
	DescribeInstances(
		ctx context.Context, instanceIDs []string, filters []computedriver.DescribeFilter,
		opts ...computedriver.DescribeInstancesOptions,
	) ([]computedriver.Instance, error)
}

// Handler serves the GCP networking REST surface.
type Handler struct {
	net       netdriver.Networking
	reserver  ipalloc.Reserver
	compute   instanceLister
	routers   bodyStore
	addresses *addressStore
	routes    bodyStore
	// netRes serves the GCP-only collections (netresources.go).
	netRes netdriver.GCPNetResourceStore
	// rules checks requests against the provider's compute networking rules.
	rules netdriver.GCPNetworkRules
	// ops records the compute#operation names this handler mints so the compute
	// handler's shared /operations route (which serves these polls) resolves a
	// real operation and 404s a bogus one. Nil in a package-level server.
	ops *gcprest.OperationRegistry
	// iam keeps subnetwork policies keyed by full resource name.
	iam gcpiam.Store
	// peeringMu serializes peering and subnetwork range changes. A peering
	// change reads a network's peerings, checks the peer network, and writes the
	// list back; a range change checks the ranges of the peers before it stores
	// its own. Two concurrent changes must not interleave. It is taken after
	// subnetMu when both are held.
	peeringMu sync.Mutex
	// subnetMu makes a subnetwork's fingerprint check and write one step, so
	// two concurrent patches cannot both pass the same fingerprint.
	subnetMu sync.Mutex
	// addrMu serializes the aligned-range pick for VPC_PEERING addresses.
	addrMu sync.Mutex
}

// New returns a networks handler. compute is optional (may be nil): when
// provided, deleteSubnetwork rejects deleting a subnet that still has instances.
func New(n netdriver.Networking, compute instanceLister) *Handler {
	netRes, _ := netdriver.NetworkingAs[netdriver.GCPNetResourceStore](n)
	rules, _ := netdriver.NetworkingAs[netdriver.GCPNetworkRules](n)

	return &Handler{
		netRes:    netRes,
		rules:     rules,
		net:       n,
		compute:   compute,
		routers:   newBodyStore(n, resourceRouters),
		addresses: newAddressStore(n),
		routes:    newBodyStore(n, resourceRoutes),
		iam:       resourceiam.New(),
	}
}

// SetIAMStore makes the handler keep subnetwork policies in s, the store
// shared with the other GCP handlers.
func (h *Handler) SetIAMStore(s gcpiam.Store) { h.iam = s }

// SetIPReserver lets internal address allocation avoid IPs held by other
// services (internal forwarding rules).
func (h *Handler) SetIPReserver(r ipalloc.Reserver) { h.reserver = r }

// SetOperationRegistry wires the shared compute-operation registry so the
// operations this handler mints are resolvable (and unknown names 404) through
// the compute handler's /operations poll route.
func (h *Handler) SetOperationRegistry(reg *gcprest.OperationRegistry) { h.ops = reg }

// Matches returns true for the compute networking URLs.
func (h *Handler) Matches(r *http.Request) bool {
	if h.netRes != nil && isOrgPath(r.URL.Path) {
		return true
	}

	rp, ok := gcprest.ParsePath(r.URL.Path)
	if !ok {
		return false
	}

	switch rp.ResourceType {
	case resourceNetworks, resourceSubnetworks, resourceFirewalls,
		resourceRouters, resourceAddresses, resourceRoutes:
		// aggregatedList is a real endpoint only for subnetworks and addresses;
		// the other collections here are global (or list-only) and have no
		// aggregated form, so leave those unmatched for the dispatcher default.
		if rp.Scope == gcprest.ScopeAggregated {
			return rp.ResourceType == resourceSubnetworks || rp.ResourceType == resourceAddresses ||
				rp.ResourceType == resourceRouters
		}

		return true
	}

	return h.netRes != nil && isNetCollection(rp.ResourceType)
}

// ServeHTTP routes the request based on resource type and method.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h.netRes != nil && isOrgPath(r.URL.Path) {
		h.serveOrg(w, r)
		return
	}

	rp, ok := gcprest.ParsePath(r.URL.Path)
	if !ok {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "malformed path")
		return
	}

	r = r.WithContext(projectctx.WithProject(r.Context(), rp.Project))

	switch rp.ResourceType {
	case resourceNetworks:
		h.routeNetworks(w, r, rp)
	case resourceSubnetworks:
		h.routeSubnetworks(w, r, rp)
	case resourceFirewalls:
		h.routeFirewalls(w, r, rp)
	case resourceRouters:
		h.routeRouters(w, r, rp)
	case resourceAddresses:
		h.routeAddresses(w, r, rp)
	case resourceRoutes:
		h.routeRoutes(w, r, rp)
	default:
		h.routeNetResources(w, r, rp)
	}
}

//nolint:gocritic,dupl // rp is a request-scoped value; CRUD route shape is duplicate-by-design across resource types
func (h *Handler) routeNetworks(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if rp.ResourceName == "" {
		switch r.Method {
		case http.MethodPost:
			h.insertNetwork(w, r, rp)
		case http.MethodGet:
			h.listNetworks(w, r, rp)
		default:
			gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
		}

		return
	}

	if rp.Action != "" {
		h.routeNetworkAction(w, r, rp)
		return
	}

	switch r.Method {
	case http.MethodGet:
		h.getNetwork(w, r, rp)
	case http.MethodPatch:
		h.patchNetwork(w, r, rp)
	case http.MethodDelete:
		h.deleteNetwork(w, r, rp)
	default:
		gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
	}
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) routeSubnetworks(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if rp.Scope == gcprest.ScopeAggregated {
		h.routeSubnetworksAggregated(w, r, rp)
		return
	}

	if rp.ResourceName == "" {
		switch r.Method {
		case http.MethodPost:
			h.insertSubnetwork(w, r, rp)
		case http.MethodGet:
			h.listSubnetworks(w, r, rp)
		default:
			gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
		}

		return
	}

	if rp.Action != "" {
		h.routeSubnetworkAction(w, r, rp)
		return
	}

	switch r.Method {
	case http.MethodGet:
		h.getSubnetwork(w, r, rp)
	case http.MethodPatch, http.MethodPut:
		h.patchSubnetwork(w, r, rp)
	case http.MethodDelete:
		h.deleteSubnetwork(w, r, rp)
	default:
		gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
	}
}

// routeSubnetworksAggregated serves aggregated/subnetworks and its listUsable.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) routeSubnetworksAggregated(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	switch {
	case r.Method == http.MethodGet && rp.ResourceName == listUsableAction:
		h.listUsableSubnetworks(w, r, rp)
	case r.Method == http.MethodGet:
		h.aggregatedListSubnetworks(w, r, rp)
	default:
		gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
	}
}

// routeSubnetworkAction serves the verbs under .../subnetworks/{name}/: the IAM
// verbs, expandIpCidrRange and setPrivateIpGoogleAccess.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) routeSubnetworkAction(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if gcpiam.IsVerb(rp.Action) {
		gcpiam.ServeCompute(w, r, rp, h.iam, func() error {
			_, err := findSubnetByName(r.Context(), h.net, rp.ResourceName, rp.ScopeName)
			return err
		})

		return
	}

	if r.Method != http.MethodPost {
		gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
		return
	}

	switch rp.Action {
	case expandAction:
		h.expandSubnetIPCIDR(w, r, rp)
	case setPGAAction:
		h.setSubnetPrivateIPGoogleAccess(w, r, rp)
	default:
		gcprest.WriteError(w, http.StatusNotFound, "notFound", "unknown subnetwork action "+rp.Action)
	}
}

//nolint:gocritic,dupl // rp is a request-scoped value; CRUD route shape is duplicate-by-design across resource types
func (h *Handler) routeFirewalls(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if rp.ResourceName == "" {
		switch r.Method {
		case http.MethodPost:
			h.insertFirewall(w, r, rp)
		case http.MethodGet:
			h.listFirewalls(w, r, rp)
		default:
			gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
		}

		return
	}

	if rp.Action != "" {
		gcprest.WriteError(w, http.StatusNotFound, "notFound", "unknown firewall action "+rp.Action)
		return
	}

	switch r.Method {
	case http.MethodGet:
		h.getFirewall(w, r, rp)
	case http.MethodPatch:
		h.patchFirewall(w, r, rp)
	case http.MethodPut:
		h.updateFirewall(w, r, rp)
	case http.MethodDelete:
		h.deleteFirewall(w, r, rp)
	default:
		gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
	}
}

// Network operations.

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) insertNetwork(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if rp.Scope != gcprest.ScopeGlobal {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "networks are global")
		return
	}

	var req networkRequest

	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	if err := h.checkRules(func(rules netdriver.GCPNetworkRules) error {
		return rules.CheckGCPNetworkInsert(r.Context(), networkSpec(&req))
	}); err != nil {
		writeRuleError(w, err)
		return
	}

	if _, err := findNetByName(r.Context(), h.net, req.Name); err == nil {
		gcprest.WriteError(w, http.StatusConflict, "alreadyExists",
			"network "+req.Name+" already exists")

		return
	}

	tags := networkTags(&req)

	cfg := netdriver.VPCConfig{
		CIDRBlock: internalNetCIDR,
		Tags:      tags,
	}

	v, err := h.net.CreateVPC(r.Context(), cfg)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if tags[autoSubnetTag] == trueValue {
		if err := h.createAutoSubnets(r.Context(), v.ID, req.Name); err != nil {
			gcprest.WriteCErr(w, err)
			return
		}
	}

	op := h.ops.RecordDoneTarget(hostOf(r), rp.Project, gcprest.ScopeGlobal, "",
		"networks", req.Name, numericID(v.ID), "insert")

	gcprest.WriteJSON(w, http.StatusOK, op)
}

// networkTags derives the tag set persisted for a network insert.
// description/routingMode/mtu have no first-class VPC slots, so they ride in
// tags and are reconstructed on read (else Terraform shows a perpetual diff).
func networkTags(req *networkRequest) map[string]string {
	tags := map[string]string{netNameTag: req.Name, createdAtTag: nowRFC3339()}

	if req.AutoCreateSubnetworks != nil && *req.AutoCreateSubnetworks {
		tags[autoSubnetTag] = trueValue
	}

	if desc := derefStr(req.Description); desc != "" {
		tags[netDescTag] = desc
	}

	if req.RoutingConfig != nil && req.RoutingConfig.RoutingMode != "" {
		tags[netRoutingModeTag] = req.RoutingConfig.RoutingMode
	}

	if req.Mtu > 0 {
		tags[netMtuTag] = strconv.Itoa(int(req.Mtu))
	}

	if req.NetworkFirewallPolicyEnforcementOrder != "" {
		tags[netFwOrderTag] = req.NetworkFirewallPolicyEnforcementOrder
	}

	return tags
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) getNetwork(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	v, err := findNetByName(r.Context(), h.net, rp.ResourceName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	host := hostOf(r)
	resp := toNetworkResponse(v, rp, host)
	resp.Subnetworks = h.subnetLinksByNetwork(r.Context(), rp.Project, host)[v.ID]
	resp.Peerings = h.peeringsView(r.Context(), v, rp.Project, host)

	gcprest.WriteJSON(w, http.StatusOK, resp)
}

//nolint:gocritic,dupl // rp is a request-scoped value; list-shape duplicates by-design across resources
func (h *Handler) listNetworks(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	infos, err := h.net.DescribeVPCs(r.Context(), nil)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	host := hostOf(r)
	items := make([]networkResponse, 0, len(infos))
	subnetLinks := h.subnetLinksByNetwork(r.Context(), rp.Project, host)

	for i := range infos {
		scope := rp
		scope.ResourceName = tagOr(infos[i].Tags, netNameTag, infos[i].ID)

		resp := toNetworkResponse(&infos[i], scope, host)
		resp.Subnetworks = subnetLinks[infos[i].ID]
		resp.Peerings = h.peeringsView(r.Context(), &infos[i], rp.Project, host)
		items = append(items, resp)
	}

	page, next, ok := gcplist.FilterPage(w, r, items, func(n networkResponse) string { return n.Name })
	if !ok {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, networkListResponse{
		Kind:          "compute#networkList",
		ID:            "projects/" + rp.Project + "/global/networks",
		Items:         page,
		NextPageToken: next,
		SelfLink:      gcprest.SelfLink(host, rp.Project, gcprest.ScopeGlobal, "", "networks", ""),
	})
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) deleteNetwork(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	// Held to the end so no peering is added between the check and the delete.
	h.peeringMu.Lock()
	defer h.peeringMu.Unlock()

	v, err := findNetByName(r.Context(), h.net, rp.ResourceName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	// The provider refuses to delete a network still referenced by a subnetwork
	// or firewall (see vpc.Mock.DeleteVPC), so the guard is authoritative at the
	// driver layer and protects every caller, not just the wire. Real GCP answers
	// 400 resourceInUseByAnotherResource rather than the generic 409 conditionNotMet
	// WriteCErr maps FailedPrecondition to, so translate that one case here, and
	// re-derive the child's user-facing name so the message names the resource the
	// caller typed, not the provider error's internal driver id. An auto mode
	// network's own subnetworks go with it.
	if user := h.networkUser(r.Context(), rp.Project, rp.ResourceName, v.Tags); user != "" {
		gcprest.WriteError(w, http.StatusBadRequest, "resourceInUseByAnotherResource",
			"The network resource 'projects/"+rp.Project+"/global/networks/"+rp.ResourceName+
				"' is already being used by '"+user+"'")

		return
	}

	if !h.releaseAutoSubnets(w, r, rp, v.ID) {
		return
	}

	if err := h.net.DeleteVPC(r.Context(), v.ID); err != nil {
		if cerrors.IsFailedPrecondition(err) {
			gcprest.WriteError(w, http.StatusBadRequest, "resourceInUseByAnotherResource",
				h.networkInUseMessage(r.Context(), v.ID, rp.ResourceName))

			return
		}

		gcprest.WriteCErr(w, err)

		return
	}

	op := h.ops.RecordDone(hostOf(r), rp.Project, gcprest.ScopeGlobal, "",
		"networks", rp.ResourceName, "delete")

	gcprest.WriteJSON(w, http.StatusOK, op)
}

// patchNetwork applies GCP merge-patch semantics to the mutable network fields
// (description, routingConfig.routingMode, mtu,
// networkFirewallPolicyEnforcementOrder). Only fields present in the patch body
// are updated; the rest ride unchanged in the network's tag set.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) patchNetwork(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	v, err := findNetByName(r.Context(), h.net, rp.ResourceName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	var req networkRequest

	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	if err := h.checkRules(func(rules netdriver.GCPNetworkRules) error {
		return rules.CheckGCPNetworkPatch(r.Context(), networkSpec(&req))
	}); err != nil {
		writeRuleError(w, err)
		return
	}

	if !checkNetworkModeUnchanged(w, &req, v.Tags) {
		return
	}

	set, remove := networkPatchTags(&req)
	if err := h.writeNetworkTags(r.Context(), v.ID, set, remove); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	op := h.ops.RecordDone(hostOf(r), rp.Project, gcprest.ScopeGlobal, "",
		"networks", rp.ResourceName, "patch")

	gcprest.WriteJSON(w, http.StatusOK, op)
}

// writeNetworkTags sets and removes a network's tags.
func (h *Handler) writeNetworkTags(ctx context.Context, id string, set map[string]string, remove []string) error {
	if len(set) > 0 {
		if err := h.net.UpdateVPCTags(ctx, id, set); err != nil {
			return err
		}
	}

	if len(remove) > 0 {
		return h.net.RemoveVPCTags(ctx, id, remove)
	}

	return nil
}

// networkPatchTags translates the mutable fields a network patch carries into
// the tags to set and the tag keys to remove (an explicit empty description
// removes netDescTag).
func networkPatchTags(req *networkRequest) (set map[string]string, remove []string) {
	set = map[string]string{}

	if req.Description != nil {
		if *req.Description == "" {
			remove = append(remove, netDescTag)
		} else {
			set[netDescTag] = *req.Description
		}
	}

	if req.RoutingConfig != nil && req.RoutingConfig.RoutingMode != "" {
		set[netRoutingModeTag] = req.RoutingConfig.RoutingMode
	}

	if req.Mtu > 0 {
		set[netMtuTag] = strconv.Itoa(int(req.Mtu))
	}

	if req.NetworkFirewallPolicyEnforcementOrder != "" {
		set[netFwOrderTag] = req.NetworkFirewallPolicyEnforcementOrder
	}

	return set, remove
}

// checkNetworkModeUnchanged rejects a patch that tries to flip the subnet
// mode: it is fixed at insert, and only switchToCustomMode changes it.
func checkNetworkModeUnchanged(w http.ResponseWriter, req *networkRequest, tags map[string]string) bool {
	if req.AutoCreateSubnetworks == nil || *req.AutoCreateSubnetworks == (tags[autoSubnetTag] == trueValue) {
		return true
	}

	writeInvalidField(w, "resource.autoCreateSubnetworks", strconv.FormatBool(*req.AutoCreateSubnetworks),
		"The subnet mode of a network cannot be changed by patch; use switchToCustomMode.")

	return false
}

// Subnetwork operations.

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) insertSubnetwork(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if rp.Scope != gcprest.ScopeRegions {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "subnetworks are regional")
		return
	}

	var req subnetworkRequest

	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	if !checkResourceName(w, req.Name) || !checkSubnetBody(w, &req) {
		return
	}

	h.peeringMu.Lock()
	defer h.peeringMu.Unlock()

	// Subnetwork names are unique per region; a duplicate insert in the same
	// region must 409. Without this the shadow subnet leaks. Get/delete resolve
	// only the first match, so the second one can never be reached or removed.
	if _, err := findSubnetByName(r.Context(), h.net, req.Name, rp.ScopeName); err == nil {
		gcprest.WriteError(w, http.StatusConflict, "alreadyExists",
			"subnetwork "+req.Name+" already exists")

		return
	}

	// Resolve the network self-link to a driver VPC ID.
	vpcID, err := resolveNetwork(r.Context(), h.net, req.Network)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if vpcID != "" {
		if rangeErr := h.checkSubnetRanges(r.Context(), vpcID, "", req.IPCIDRRange, req.SecondaryIPRanges); rangeErr != nil {
			gcprest.WriteCErr(w, rangeErr)
			return
		}
	}

	cfg := netdriver.SubnetConfig{
		VPCID:            vpcID,
		CIDRBlock:        req.IPCIDRRange,
		AvailabilityZone: rp.ScopeName,
		Tags:             subnetTags(&req),
	}

	sub, err := h.net.CreateSubnet(r.Context(), cfg)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	op := h.ops.RecordDoneTarget(hostOf(r), rp.Project, gcprest.ScopeRegions, rp.ScopeName,
		"subnetworks", req.Name, numericID(sub.ID), "insert")

	gcprest.WriteJSON(w, http.StatusOK, op)
}

// subnetTags builds the tag set persisted for a subnetwork insert. purpose/
// stackType/privateIpGoogleAccess/description have no first-class driver slots,
// and secondaryIpRanges (GKE VPC-native / Terraform secondary_ip_range) is
// stored verbatim as JSON, mirroring the firewall spec, so alias ranges
// survive the round-trip.
func subnetTags(req *subnetworkRequest) map[string]string {
	tags := map[string]string{
		subnetNameTag:    req.Name,
		subnetNetworkTag: lastSegment(req.Network),
		createdAtTag:     nowRFC3339(),
	}

	if req.Purpose != "" {
		tags[subnetPurposeTag] = req.Purpose
	}

	if req.StackType != "" {
		tags[subnetStackTag] = req.StackType
	}

	if req.PrivateIPGoogleAccess != nil && *req.PrivateIPGoogleAccess {
		tags[subnetPGATag] = trueValue
	}

	if req.Description != "" {
		tags[subnetDescTag] = req.Description
	}

	if req.Role != "" {
		tags[subnetRoleTag] = req.Role
	}

	if req.flowLogs != "" {
		tags[subnetLogConfigTag] = req.flowLogs
	}

	if len(req.SecondaryIPRanges) > 0 {
		if b, err := json.Marshal(req.SecondaryIPRanges); err == nil {
			tags[subnetSecondaryTag] = string(b)
		}
	}

	return tags
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) getSubnetwork(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	s, err := findSubnetByName(r.Context(), h.net, rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toSubnetworkResponse(s, rp, hostOf(r)))
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) listSubnetworks(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	infos, err := h.net.DescribeSubnets(r.Context(), nil)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	host := hostOf(r)
	items := make([]subnetworkResponse, 0, len(infos))

	for i := range infos {
		// subnetworks.list is regional: only return subnets in this region.
		if rp.ScopeName != "" && infos[i].AvailabilityZone != rp.ScopeName {
			continue
		}

		scope := rp
		scope.ResourceName = tagOr(infos[i].Tags, subnetNameTag, infos[i].ID)

		items = append(items, toSubnetworkResponse(&infos[i], scope, host))
	}

	page, next, ok := gcplist.FilterPage(w, r, items, func(s subnetworkResponse) string { return s.Name })
	if !ok {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, subnetworkListResponse{
		Kind:          "compute#subnetworkList",
		ID:            "projects/" + rp.Project + "/regions/" + rp.ScopeName + "/subnetworks",
		Items:         page,
		NextPageToken: next,
		SelfLink:      gcprest.SelfLink(host, rp.Project, gcprest.ScopeRegions, rp.ScopeName, "subnetworks", ""),
	})
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) deleteSubnetwork(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	s, err := findSubnetByName(r.Context(), h.net, rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	// Real GCP refuses to delete a subnetwork that still has instances or
	// reserved internal addresses in it, or that a Cloud NAT gateway uses,
	// returning 400 resourceInUseByAnotherResource (mirrors the network delete
	// guard against live subnets above); delete succeeds once empty.
	host := hostOf(r)
	if inst, scanErr := h.subnetUser(r.Context(), host, rp.Project, rp.ResourceName, rp.ScopeName); scanErr != nil {
		gcprest.WriteCErr(w, scanErr)
		return
	} else if inst != "" {
		subnetLink := gcprest.SelfLink(host, rp.Project, gcprest.ScopeRegions, rp.ScopeName, "subnetworks", rp.ResourceName)
		gcprest.WriteError(w, http.StatusBadRequest, "resourceInUseByAnotherResource",
			"The subnetwork resource '"+subnetLink+"' is already being used by '"+inst+"'")

		return
	}

	if err := h.net.DeleteSubnet(r.Context(), s.ID); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	h.iam.Delete(gcpiam.ComputeName(rp))

	op := h.ops.RecordDone(hostOf(r), rp.Project, gcprest.ScopeRegions, rp.ScopeName,
		"subnetworks", rp.ResourceName, "delete")

	gcprest.WriteJSON(w, http.StatusOK, op)
}

// patchSubnetwork applies merge-patch semantics to the mutable subnetwork
// fields (privateIpGoogleAccess, secondaryIpRanges, logConfig, description).
// GCP guards the patch with the resource fingerprint: a caller echoes the
// fingerprint it read, and a stale one (the subnet changed underneath it) is
// rejected 412.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) patchSubnetwork(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	h.subnetMu.Lock()
	defer h.subnetMu.Unlock()

	s, err := findSubnetByName(r.Context(), h.net, rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	var req subnetworkRequest

	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	h.peeringMu.Lock()
	defer h.peeringMu.Unlock()

	if !h.checkSubnetPatch(w, r, s, &req) {
		return
	}

	set, remove := subnetPatchTags(&req)
	set[subnetGenTag] = nextGeneration(s.Tags)

	if err := h.writeSubnetTags(r.Context(), s.ID, set, remove); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	op := h.ops.RecordDone(hostOf(r), rp.Project, gcprest.ScopeRegions, rp.ScopeName,
		"subnetworks", rp.ResourceName, "patch")

	gcprest.WriteJSON(w, http.StatusOK, op)
}

// checkSubnetPatch validates a subnetwork patch against the live resource: the
// fingerprint must be current (412 otherwise), the purpose and stack type known,
// the role valid for the purpose, the flow log settings valid, and any new
// secondary ranges free of overlap.
func (h *Handler) checkSubnetPatch(w http.ResponseWriter, r *http.Request, s *netdriver.SubnetInfo, req *subnetworkRequest) bool {
	if req.Fingerprint == "" {
		gcprest.WriteError(w, http.StatusPreconditionFailed, "conditionNotMet",
			"Invalid value for field 'resource.fingerprint': ''. Fingerprint is required.")

		return false
	}

	if !netdriver.GCPSameFingerprint(req.Fingerprint, subnetFingerprint(s)) {
		gcprest.WriteError(w, http.StatusPreconditionFailed, "conditionNotMet", "Precondition Failed")
		return false
	}

	if !checkSubnetEnums(w, req) || !checkSubnetRole(w, req.Role, s.Tags[subnetPurposeTag]) ||
		!checkFlowLogs(w, req, s.Tags, s.Tags[subnetPurposeTag]) {
		return false
	}

	if len(req.SecondaryIPRanges) == 0 {
		return true
	}

	if err := h.checkSubnetRanges(r.Context(), s.VPCID, s.ID, s.CIDRBlock, req.SecondaryIPRanges); err != nil {
		gcprest.WriteCErr(w, err)
		return false
	}

	return true
}

// writeSubnetTags sets and removes a subnetwork's tags.
func (h *Handler) writeSubnetTags(ctx context.Context, id string, set map[string]string, remove []string) error {
	if len(set) > 0 {
		if err := h.net.UpdateSubnetTags(ctx, id, set); err != nil {
			return err
		}
	}

	if len(remove) > 0 {
		return h.net.RemoveSubnetTags(ctx, id, remove)
	}

	return nil
}

// setSubnetPrivateIPGoogleAccess serves subnetworks.setPrivateIpGoogleAccess,
// the verb Terraform and gcloud use to flip private_ip_google_access. The
// body is SubnetworksSetPrivateIpGoogleAccessRequest.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) setSubnetPrivateIPGoogleAccess(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	h.subnetMu.Lock()
	defer h.subnetMu.Unlock()

	s, err := findSubnetByName(r.Context(), h.net, rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	var req setPrivateIPGoogleAccessRequest

	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	set := map[string]string{subnetGenTag: nextGeneration(s.Tags)}

	var remove []string

	if req.PrivateIPGoogleAccess {
		set[subnetPGATag] = trueValue
	} else {
		remove = []string{subnetPGATag}
	}

	if err = h.writeSubnetTags(r.Context(), s.ID, set, remove); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	op := h.ops.RecordDone(hostOf(r), rp.Project, gcprest.ScopeRegions, rp.ScopeName,
		"subnetworks", rp.ResourceName, setPGAAction)

	gcprest.WriteJSON(w, http.StatusOK, op)
}

// subnetPatchTags translates a subnetwork patch into the tag keys to set and
// the keys to remove. privateIpGoogleAccess=false clears its tag rather than
// storing a falsey marker, so the read path stays a simple presence check.
func subnetPatchTags(req *subnetworkRequest) (set map[string]string, remove []string) {
	set = map[string]string{}

	if req.PrivateIPGoogleAccess != nil {
		if *req.PrivateIPGoogleAccess {
			set[subnetPGATag] = trueValue
		} else {
			remove = append(remove, subnetPGATag)
		}
	}

	if req.SecondaryIPRanges != nil {
		if len(req.SecondaryIPRanges) == 0 {
			remove = append(remove, subnetSecondaryTag)
		} else if b, err := json.Marshal(req.SecondaryIPRanges); err == nil {
			set[subnetSecondaryTag] = string(b)
		}
	}

	if req.Description != "" {
		set[subnetDescTag] = req.Description
	}

	if req.Role != "" {
		set[subnetRoleTag] = req.Role
	}

	if req.flowLogs != "" {
		set[subnetLogConfigTag] = req.flowLogs
	} else if len(req.LogConfig) > 0 {
		remove = append(remove, subnetLogConfigTag)
	}

	return set, remove
}

// subnetCIDRExpander is the optional provider capability for widening a
// subnetwork's primary IP range. Discovered by type assertion (mirroring
// VPCAttributes/SubnetAttributes); GCP's expandIpCidrRange has no cross-cloud
// analog, so it stays out of the portable Networking interface.
type subnetCIDRExpander interface {
	ExpandSubnetCIDR(ctx context.Context, id, cidr string) error
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) expandSubnetIPCIDR(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	h.subnetMu.Lock()
	defer h.subnetMu.Unlock()

	s, err := findSubnetByName(r.Context(), h.net, rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	var req expandIPCIDRRequest

	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	if req.IPCIDRRange == "" {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "ipCidrRange required")
		return
	}

	h.peeringMu.Lock()
	defer h.peeringMu.Unlock()

	if err := h.checkExpandedRange(r.Context(), s, req.IPCIDRRange); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	expander, ok := h.net.(subnetCIDRExpander)
	if !ok {
		gcprest.WriteError(w, http.StatusNotImplemented, "notImplemented",
			"subnetwork range expansion not supported")

		return
	}

	if err := expander.ExpandSubnetCIDR(r.Context(), s.ID, req.IPCIDRRange); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if err := h.net.UpdateSubnetTags(r.Context(), s.ID, map[string]string{subnetGenTag: nextGeneration(s.Tags)}); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	op := h.ops.RecordDone(hostOf(r), rp.Project, gcprest.ScopeRegions, rp.ScopeName,
		"subnetworks", rp.ResourceName, expandAction)

	gcprest.WriteJSON(w, http.StatusOK, op)
}

// checkExpandedRange validates the new primary range of an expansion: it must
// strictly contain the current one (expandIpCidrRange only grows a range), be a
// network-aligned range of a valid size, and not overlap any other range of the network.
func (h *Handler) checkExpandedRange(ctx context.Context, s *netdriver.SubnetInfo, cidr string) error {
	if err := validateSuperset(s.CIDRBlock, cidr); err != nil {
		return err
	}

	n, ok := parseCIDR(cidr)
	if !ok {
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid value for field 'ipCidrRange': '%s'. Invalid CIDR range.", cidr)
	}

	if !validSubnetMask(n) {
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid value for field 'ipCidrRange': '%s'. %s", cidr, subnetMaskDetail)
	}

	var secondary []secondaryRange

	if raw := s.Tags[subnetSecondaryTag]; raw != "" {
		_ = json.Unmarshal([]byte(raw), &secondary)
	}

	return h.checkSubnetRanges(ctx, s.VPCID, s.ID, cidr, secondary)
}

// validateSuperset reports whether expanded strictly contains current: the
// same-base, broader-prefix relationship GCP requires of expandIpCidrRange.
func validateSuperset(current, expanded string) error {
	_, curNet, err := net.ParseCIDR(current)
	if err != nil {
		return cerrors.Newf(cerrors.InvalidArgument, "current range %q is not a valid CIDR", current)
	}

	_, newNet, err := net.ParseCIDR(expanded)
	if err != nil {
		return cerrors.Newf(cerrors.InvalidArgument, "range %q is not a valid CIDR", expanded)
	}

	curOnes, _ := curNet.Mask.Size()
	newOnes, _ := newNet.Mask.Size()

	if newOnes >= curOnes || !newNet.Contains(curNet.IP) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"range %q must be a superset of the current range %q", expanded, current)
	}

	return nil
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) aggregatedListSubnetworks(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	infos, err := h.net.DescribeSubnets(r.Context(), nil)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	host := hostOf(r)
	all := make([]gcplist.Scoped[subnetworkResponse], 0, len(infos))

	for i := range infos {
		region := infos[i].AvailabilityZone

		scope := rp
		scope.Scope = gcprest.ScopeRegions
		scope.ScopeName = region
		scope.ResourceName = tagOr(infos[i].Tags, subnetNameTag, infos[i].ID)

		all = append(all, gcplist.Scoped[subnetworkResponse]{
			Scope: "regions/" + region, Item: toSubnetworkResponse(&infos[i], scope, host),
		})
	}

	grouped, next, ok := gcplist.AggregatedPage(w, r, all, func(s subnetworkResponse) string { return s.Name })
	if !ok {
		return
	}

	items := make(map[string]subnetworksScopedList, len(grouped))
	for key, list := range grouped {
		items[key] = subnetworksScopedList{Subnetworks: list}
	}

	// Real GCP always includes a global bucket; subnetworks are regional, so it
	// carries a NO_RESULTS_ON_PAGE warning rather than any items.
	if _, ok := items[gcprest.ScopeGlobal]; !ok {
		items[gcprest.ScopeGlobal] = subnetworksScopedList{
			Warning: &scopedWarning{Code: noResultsOnPageStr, Message: noGlobalResultsMsg},
		}
	}

	gcprest.WriteJSON(w, http.StatusOK, subnetworkAggregatedListResponse{
		Kind:          "compute#subnetworkAggregatedList",
		ID:            "projects/" + rp.Project + "/aggregated/subnetworks",
		Items:         items,
		SelfLink:      host + "/compute/v1/projects/" + rp.Project + "/aggregated/subnetworks",
		NextPageToken: next,
	})
}

// Firewall operations.

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) insertFirewall(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if rp.Scope != gcprest.ScopeGlobal {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "firewalls are global")
		return
	}

	var req firewallRequest

	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	if !checkFirewallInsert(w, &req) {
		return
	}

	// A firewall name is unique per project; a duplicate insert must 409 rather
	// than silently shadow the existing rule (get/delete would only ever resolve
	// the first match, leaking the shadow).
	if _, err := findFirewallByName(r.Context(), h.net, req.Name); err == nil {
		gcprest.WriteError(w, http.StatusConflict, "alreadyExists",
			"firewall "+req.Name+" already exists")

		return
	}

	applyFirewallDefaults(&req)

	if req.Network == "" {
		req.Network = defaultFirewallNetwork
	}

	// Firewalls map onto driver SecurityGroups; the driver requires a VPC ID.
	// Real GCP defaults an omitted network to global/networks/default and
	// rejects an unknown network with 404 rather than fabricating a VPC.
	vpcID, err := resolveNetwork(r.Context(), h.net, req.Network)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	// The driver's SecurityGroup model can't express GCP's firewall shape
	// (allowed/denied/direction/priority/targetTags), so persist the rule spec
	// verbatim in a reserved tag and reconstruct it on read. Without this a
	// created firewall reads back with no rules.
	tags := map[string]string{firewallNameTag: req.Name, createdAtTag: nowRFC3339()}
	if spec := marshalFirewallSpec(&req); spec != "" {
		tags[firewallSpecTag] = spec
	}

	cfg := netdriver.SecurityGroupConfig{
		Name:        req.Name,
		Description: derefStr(req.Description),
		VPCID:       vpcID,
		Tags:        tags,
	}

	sg, err := h.net.CreateSecurityGroup(r.Context(), cfg)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	op := h.ops.RecordDoneTarget(hostOf(r), rp.Project, gcprest.ScopeGlobal, "",
		"firewalls", req.Name, numericID(sg.ID), "insert")

	gcprest.WriteJSON(w, http.StatusOK, op)
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) getFirewall(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	f, err := findFirewallByName(r.Context(), h.net, rp.ResourceName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toFirewallResponse(f, rp, hostOf(r)))
}

//nolint:gocritic,dupl // rp is a request-scoped value; list-shape duplicates by-design across resources
func (h *Handler) listFirewalls(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	infos, err := h.net.DescribeSecurityGroups(r.Context(), nil)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	host := hostOf(r)
	items := make([]firewallResponse, 0, len(infos))

	for i := range infos {
		scope := rp
		scope.ResourceName = tagOr(infos[i].Tags, firewallNameTag, infos[i].ID)

		items = append(items, toFirewallResponse(&infos[i], scope, host))
	}

	page, next, ok := gcplist.FilterPage(w, r, items, func(f firewallResponse) string { return f.Name })
	if !ok {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, firewallListResponse{
		Kind:          "compute#firewallList",
		ID:            "projects/" + rp.Project + "/global/firewalls",
		Items:         page,
		NextPageToken: next,
		SelfLink:      gcprest.SelfLink(host, rp.Project, gcprest.ScopeGlobal, "", "firewalls", ""),
	})
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) deleteFirewall(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	f, err := findFirewallByName(r.Context(), h.net, rp.ResourceName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if err := h.net.DeleteSecurityGroup(r.Context(), f.ID); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	op := h.ops.RecordDone(hostOf(r), rp.Project, gcprest.ScopeGlobal, "",
		"firewalls", rp.ResourceName, "delete")

	gcprest.WriteJSON(w, http.StatusOK, op)
}

// applyFirewallDefaults stamps the defaults GCP fills in when a firewall body
// omits them, so the resource reads back with a concrete direction/priority.
// Priority 0 is a valid GCP value (highest precedence), so only an omitted
// priority (nil) defaults to 1000; forcing 0 to 1000 would alter rule
// precedence and drive a perpetual terraform diff.
func applyFirewallDefaults(req *firewallRequest) {
	if req.Direction == "" {
		req.Direction = defaultFirewallDirection
	}

	if req.Priority == nil {
		p := defaultFirewallPriority
		req.Priority = &p
	}
}

// patchFirewall applies GCP merge-patch semantics to the stored firewall spec:
// only fields present in the patch body overwrite the existing rule, so a
// caller adjusting one field (e.g. allowed) keeps everything else intact.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) patchFirewall(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	h.writeFirewall(w, r, rp, "patch", mergeFirewallPatch)
}

// updateFirewall implements firewalls.update (PUT): the body replaces the whole
// rule, so fields it omits fall back to their GCP defaults rather than keeping
// the old values. The network and direction are immutable and are kept when the
// body omits them.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) updateFirewall(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	h.writeFirewall(w, r, rp, "update", replaceFirewallSpec)
}

// replaceFirewallSpec overwrites spec with the full PUT body.
func replaceFirewallSpec(spec *firewallSpec, req *firewallRequest) {
	network := spec.Network
	req.Direction = spec.Direction

	applyFirewallDefaults(req)

	*spec = specFromFirewallRequest(req)
	spec.Network = network

	desc := derefStr(req.Description)
	spec.Description = &desc
}

// writeFirewall loads the named firewall's stored spec, lets apply rewrite it
// from the request body, and persists the result.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) writeFirewall(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath,
	opType string, apply func(spec *firewallSpec, req *firewallRequest)) {
	f, err := findFirewallByName(r.Context(), h.net, rp.ResourceName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	var req firewallRequest

	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	spec := h.storedFirewallSpec(r.Context(), f)

	if !checkFirewallFields(w, &req) ||
		!checkFirewallNetworkUnchanged(w, rp.Project, spec.Network, req.Network) ||
		!checkFirewallDirectionUnchanged(w, spec.Direction, req.Direction) {
		return
	}

	apply(&spec, &req)

	if !checkFirewallRules(w, spec.Allowed, spec.Denied) {
		return
	}

	b, mErr := json.Marshal(spec)
	if mErr != nil {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "malformed firewall body")
		return
	}

	if err := h.net.UpdateSecurityGroupTags(r.Context(), f.ID,
		map[string]string{firewallSpecTag: string(b)}); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	op := h.ops.RecordDone(hostOf(r), rp.Project, gcprest.ScopeGlobal, "",
		"firewalls", rp.ResourceName, opType)

	gcprest.WriteJSON(w, http.StatusOK, op)
}

// storedFirewallSpec returns the stored spec of a firewall, with the fields that
// a rule may have been stored without filled in from the security group.
func (h *Handler) storedFirewallSpec(ctx context.Context, f *netdriver.SecurityGroupInfo) firewallSpec {
	spec, _ := unmarshalFirewallSpec(f.Tags[firewallSpecTag])
	if spec.Description == nil {
		// Rules stored before the description moved into the spec keep it on
		// the security group; seed the spec so a merge patch preserves it.
		desc := f.Description
		spec.Description = &desc
	}

	if spec.Network == "" {
		// Rules stored without a network in the spec still belong to one.
		spec.Network = h.networkRef(ctx, f.VPCID)
	}

	if spec.Direction == "" {
		// Rules stored without a direction in the spec have the default one.
		spec.Direction = defaultFirewallDirection
	}

	return spec
}

// networkRef returns the partial URL of the network with the given driver id, or
// "" when it does not exist.
func (h *Handler) networkRef(ctx context.Context, vpcID string) string {
	vpcs, err := h.net.DescribeVPCs(ctx, []string{vpcID})
	if err != nil || len(vpcs) == 0 {
		return ""
	}

	return "global/networks/" + tagOr(vpcs[0].Tags, netNameTag, vpcs[0].ID)
}

// mergeFirewallPatch overwrites only the spec fields the patch actually
// carries. Scalars merge when non-empty; slices and pointers merge when
// present (non-nil); a null clears the field, matching GCP's JSON merge-patch
// handling.
func mergeFirewallPatch(spec *firewallSpec, req *firewallRequest) {
	mergeFirewallScalars(spec, req)
	mergeFirewallCollections(spec, req)
	clearNullFirewallFields(spec, req.nulls)
}

// clearNullFirewallFields resets the mutable fields a patch sets to null to
// their unset values. A null for the immutable network or direction is ignored.
func clearNullFirewallFields(spec *firewallSpec, nulls map[string]bool) {
	for name, reset := range map[string]func(){
		"description":           func() { spec.Description = new(string) },
		"priority":              func() { spec.Priority = defaultFirewallPriority },
		"allowed":               func() { spec.Allowed = nil },
		"denied":                func() { spec.Denied = nil },
		"sourceRanges":          func() { spec.SourceRanges = nil },
		"destinationRanges":     func() { spec.DestinationRanges = nil },
		"sourceTags":            func() { spec.SourceTags = nil },
		"targetTags":            func() { spec.TargetTags = nil },
		"sourceServiceAccounts": func() { spec.SourceServiceAccounts = nil },
		"targetServiceAccounts": func() { spec.TargetServiceAccounts = nil },
		"logConfig":             func() { spec.LogConfig = nil },
		"disabled":              func() { spec.Disabled = nil },
	} {
		if nulls[name] {
			reset()
		}
	}
}

// mergeFirewallScalars merges the scalar and single-value firewall fields.
func mergeFirewallScalars(spec *firewallSpec, req *firewallRequest) {
	if req.Description != nil {
		desc := *req.Description
		spec.Description = &desc
	}

	if req.Priority != nil {
		spec.Priority = *req.Priority
	}

	if req.LogConfig != nil {
		spec.LogConfig = req.LogConfig
	}

	if req.Disabled != nil {
		spec.Disabled = req.Disabled
	}
}

// mergeFirewallCollections merges the rule and list-valued firewall fields.
func mergeFirewallCollections(spec *firewallSpec, req *firewallRequest) {
	if req.Allowed != nil {
		spec.Allowed = req.Allowed
	}

	if req.Denied != nil {
		spec.Denied = req.Denied
	}

	if req.SourceRanges != nil {
		spec.SourceRanges = req.SourceRanges
	}

	if req.DestinationRanges != nil {
		spec.DestinationRanges = req.DestinationRanges
	}

	if req.SourceTags != nil {
		spec.SourceTags = req.SourceTags
	}

	if req.TargetTags != nil {
		spec.TargetTags = req.TargetTags
	}

	if req.SourceServiceAccounts != nil {
		spec.SourceServiceAccounts = req.SourceServiceAccounts
	}

	if req.TargetServiceAccounts != nil {
		spec.TargetServiceAccounts = req.TargetServiceAccounts
	}
}

// Lookup helpers.

func findNetByName(ctx context.Context, n netdriver.Networking, name string) (*netdriver.VPCInfo, error) {
	infos, err := n.DescribeVPCs(ctx, nil)
	if err != nil {
		return nil, err
	}

	for i := range infos {
		if tagOr(infos[i].Tags, netNameTag, "") == name {
			return &infos[i], nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "network %s not found", name)
}

// findSubnetByName resolves a subnetwork by name scoped to a region. Two
// subnetworks in different regions may share a name, so region must
// disambiguate (real GCP scopes subnetwork get/delete by region). An empty
// region matches on name alone.
func findSubnetByName(ctx context.Context, n netdriver.Networking, name, region string) (*netdriver.SubnetInfo, error) {
	infos, err := n.DescribeSubnets(ctx, nil)
	if err != nil {
		return nil, err
	}

	for i := range infos {
		if tagOr(infos[i].Tags, subnetNameTag, "") != name {
			continue
		}

		if region != "" && infos[i].AvailabilityZone != region {
			continue
		}

		return &infos[i], nil
	}

	return nil, cerrors.Newf(cerrors.NotFound, "subnetwork %s not found", name)
}

// networkInUseMessage renders the user-facing resourceInUseByAnotherResource
// body for a network delete the provider rejected, naming the first referencing
// child (subnetwork, then firewall) by the real resource name the caller typed
// rather than the internal driver id the provider's error carries. The guard
// itself lives in the provider (vpc.Mock.DeleteVPC); this only re-derives the
// name for the message. If the child was removed between the reject and this
// scan, it falls back to a generic phrasing.
func (h *Handler) networkInUseMessage(ctx context.Context, vpcID, netName string) string {
	usedBy := func(child string) string {
		return "The network resource '" + netName + "' is already being used by '" + child + "'"
	}

	if subs, err := h.net.DescribeSubnets(ctx, nil); err == nil {
		for i := range subs {
			if subs[i].VPCID == vpcID {
				return usedBy(tagOr(subs[i].Tags, subnetNameTag, subs[i].ID))
			}
		}
	}

	if fws, err := h.net.DescribeSecurityGroups(ctx, nil); err == nil {
		for i := range fws {
			if fws[i].VPCID == vpcID {
				name := fws[i].Name
				if name == "" {
					name = tagOr(fws[i].Tags, firewallNameTag, fws[i].ID)
				}

				return usedBy(name)
			}
		}
	}

	return "The network resource '" + netName + "' is already being used by another resource"
}

// These mirror the tag keys the compute wire handler stamps on each instance
// (server/gcp/compute) so this handler can name an in-subnet instance in the
// delete-in-use error without importing the compute server package.
const (
	instNameTag    = "cloudemu:gcpName"
	instZoneTag    = "cloudemu:gcp:zone"
	instProjectTag = "cloudemu:gcp:project"
)

// instanceInSubnet returns the self-link of the first instance whose
// networkInterfaces subnet references the given subnet (by name, scoped to the
// subnet's region and project), or "" when none. It underpins the delete-in-use
// guard for subnetworks. Instances of every project are scanned, because a
// Shared VPC service-project VM may use a host-project subnet, but each counts
// only when its subnet reference resolves to the subnet's own project. A nil
// compute driver (compute not wired) reports no users.
func (h *Handler) instanceInSubnet(ctx context.Context, host, project, subnetName, region string) (string, error) {
	if h.compute == nil {
		return "", nil
	}

	instances, err := h.compute.DescribeInstances(projectctx.AllProjects(ctx), nil, nil)
	if err != nil {
		return "", err
	}

	for i := range instances {
		if !subnetRefMatches(instances[i].SubnetID, subnetName, region) {
			continue
		}

		instProject := tagOr(instances[i].Tags, instProjectTag, project)
		refProject := projectctx.FromPath(instances[i].SubnetID)

		if refProject == "" {
			refProject = instProject
		}

		if refProject != project {
			continue
		}

		name := tagOr(instances[i].Tags, instNameTag, instances[i].ID)
		zone := tagOr(instances[i].Tags, instZoneTag, "")

		return gcprest.SelfLink(host, instProject, gcprest.ScopeZones, zone, "instances", name), nil
	}

	return "", nil
}

// subnetRefMatches reports whether a raw instance subnet reference (a bare name,
// a relative path, or a full self-link of the form ".../regions/{r}/subnetworks/{n}")
// points at the subnet identified by name and region. When the ref carries a
// region segment it must match; a bare-name ref matches on name alone.
func subnetRefMatches(ref, name, region string) bool {
	if ref == "" || lastSegment(ref) != name {
		return false
	}

	if idx := strings.Index(ref, "/regions/"); idx >= 0 {
		rest := ref[idx+len("/regions/"):]
		if slash := strings.Index(rest, "/"); slash >= 0 {
			return rest[:slash] == region
		}
	}

	return true
}

func findFirewallByName(ctx context.Context, n netdriver.Networking, name string) (*netdriver.SecurityGroupInfo, error) {
	infos, err := n.DescribeSecurityGroups(ctx, nil)
	if err != nil {
		return nil, err
	}

	for i := range infos {
		if tagOr(infos[i].Tags, firewallNameTag, "") == name {
			return &infos[i], nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "firewall %s not found", name)
}

// resolveNetwork translates a GCP network self-link or relative path into the
// driver-internal VPC ID. The SDK passes paths like
// "projects/{p}/global/networks/{name}" or full URLs.
func resolveNetwork(ctx context.Context, n netdriver.Networking, ref string) (string, error) {
	if ref == "" {
		return "", nil
	}

	// Extract the trailing /networks/{name} segment if present.
	const marker = "/networks/"

	idx := -1

	for i := len(ref) - len(marker); i >= 0; i-- {
		if ref[i:i+len(marker)] == marker {
			idx = i
			break
		}
	}

	name := ref
	if idx >= 0 {
		name = ref[idx+len(marker):]
	}

	v, err := findNetByName(ctx, n, name)
	if err != nil {
		return "", err
	}

	return v.ID, nil
}

// Response shaping.

// subnetLinksByNetwork maps each network's driver id to the sorted self-links
// of its subnetworks, the subnetworks[] a network GET returns.
func (h *Handler) subnetLinksByNetwork(ctx context.Context, project, host string) map[string][]string {
	out := map[string][]string{}

	subnets, err := h.net.DescribeSubnets(ctx, nil)
	if err != nil {
		return out
	}

	for i := range subnets {
		s := &subnets[i]
		out[s.VPCID] = append(out[s.VPCID], gcprest.SelfLink(host, project, gcprest.ScopeRegions,
			s.AvailabilityZone, resourceSubnetworks, tagOr(s.Tags, subnetNameTag, s.ID)))
	}

	for _, links := range out {
		sort.Strings(links)
	}

	return out
}

//nolint:gocritic // rp is a request-scoped value
func toNetworkResponse(info *netdriver.VPCInfo, rp gcprest.ResourcePath, host string) networkResponse {
	name := tagOr(info.Tags, netNameTag, info.ID)

	resp := networkResponse{
		Kind:                                  "compute#network",
		ID:                                    numericID(info.ID),
		Name:                                  name,
		Description:                           info.Tags[netDescTag],
		AutoCreateSubnetworks:                 info.Tags[autoSubnetTag] == trueValue,
		CreationTimestamp:                     info.Tags[createdAtTag],
		SelfLink:                              gcprest.SelfLink(host, rp.Project, gcprest.ScopeGlobal, "", "networks", name),
		NetworkFirewallPolicyEnforcementOrder: fwPolicyOrderOr(info.Tags[netFwOrderTag]),
	}

	// IPv4Range belongs only to a legacy network. None can be created any more,
	// but a snapshot saved by an older version can hold one. A modern auto/custom
	// network omits it (emitting it would wrongly read as legacy and conflict with
	// autoCreateSubnetworks). Legacy networks predate routingConfig/mtu, so they
	// carry neither; a modern network always reads back both, defaulting to
	// REGIONAL routing and a 1460-byte MTU when the insert omitted them. Real
	// GCP always populates them, so omitting the default reads as a perpetual
	// Terraform diff on routing_mode/mtu.
	if info.Tags[legacyNetTag] == trueValue {
		resp.IPv4Range = info.CIDRBlock
		return resp
	}

	resp.RoutingConfig = &networkRoutingConfig{
		RoutingMode: tagOr(info.Tags, netRoutingModeTag, defaultRoutingMode),
	}

	resp.Mtu = defaultNetworkMTU

	if m := info.Tags[netMtuTag]; m != "" {
		if v, err := strconv.ParseInt(m, 10, 32); err == nil {
			resp.Mtu = int32(v)
		}
	}

	return resp
}

// fwPolicyOrderOr returns the stored networkFirewallPolicyEnforcementOrder,
// defaulting to GCP's AFTER_CLASSIC_FIREWALL when the network did not record one.
func fwPolicyOrderOr(stored string) string {
	if stored != "" {
		return stored
	}

	return defaultFwPolicyOrder
}

// lastSegment returns the final path/URL segment (e.g. a network self-link or
// partial ref reduced to its bare name).
func lastSegment(ref string) string {
	if i := strings.LastIndex(ref, "/"); i >= 0 {
		return ref[i+1:]
	}

	return ref
}

//nolint:gocritic // rp is a request-scoped value
func toSubnetworkResponse(info *netdriver.SubnetInfo, rp gcprest.ResourcePath, host string) subnetworkResponse {
	name := tagOr(info.Tags, subnetNameTag, info.ID)
	region := rp.ScopeName

	if region == "" {
		region = info.AvailabilityZone
	}

	resp := subnetworkResponse{
		Kind:                  "compute#subnetwork",
		ID:                    numericID(info.ID),
		Name:                  name,
		IPCIDRRange:           info.CIDRBlock,
		Region:                host + "/compute/v1/projects/" + rp.Project + "/regions/" + region,
		SelfLink:              gcprest.SelfLink(host, rp.Project, gcprest.ScopeRegions, region, "subnetworks", name),
		GatewayAddress:        gatewayAddress(info.CIDRBlock),
		Purpose:               tagOr(info.Tags, subnetPurposeTag, defaultSubnetPurpose),
		StackType:             tagOr(info.Tags, subnetStackTag, defaultStackType),
		PrivateIPGoogleAccess: info.Tags[subnetPGATag] == trueValue,
		Description:           info.Tags[subnetDescTag],
		Fingerprint:           subnetFingerprint(info),
		Role:                  subnetRole(info.Tags),
		CreationTimestamp:     info.Tags[createdAtTag],
	}

	if c := storedLogConfig(info.Tags); c != nil {
		resp.LogConfig = c
		resp.EnableFlowLogs = c.Enable
	}

	if s := info.Tags[subnetSecondaryTag]; s != "" {
		var ranges []secondaryRange
		if err := json.Unmarshal([]byte(s), &ranges); err == nil {
			resp.SecondaryIPRanges = ranges
		}
	}

	// Echo the parent network self-link so clients can discover a subnet's
	// network (real GCP always returns it).
	if net := info.Tags[subnetNetworkTag]; net != "" {
		resp.Network = gcprest.SelfLink(host, rp.Project, gcprest.ScopeGlobal, "", "networks", net)
	}

	return resp
}

// gatewayAddress returns the first usable host of a CIDR. GCP assigns it as
// the subnet's default gateway. Returns "" for a malformed range.
func gatewayAddress(cidr string) string {
	_, ipNet, err := net.ParseCIDR(cidr)
	if err != nil {
		return ""
	}

	base := ipNet.IP.To4()
	if base == nil {
		base = ipNet.IP.To16()
		if base == nil {
			return ""
		}
	}

	gw := append(net.IP(nil), base...)
	gw[len(gw)-1]++

	return gw.String()
}

// fingerprintOf returns a stable, non-empty base64 fingerprint. GCP requires
// the current fingerprint on patch/update calls, so a resource missing one
// cannot be modified.
func fingerprintOf(parts ...string) string {
	h := fnv.New64a()
	for _, p := range parts {
		_, _ = h.Write([]byte(p))
		_, _ = h.Write([]byte{0})
	}

	var b [8]byte

	binary.BigEndian.PutUint64(b[:], h.Sum64())

	return base64.StdEncoding.EncodeToString(b[:])
}

//nolint:gocritic // rp is a request-scoped value
func toFirewallResponse(info *netdriver.SecurityGroupInfo, rp gcprest.ResourcePath, host string) firewallResponse {
	name := tagOr(info.Tags, firewallNameTag, info.ID)

	resp := firewallResponse{
		Kind:              "compute#firewall",
		ID:                numericID(info.ID),
		Name:              name,
		Description:       info.Description,
		CreationTimestamp: info.Tags[createdAtTag],
		SelfLink:          gcprest.SelfLink(host, rp.Project, gcprest.ScopeGlobal, "", "firewalls", name),
	}

	if spec, ok := unmarshalFirewallSpec(info.Tags[firewallSpecTag]); ok {
		if spec.Description != nil {
			resp.Description = *spec.Description
		}

		if spec.Network != "" {
			resp.Network = gcprest.SelfLink(host, rp.Project, gcprest.ScopeGlobal, "", resourceNetworks, lastSegment(spec.Network))
		}

		resp.Priority = spec.Priority
		resp.Direction = spec.Direction
		resp.Allowed = spec.Allowed
		resp.Denied = spec.Denied
		resp.SourceRanges = spec.SourceRanges
		resp.DestinationRanges = spec.DestinationRanges
		resp.SourceTags = spec.SourceTags
		resp.TargetTags = spec.TargetTags
		resp.SourceServiceAccounts = spec.SourceServiceAccounts
		resp.TargetServiceAccounts = spec.TargetServiceAccounts
		resp.LogConfig = spec.LogConfig
		resp.Disabled = spec.Disabled
	}

	return resp
}

// firewallSpec is the GCP firewall rule shape persisted verbatim (as JSON in a
// reserved tag) because the driver's SecurityGroup model can't express it.
type firewallSpec struct {
	Network               string             `json:"network,omitempty"`
	Priority              int                `json:"priority,omitempty"`
	Direction             string             `json:"direction,omitempty"`
	Allowed               []firewallRule     `json:"allowed,omitempty"`
	Denied                []firewallRule     `json:"denied,omitempty"`
	SourceRanges          []string           `json:"sourceRanges,omitempty"`
	DestinationRanges     []string           `json:"destinationRanges,omitempty"`
	SourceTags            []string           `json:"sourceTags,omitempty"`
	TargetTags            []string           `json:"targetTags,omitempty"`
	SourceServiceAccounts []string           `json:"sourceServiceAccounts,omitempty"`
	TargetServiceAccounts []string           `json:"targetServiceAccounts,omitempty"`
	LogConfig             *firewallLogConfig `json:"logConfig,omitempty"`
	Disabled              *bool              `json:"disabled,omitempty"`
	// Description is set once a patch or update has written it; nil means the
	// rule's insert-time description on the security group is current.
	Description *string `json:"description,omitempty"`
}

func marshalFirewallSpec(req *firewallRequest) string {
	spec := specFromFirewallRequest(req)

	b, err := json.Marshal(spec)
	if err != nil {
		return ""
	}

	return string(b)
}

// specFromFirewallRequest projects a wire request onto the stored spec shape.
func specFromFirewallRequest(req *firewallRequest) firewallSpec {
	return firewallSpec{
		Network:               req.Network,
		Priority:              derefInt(req.Priority),
		Direction:             req.Direction,
		Allowed:               req.Allowed,
		Denied:                req.Denied,
		SourceRanges:          req.SourceRanges,
		DestinationRanges:     req.DestinationRanges,
		SourceTags:            req.SourceTags,
		TargetTags:            req.TargetTags,
		SourceServiceAccounts: req.SourceServiceAccounts,
		TargetServiceAccounts: req.TargetServiceAccounts,
		LogConfig:             req.LogConfig,
		Disabled:              req.Disabled,
	}
}

func unmarshalFirewallSpec(s string) (firewallSpec, bool) {
	if s == "" {
		return firewallSpec{}, false
	}

	var spec firewallSpec
	if err := json.Unmarshal([]byte(s), &spec); err != nil {
		return firewallSpec{}, false
	}

	return spec, true
}

// derefStr returns the pointed-to string, or "" when the pointer is nil.
func derefStr(p *string) string {
	if p == nil {
		return ""
	}

	return *p
}

// derefInt returns the pointed-to int, or 0 when the pointer is nil.
func derefInt(p *int) int {
	if p == nil {
		return 0
	}

	return *p
}

func tagOr(m map[string]string, key, fallback string) string {
	if v, ok := m[key]; ok {
		return v
	}

	return fallback
}

// numericID returns a stable uint64-shaped string derived from a driver ID.
// GCP wire IDs are uint64 and proto JSON unmarshalling rejects anything else.
// The top bit is cleared because Terraform reads subnetwork_id into an int64.
func numericID(driverID string) string {
	const fnvOffset uint64 = 14695981039346656037

	const fnvPrime uint64 = 1099511628211

	h := fnvOffset
	for i := 0; i < len(driverID); i++ {
		h ^= uint64(driverID[i])
		h *= fnvPrime
	}

	return strconv.FormatUint(h&math.MaxInt64, 10)
}

func hostOf(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}

	return scheme + "://" + r.Host
}
