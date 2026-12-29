package driver

import (
	"context"
	"encoding/json"
	"net"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// compute.addresses (regional) and compute.globalAddresses reserve an IP: a
// static external IP, an internal IP in a subnetwork, or a Private Services
// Access / Private Service Connect range. The cross-cloud Networking model has
// no reserved-address resource with GCP's purpose/prefixLength shape, so the
// GCP provider stores it through this OPTIONAL, type-asserted capability,
// alongside its other state so it snapshots and restores with it. AWS and Azure
// do not implement it.

// GCPAddress is one reserved address, addressed by (Project, Scope, Name).
// Scope is "global" for a global address, otherwise the region name. Body is
// the address resource as served (compute#address JSON), including the labels
// and labelFingerprint the provider maintains.
type GCPAddress struct {
	Project string
	Scope   string
	Name    string
	Body    json.RawMessage
}

// GCPAddressStore is the GCP-only reserved-address surface.
type GCPAddressStore interface {
	// InsertGCPAddress stores a new address, returning AlreadyExists when the
	// (project, scope, name) is taken. The provider stamps labelFingerprint
	// from the body's labels, so a freshly inserted address already carries the
	// fingerprint setLabels requires.
	InsertGCPAddress(ctx context.Context, addr GCPAddress) error
	// GetGCPAddress returns the address, or NotFound.
	GetGCPAddress(ctx context.Context, project, scope, name string) (*GCPAddress, error)
	// ListGCPAddresses returns every address of a project in scope, or in every
	// scope when scope is empty. An empty project lists every project's, which
	// Shared VPC needs to see the IPs service projects hold in a host subnet.
	ListGCPAddresses(ctx context.Context, project, scope string) ([]GCPAddress, error)
	// DeleteGCPAddress removes the address, or returns NotFound.
	DeleteGCPAddress(ctx context.Context, project, scope, name string) error
	// AllocateGCPAddressIP hands out the next IP of the provider's synthetic
	// reserved range, for an address the caller did not pin to an IP.
	AllocateGCPAddressIP(ctx context.Context) (string, error)
	// SetGCPAddressLabels replaces the address's whole label set (an empty set
	// removes every label) and recomputes labelFingerprint. fingerprint must be
	// the current labelFingerprint: a missing or stale one returns
	// GCPReasonConditionNotMet with nothing changed. Returns NotFound when absent.
	SetGCPAddressLabels(ctx context.Context, project, scope, name string,
		labels map[string]string, fingerprint string) error
}

// ResolveGCPAddressIP returns the IP that field of an instance or a forwarding
// rule names. A literal IP is kept. A reference to a reserved address (a URL, a
// relative path, or a bare name in the caller's project and addrScope) resolves
// to the address's IP through n, or to NotFound. Anything else is
// InvalidArgument.
func ResolveGCPAddressIP(ctx context.Context, n Networking, project, addrScope, field, ref string) (string, error) {
	if net.ParseIP(ref) != nil {
		return ref, nil
	}

	invalid := cerrors.Newf(cerrors.InvalidArgument, "Invalid value for field '%s': '%s'. Invalid IP address.", field, ref)

	refScope, name, ok := splitAddressRef(ref)
	if !ok {
		return "", invalid
	}

	store, ok := NetworkingAs[GCPAddressStore](n)
	if !ok {
		return ref, nil
	}

	if refScope != "" {
		addrScope = refScope
	}

	if p := scope.FromPath(ref); p != "" {
		project = p
	}

	addr, err := store.GetGCPAddress(ctx, project, addrScope, name)
	if err != nil {
		return "", cerrors.Newf(cerrors.NotFound, "The resource '%s' was not found", ref)
	}

	var a struct {
		Address string `json:"address"`
	}

	if json.Unmarshal(addr.Body, &a) != nil || a.Address == "" {
		return "", invalid
	}

	return a.Address, nil
}

// splitAddressRef splits a reference to a reserved address into its scope,
// which is "" for a bare name, and its name. ok is false for anything else.
func splitAddressRef(ref string) (addrScope, name string, ok bool) {
	parent, name, isPath := cutLast(ref)
	if name == "" || strings.ContainsAny(name, " .:") {
		return "", "", false
	}

	if !isPath {
		return "", name, true
	}

	parent, collection, _ := cutLast(parent)
	_, addrScope, _ = cutLast(parent)

	return addrScope, name, collection == "addresses"
}

// cutLast cuts path around its last slash.
func cutLast(path string) (before, last string, found bool) {
	i := strings.LastIndex(path, "/")
	if i < 0 {
		return "", path, false
	}

	return path[:i], path[i+1:], true
}

// CheckGCPAddressFree refuses to delete a reserved address an instance holds.
// address and users are links.
func CheckGCPAddressFree(address string, users []string) error {
	if len(users) == 0 {
		return nil
	}

	return cerrors.NewReason(cerrors.FailedPrecondition, GCPReasonResourceInUse,
		"The address resource '"+address+"' is already being used by '"+users[0]+"'")
}
