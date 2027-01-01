package vpc

import (
	"context"
	"encoding/json"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// CheckNewRouterGCP implements driver.GCPNetworkChecks.
func (m *Mock) CheckNewRouterGCP(ctx context.Context, key driver.GCPNetKey, body json.RawMessage) error {
	if err := checkNewName(key.Name); err != nil {
		return err
	}

	if err := m.CheckRouterGCP(ctx, body); err != nil {
		return err
	}

	if err := checkRouterFields(body); err != nil {
		return err
	}

	if err := m.checkRouterProject(ctx, body); err != nil {
		return err
	}

	return m.checkNetNameFree(key, "router")
}

// checkRouterProject looks up the network of a new router in the project its
// reference names: the router keeps that reference.
func (m *Mock) checkRouterProject(ctx context.Context, body json.RawMessage) error {
	var b struct {
		Network string `json:"network"`
	}

	_ = json.Unmarshal(body, &b)

	project, name := peerOf(b.Network, m.project(ctx))
	if _, ok := m.findNetwork(project, name); !ok {
		return networkNotFound(b.Network)
	}

	return nil
}

// CheckRouterGCP implements driver.GCPNetworkChecks.
func (m *Mock) CheckRouterGCP(ctx context.Context, body json.RawMessage) error {
	if err := checkRouterFields(body); err != nil {
		return err
	}

	var b struct {
		Network string `json:"network"`
	}

	_ = json.Unmarshal(body, &b)

	return m.checkNetworkField(ctx, b.Network)
}

// checkStoredRouterNetwork refuses a write that gives a router a network that
// does not exist, looked up in the project the reference names.
func (m *Mock) checkStoredRouterNetwork(key driver.GCPNetKey, prior, obj map[string]any) error {
	ref := str(obj, fieldNetwork)
	if ref == "" || str(prior, fieldNetwork) != "" {
		return nil
	}

	if _, ok := m.findNetwork(peerOf(ref, key.Project)); !ok {
		return networkNotFound(ref)
	}

	return nil
}

// ASNs a Cloud Router can use: the RFC 6996 private ranges, and the one public
// ASN Google reserves for Partner Interconnect.
const (
	minPrivateASN16        = 64512
	maxPrivateASN16        = 65534
	minPrivateASN32        = 4200000000
	maxPrivateASN32        = 4294967294
	partnerInterconnectASN = 16550
)

// checkRouterPut checks a router about to be stored over prior, which is nil for
// a new one.
func checkRouterPut(key driver.GCPNetKey, prior, obj map[string]any) error {
	if prior == nil {
		if err := checkNewName(key.Name); err != nil {
			return err
		}
	}

	raw, err := json.Marshal(obj)
	if err != nil {
		return cerrors.New(cerrors.InvalidArgument, "malformed body")
	}

	if err := checkRouterFields(raw); err != nil {
		return err
	}

	was := str(prior, fieldNetwork)
	if was == "" {
		return nil
	}

	now := str(obj, fieldNetwork)
	if now == "" {
		return missingField("resource.network")
	}

	if !sameNetwork(now, was, key.Project) {
		return invalidField("resource.network", now, "The network of a router cannot be changed.")
	}

	return nil
}

// checkRouterFields validates the router fields that need no lookup: the BGP
// ASN and the NAT IP allocation option of each NAT gateway.
func checkRouterFields(body json.RawMessage) error {
	var b struct {
		Bgp struct {
			Asn json.Number `json:"asn"`
		} `json:"bgp"`
		Nats []struct {
			NatIPAllocateOption string `json:"natIpAllocateOption"`
		} `json:"nats"`
	}

	if err := json.Unmarshal(body, &b); err != nil {
		return cerrors.New(cerrors.InvalidArgument, "malformed body")
	}

	if asn := b.Bgp.Asn.String(); asn != "" && !validRouterASN(asn) {
		return invalidField("resource.bgp.asn", asn,
			"Must be a private ASN (64512-65534 or 4200000000-4294967294) or 16550.")
	}

	for i := range b.Nats {
		switch opt := b.Nats[i].NatIPAllocateOption; opt {
		case "", "AUTO_ONLY", "MANUAL_ONLY":
		default:
			return invalidField("resource.nats["+strconv.Itoa(i)+"].natIpAllocateOption", opt,
				"Must be AUTO_ONLY or MANUAL_ONLY.")
		}
	}

	return nil
}

// validRouterASN reports whether s is an ASN a Cloud Router can use.
func validRouterASN(s string) bool {
	asn, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return false
	}

	return asn == partnerInterconnectASN ||
		(asn >= minPrivateASN16 && asn <= maxPrivateASN16) ||
		(asn >= minPrivateASN32 && asn <= maxPrivateASN32)
}

