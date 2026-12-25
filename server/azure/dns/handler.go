// Package dns implements the Azure DNS (Microsoft.Network/dnsZones) ARM REST
// API as a server.Handler. Real
// github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/dns/armdns clients
// configured with a custom endpoint hit this handler the same way they hit
// management.azure.com, driving the shared dns driver.
//
// Azure DNS shares the Microsoft.Network ARM provider with the VNet handler
// (server/azure/network), but on a disjoint resource type: this handler
// claims dnsZones while the network handler claims virtualNetworks /
// networkSecurityGroups / locations, so registration order between the two is
// unconstrained. Both must register before the permissive BlobStorage
// fallback.
//
// Azure addresses zones by their user-assigned name in the URL
// (…/dnsZones/{zoneName}), while the dns driver keys zones on a generated
// zone-<uuid> id. The handler resolves the SDK-facing name to the driver id via
// a ListZones scan (resolveZoneID) so callers never see the internal id.
//
// Coverage:
//
//	PUT    .../dnsZones/{z}                              : Zones.CreateOrUpdate
//	PATCH  .../dnsZones/{z}                              : Zones.Update (tags merge)
//	GET    .../dnsZones/{z}                              : Zones.Get
//	DELETE .../dnsZones/{z}                              : Zones.Delete (LRO, completes inline)
//	GET    .../providers/Microsoft.Network/dnsZones      : Zones.List (subscription scope)
//	GET    .../resourceGroups/{rg}/…/dnsZones            : Zones.ListByResourceGroup
//	PUT    .../dnsZones/{z}/{type}/{name}                : RecordSets.CreateOrUpdate
//	PATCH  .../dnsZones/{z}/{type}/{name}                : RecordSets.Update (merge supplied)
//	GET    .../dnsZones/{z}/{type}/{name}                : RecordSets.Get
//	DELETE .../dnsZones/{z}/{type}/{name}                : RecordSets.Delete
//	GET    .../dnsZones/{z}/recordsets|all               : RecordSets.ListByDnsZone / ListAllByDnsZone
package dns

import (
	"context"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	dnsdriver "github.com/stackshy/cloudemu/v2/services/dns/driver"
)

const (
	providerName = "Microsoft.Network"
	// typeZones is the RG-scoped resource type. Azure serializes the
	// subscription-scoped list path in lowercase ("dnszones"), so matching is
	// case-insensitive.
	typeZones = "dnsZones"

	// subRecordSets and subAll are the record-set list sub-paths.
	subRecordSets = "recordsets"
	subAll        = "all"

	// childMaxDepth is the deepest child route: dnsZones/{z}/{type}/{name}.
	childMaxDepth = 3
)

// Handler serves Microsoft.Network/dnsZones ARM requests against a dns driver.
type Handler struct {
	dns dnsdriver.DNS
}

// atomicRecordUpserter is the optional capability the Azure dns.Mock exposes
// for a single-lock CreateOrUpdate that atomically evaluates a record set's
// If-Match/If-None-Match preconditions against its current ETag before minting
// a fresh one and writing, closing the TOCTOU a separate GetRecord followed by
// a Create-or-Update call would leave open between two concurrent PUTs. The
// production Azure dns.Mock always implements it; createOrUpdateRecordSet falls
// back to the plain (non-atomic, precondition-less) two-call upsert for any
// driver that doesn't, so the handler stays usable against a minimal test
// double too.
type atomicRecordUpserter interface {
	UpsertRecordAtomic(ctx context.Context, cfg dnsdriver.RecordConfig, ifMatch, ifNoneMatch string) (
		info *dnsdriver.RecordInfo, created bool, err error)
}

// conditionalRecordDeleter is the optional capability the Azure dns.Mock
// exposes for a Delete that honors RecordSets.Delete's If-Match precondition.
// deleteRecordSet falls back to the plain unconditional DeleteRecord (silently
// ignoring any If-Match header) for a driver that doesn't implement it.
type conditionalRecordDeleter interface {
	DeleteRecordAtomic(ctx context.Context, zoneID, name, recordType, ifMatch string) error
}

// rgPurger is the optional capability the Azure dns.Mock exposes for the
// resource-group delete cascade. The shared dns driver interface has no such
// method, so the handler reaches it by type assertion.
type rgPurger interface {
	PurgeResourceGroup(ctx context.Context, subscription, resourceGroup string) error
}

