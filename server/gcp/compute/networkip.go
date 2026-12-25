package compute

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// subnetNameTag mirrors the tag the GCP VPC wire handler stamps the
// subnetwork's user-facing name into (server/gcp/vpc), so the compute handler
// can find a network's auto subnetwork without importing the vpc handler.
const subnetNameTag = "cloudemu:gcpSubnetName"

// subnetNetworkTag mirrors the VPC handler's tag holding the subnetwork's
// parent network name.
const subnetNetworkTag = "cloudemu:gcpSubnetNet"

// autoSubnetFor resolves the subnetwork a NIC lands in when it names only a
// network: real GCP places it in the network's subnetwork of the instance's
// region, which for an auto mode network is the one named after the network.
// It returns "" when the network has no such subnetwork.
func (h *Handler) autoSubnetFor(ctx context.Context, network, zone string) string {
	if h.net == nil || network == "" {
		return ""
	}

	subnets, err := h.net.DescribeSubnets(scope.WithProject(ctx, scope.FromPath(network)), nil)
	if err != nil {
		return ""
	}

	netName := lastSegment(network)
	region := regionFromZone(zone)

	for i := range subnets {
		s := &subnets[i]
		if s.Tags[subnetNameTag] == netName && s.Tags[subnetNetworkTag] == netName && s.AvailabilityZone == region {
			return "regions/" + region + "/subnetworks/" + netName
		}
	}

	return ""
}

// regionalSubnetRef places a bare subnetwork name in the instance's region, so
// the provider leases from that region's subnetwork. Other references pass
// through.
func regionalSubnetRef(ref, zone string) string {
	if ref == "" || strings.Contains(ref, "/") {
		return ref
	}

	return "regions/" + regionFromZone(zone) + "/subnetworks/" + ref
}

// firstNetworkIP returns the first explicit networkIP the caller set on a NIC.
// The compute provider leases it, or the first free IP when it is empty.
func firstNetworkIP(nics []networkInterface) string {
	for i := range nics {
		if nics[i].NetworkIP != "" {
			return nics[i].NetworkIP
		}
	}

	return ""
}

// resolveNetworkIP returns the IP a NIC's networkIP names: an IP, or a
// reference to a reserved address, which gcloud sends for
// --private-network-ip NAME. An empty networkIP stays empty.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) resolveNetworkIP(ctx context.Context, rp gcprest.ResourcePath, networkIP string) (string, error) {
	if networkIP == "" {
		return "", nil
	}

	return netdriver.ResolveGCPAddressIP(ctx, h.net, rp.Project, regionFromZone(rp.ScopeName),
		"resource.networkInterfaces[0].networkIP", networkIP)
}

// subnetProject returns the project a subnet reference names, or fallback for
// a bare name or a relative reference with no project.
func subnetProject(ref, fallback string) string {
	if p := scope.FromPath(ref); p != "" {
		return p
	}

	return fallback
}