// natGateway holds the fields of a router's nat block that name subnetworks.
type natGateway struct {
	Subnetworks      []natSubnetwork `json:"subnetworks"`
	Nat64Subnetworks []natSubnetwork `json:"nat64Subnetworks"`
	Rules            []struct {
		Action struct {
			SourceNatActiveRanges []string `json:"sourceNatActiveRanges"`
			SourceNatDrainRanges  []string `json:"sourceNatDrainRanges"`
		} `json:"action"`
	} `json:"rules"`
}

type natSubnetwork struct {
	Name string `json:"name"`
}

// subnetRefs returns every subnetwork reference of the gateway: those it
// translates and, for Private NAT, those its rules take NAT addresses from.
func (n *natGateway) subnetRefs() []string {
	refs := make([]string, 0, len(n.Subnetworks))

	for _, s := range n.Subnetworks {
		refs = append(refs, s.Name)
	}

	for _, s := range n.Nat64Subnetworks {
		refs = append(refs, s.Name)
	}

	for i := range n.Rules {
		refs = append(refs, n.Rules[i].Action.SourceNatActiveRanges...)
		refs = append(refs, n.Rules[i].Action.SourceNatDrainRanges...)
	}

	return refs
}

// natRouterOfSubnet returns the path of the first router with a Cloud NAT
// gateway that names the subnetwork s, or "". A gateway open to all subnetworks
// names none, so it holds none back. Only the subnetwork's own project is
// scanned: a router lives in the project of its network. The caller holds netMu.
func (m *Mock) natRouterOfSubnet(s *subnetData) string {
	name, project := s.Tags[subnetNameTag], m.ownerOf(s.Tags)
	if name == "" {
		return ""
	}

	for _, r := range m.netResources.SortedValues() {
		if r.Collection != driver.GCPColRouters || r.Project != project || r.Scope != s.AvailabilityZone {
			continue
		}

		var router struct {
			Nats []natGateway `json:"nats"`
		}

		if json.Unmarshal(r.Body, &router) != nil {
			continue
		}

		for i := range router.Nats {
			for _, ref := range router.Nats[i].subnetRefs() {
				if namesSubnet(ref, project, s.AvailabilityZone, name) {
					return netPath(r.GCPNetKey)
				}
			}
		}
	}

	return ""
}

// namesSubnet reports whether ref, a URL, relative path or bare name, names the
// subnetwork of project and region.
func namesSubnet(ref, project, region, name string) bool {
	refProject := scope.FromPath(ref)
	inRegion := segmentAfter(ref, "regions")

	return lastSegment(ref) == name && (refProject == "" || refProject == project) && (inRegion == "" || inRegion == region)
}

// fillNATTimeouts sets the idle timeouts that a NAT of a router leaves out.
func fillNATTimeouts(router map[string]any) {
	for _, n := range list(router, "nats") {
		nat, ok := n.(map[string]any)
		if !ok {
			continue
		}

		for field, seconds := range map[string]int{
			"udpIdleTimeoutSec": 30, "tcpEstablishedIdleTimeoutSec": 1200, "tcpTransitoryIdleTimeoutSec": 30, "icmpIdleTimeoutSec": 30,
		} {
			if v, set := nat[field]; !set || v == nil || v == float64(0) {
				nat[field] = seconds
			}
		}
	}
}

// sameNetwork reports whether two network references of a resource in project
// name the same network.
func sameNetwork(a, b, project string) bool {
	aProject, aName := peerOf(a, project)
	bProject, bName := peerOf(b, project)

	return aProject == bProject && aName == bName
}