// New returns an Azure DNS handler backed by d.
func New(d dnsdriver.DNS) *Handler {
	return &Handler{dns: d}
}

// PurgeResourceGroup deletes every DNS zone, and its record sets, in the
// resource group, backing the resource-group cascade delete. A driver without
// the capability is reported as an error rather than silently skipped.
func (h *Handler) PurgeResourceGroup(ctx context.Context, subscription, resourceGroup string) error {
	p, ok := h.dns.(rgPurger)
	if !ok {
		return cerrors.Newf(cerrors.Unimplemented, "dns driver %T cannot purge a resource group", h.dns)
	}

	return p.PurgeResourceGroup(ctx, subscription, resourceGroup)
}

// isZonesType reports whether the ARM resource type is dnsZones, case-
// insensitively (the subscription-scoped list uses lowercase "dnszones").
func isZonesType(resourceType string) bool {
	return strings.EqualFold(resourceType, typeZones)
}

// Matches reports whether the handler serves r.
func (h *Handler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims accepts ARM URLs targeting Microsoft.Network/dnsZones. Disjoint from
// the network handler (virtualNetworks / networkSecurityGroups / locations) on
// the same provider, so registration order between them is unconstrained.
// Registered before the BlobStorage fallback.
func (*Handler) claims(r *http.Request) bool {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		return false
	}

	return rp.Provider == providerName && isZonesType(rp.ResourceType)
}

// Routes declares the ARM resource types the handler serves.
func (h *Handler) Routes() []server.Route {
	return server.ARMRoutes(providerName, h.claims, typeZones)
}

// ServeHTTP routes on the parsed path shape and method.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		azurearm.WriteError(w, http.StatusBadRequest, "InvalidPath", "malformed ARM path")
		return
	}

	// Collection list: no zone name (subscription- or RG-scoped list).
	if rp.ResourceName == "" {
		h.serveZoneCollection(w, r, &rp)
		return
	}

	if azurearm.TooDeep(w, r, &rp, childMaxDepth) {
		return
	}

	switch rp.SubResource {
	case "":
		h.serveZone(w, r, &rp)
	case subRecordSets, subAll:
		h.serveRecordSetCollection(w, r, &rp)
	default:
		// .../dnsZones/{zone}/{recordType}/{name}. The record type is itself
		// an ARM nested type, so an unknown one is InvalidResourceType.
		if !isRecordType(rp.SubResource) {
			azurearm.WriteUnknownType(w, r, &rp)
			return
		}

		h.serveRecordSet(w, r, &rp)
	}
}

// isRecordType reports whether seg names a public DNS record-set type
// (case-insensitive), including DS, NAPTR and TLSA from api 2023-07-01-preview.
func isRecordType(seg string) bool {
	switch strings.ToUpper(seg) {
	case "A", "AAAA", "CAA", "CNAME", "DS", "MX", "NAPTR", "NS", "PTR", "SOA", "SRV", "TLSA", "TXT":
		return true
	default:
		return false
	}
}

func (h *Handler) serveZoneCollection(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	h.listZones(w, r, rp)
}

func (h *Handler) serveZone(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	switch r.Method {
	case http.MethodPut:
		h.createOrUpdateZone(w, r, rp)
	case http.MethodPatch:
		h.patchZone(w, r, rp)
	case http.MethodGet:
		h.getZone(w, r, rp)
	case http.MethodDelete:
		h.deleteZone(w, r, rp)
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *Handler) serveRecordSetCollection(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	h.listRecordSets(w, r, rp)
}

func (h *Handler) serveRecordSet(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	// A type-only path (…/dnsZones/{zone}/{type} with no record name) is
	// RecordSets.ListByType: a type-filtered list of the zone's record sets,
	// not a single-record Get.
	if rp.SubResourceName == "" && r.Method == http.MethodGet {
		h.listRecordSetsByType(w, r, rp)
		return
	}

	switch r.Method {
	case http.MethodPut:
		h.createOrUpdateRecordSet(w, r, rp)
	case http.MethodPatch:
		h.patchRecordSet(w, r, rp)
	case http.MethodGet:
		h.getRecordSet(w, r, rp)
	case http.MethodDelete:
		h.deleteRecordSet(w, r, rp)
	default:
		writeMethodNotAllowed(w)
	}
}

func writeMethodNotAllowed(w http.ResponseWriter) {
	azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
}
