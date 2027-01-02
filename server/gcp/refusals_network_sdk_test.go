package gcp_test

import (
	"context"
	"fmt"

	"google.golang.org/api/compute/v1"
	"google.golang.org/api/option"
)

const (
	refusedRegion  = "us-central1"
	refusedNetwork = "global/networks/refused-net"
)

// networkCall is a Compute Engine call on a project that has the custom mode
// network refused-net with the subnetwork refused-subnet, an address, a router
// and a route.
func networkCall(do func(*compute.Service) (any, error)) func(context.Context, option.ClientOption) error {
	refused := sdkCall(compute.NewService, do)

	return func(ctx context.Context, o option.ClientOption) error {
		_ = sdkCall(compute.NewService, func(s *compute.Service) (any, error) {
			_, _ = s.Networks.Insert(refusedProject, &compute.Network{
				Name: "refused-net", ForceSendFields: []string{"AutoCreateSubnetworks"},
			}).Do()
			_, _ = s.Subnetworks.Insert(refusedProject, refusedRegion, &compute.Subnetwork{
				Name: "refused-subnet", Network: refusedNetwork, IpCidrRange: "10.10.0.0/24",
				SecondaryIpRanges: []*compute.SubnetworkSecondaryRange{{RangeName: "pods", IpCidrRange: "10.20.0.0/20"}},
			}).Do()
			_, _ = s.GlobalAddresses.Insert(refusedProject, &compute.Address{
				Name: "refused-range", Purpose: "VPC_PEERING", AddressType: "INTERNAL", Network: refusedNetwork,
				Address: "10.30.0.0", PrefixLength: 16,
			}).Do()
			_, _ = s.Routers.Insert(refusedProject, refusedRegion, &compute.Router{Name: "refused-router", Network: refusedNetwork}).Do()

			return s.Routes.Insert(refusedProject, &compute.Route{
				Name: "refused-route", Network: refusedNetwork, DestRange: "192.168.0.0/24", NextHopIp: "10.10.0.5",
			}).Do()
		})(ctx, o)

		return refused(ctx, o)
	}
}

// badNetworks sends the network and subnetwork requests that are refused.
func badNetworks() []refusal {
	insert := func(n *compute.Network) func(context.Context, option.ClientOption) error {
		return networkCall(func(s *compute.Service) (any, error) { return s.Networks.Insert(refusedProject, n).Do() })
	}
	patch := func(n *compute.Network) func(context.Context, option.ClientOption) error {
		return networkCall(func(s *compute.Service) (any, error) {
			return s.Networks.Patch(refusedProject, "refused-net", n).Do()
		})
	}

	return []refusal{
		{"network without a name", insert(&compute.Network{})},
		{"network name", insert(&compute.Network{Name: "Bad_Name"})},
		{"network that exists", insert(&compute.Network{Name: "refused-net"})},
		{"network mtu", insert(&compute.Network{Name: "n", Mtu: 100})},
		{"network routing mode", insert(&compute.Network{Name: "n", RoutingConfig: &compute.NetworkRoutingConfig{RoutingMode: "BAD"}})},
		{"network patch mtu", patch(&compute.Network{Mtu: 9000})},
		{"network patch mode", patch(&compute.Network{AutoCreateSubnetworks: true})},
		{"network missing", networkCall(func(s *compute.Service) (any, error) {
			return s.Networks.Get(refusedProject, "none").Do()
		})},
		{"network patch missing", networkCall(func(s *compute.Service) (any, error) {
			return s.Networks.Patch(refusedProject, "none", &compute.Network{}).Do()
		})},
		{"network in use", networkCall(func(s *compute.Service) (any, error) {
			return s.Networks.Delete(refusedProject, "refused-net").Do()
		})},
		{"network that is custom mode already", networkCall(func(s *compute.Service) (any, error) {
			return s.Networks.SwitchToCustomMode(refusedProject, "refused-net").Do()
		})},
		{"network peering routes direction", networkCall(func(s *compute.Service) (any, error) {
			return s.Networks.ListPeeringRoutes(refusedProject, "refused-net").Direction("BAD").Do()
		})},
		{"network effective firewalls without a network", networkCall(func(s *compute.Service) (any, error) {
			return s.RegionNetworkFirewallPolicies.GetEffectiveFirewalls(refusedProject, refusedRegion, "").Do()
		})},
		{"firewall without a name", networkCall(func(s *compute.Service) (any, error) {
			return s.Firewalls.Insert(refusedProject, &compute.Firewall{Network: refusedNetwork}).Do()
		})},
		{"firewall name", networkCall(func(s *compute.Service) (any, error) {
			return s.Firewalls.Insert(refusedProject, &compute.Firewall{Name: "Bad_Name", Network: refusedNetwork}).Do()
		})},
	}
}

func badSubnetworks() []refusal {
	insert := func(sub *compute.Subnetwork) func(context.Context, option.ClientOption) error {
		if sub.Network == "" {
			sub.Network = refusedNetwork
		}

		return networkCall(func(s *compute.Service) (any, error) {
			return s.Subnetworks.Insert(refusedProject, refusedRegion, sub).Do()
		})
	}
	patch := func(sub *compute.Subnetwork) func(context.Context, option.ClientOption) error {
		return networkCall(func(s *compute.Service) (any, error) {
			return s.Subnetworks.Patch(refusedProject, refusedRegion, "refused-subnet", sub).Do()
		})
	}
	// patchCurrent sends the fingerprint a caller has just read, so the answer
	// comes from the check the case names.
	patchCurrent := func(sub *compute.Subnetwork) func(context.Context, option.ClientOption) error {
		return networkCall(func(s *compute.Service) (any, error) {
			cur, err := s.Subnetworks.Get(refusedProject, refusedRegion, "refused-subnet").Do()
			if err != nil {
				return nil, fmt.Errorf("read the fingerprint: %w", err)
			}

			sub.Fingerprint = cur.Fingerprint

			return s.Subnetworks.Patch(refusedProject, refusedRegion, "refused-subnet", sub).Do()
		})
	}
	expand := func(cidr string) func(context.Context, option.ClientOption) error {
		return networkCall(func(s *compute.Service) (any, error) {
			return s.Subnetworks.ExpandIpCidrRange(refusedProject, refusedRegion, "refused-subnet",
				&compute.SubnetworksExpandIpCidrRangeRequest{IpCidrRange: cidr}).Do()
		})
	}
	secondary := func(name, cidr string) []*compute.SubnetworkSecondaryRange {
		return []*compute.SubnetworkSecondaryRange{{RangeName: name, IpCidrRange: cidr}}
	}

	return []refusal{
		{"subnetwork without a name", insert(&compute.Subnetwork{IpCidrRange: "10.0.0.0/24"})},
		{"subnetwork name", insert(&compute.Subnetwork{Name: "Bad_Name", IpCidrRange: "10.0.0.0/24"})},
		{"subnetwork that exists", insert(&compute.Subnetwork{Name: "refused-subnet", IpCidrRange: "10.0.0.0/24"})},
		{"subnetwork range", insert(&compute.Subnetwork{Name: "s", IpCidrRange: "10.0.0.1/24"})},
		{"subnetwork without a range", insert(&compute.Subnetwork{Name: "s"})},
		{"subnetwork role", insert(&compute.Subnetwork{Name: "s", IpCidrRange: "10.0.0.0/24", Role: "BAD"})},
		{"subnetwork role without a proxy", insert(&compute.Subnetwork{
			Name: "s", IpCidrRange: "10.0.0.0/24", Role: "ACTIVE", Purpose: "PRIVATE",
		})},
		{"subnetwork of a missing network", insert(&compute.Subnetwork{
			Name: "s", IpCidrRange: "10.0.0.0/24", Network: "global/networks/none",
		})},
		{"subnetwork range that is taken", insert(&compute.Subnetwork{Name: "s", IpCidrRange: "10.10.0.0/16"})},
		{"subnetwork range that is reserved", insert(&compute.Subnetwork{Name: "s", IpCidrRange: "10.30.1.0/24"})},
		{"subnetwork secondary range", insert(&compute.Subnetwork{
			Name: "s", IpCidrRange: "10.0.0.0/24", SecondaryIpRanges: secondary("a", "10.1.0.1/24"),
		})},
		{"subnetwork secondary range name", insert(&compute.Subnetwork{
			Name: "s", IpCidrRange: "10.0.0.0/24", SecondaryIpRanges: secondary("", "10.1.0.0/24"),
		})},
		{"subnetwork secondary range in the primary one", insert(&compute.Subnetwork{
			Name: "s", IpCidrRange: "10.0.0.0/24", SecondaryIpRanges: secondary("a", "10.0.0.0/28"),
		})},
		{"subnetwork secondary range that is taken", insert(&compute.Subnetwork{
			Name: "s", IpCidrRange: "10.0.0.0/24", SecondaryIpRanges: secondary("a", "10.20.0.0/24"),
		})},
		{"subnetwork patch fingerprint", patch(&compute.Subnetwork{Fingerprint: "stale"})},
		{"subnetwork patch without a fingerprint", patch(&compute.Subnetwork{Description: "d"})},
		{"subnetwork patch role", patchCurrent(&compute.Subnetwork{Role: "BAD"})},
		{"subnetwork patch secondary range", patchCurrent(&compute.Subnetwork{SecondaryIpRanges: secondary("a", "10.30.0.0/24")})},
		{"subnetwork expand without a range", expand("")},
		{"subnetwork expand range", expand("10.10.0.1/16")},
		{"subnetwork expand text", expand("wide")},
		{"subnetwork expand to a smaller range", expand("10.10.0.0/28")},
		{"subnetwork expand to a reserved range", expand("10.0.0.0/8")},
		{"subnetwork missing", networkCall(func(s *compute.Service) (any, error) {
			return s.Subnetworks.Get(refusedProject, refusedRegion, "none").Do()
		})},
	}
}

func badAddresses() []refusal {
	insert := func(a *compute.Address) func(context.Context, option.ClientOption) error {
		return networkCall(func(s *compute.Service) (any, error) { return s.GlobalAddresses.Insert(refusedProject, a).Do() })
	}

	return []refusal{
		{"address without a name", insert(&compute.Address{})},
		{"address name", insert(&compute.Address{Name: "Bad_Name"})},
		{"address that exists", insert(&compute.Address{Name: "refused-range"})},
		{"address type", insert(&compute.Address{Name: "a", AddressType: "BAD"})},
		{"address tier", insert(&compute.Address{Name: "a", NetworkTier: "BAD"})},
		{"address version", insert(&compute.Address{Name: "a", IpVersion: "BAD"})},
		{"address purpose", insert(&compute.Address{Name: "a", Purpose: "BAD"})},
		{"address prefix", insert(&compute.Address{Name: "a", PrefixLength: 200})},
		{"address peering without a network", insert(&compute.Address{Name: "a", Purpose: "VPC_PEERING", PrefixLength: 16})},
		{"address peering prefix", insert(&compute.Address{Name: "a", Purpose: "VPC_PEERING", Network: refusedNetwork, PrefixLength: 30})},
		{"address missing", networkCall(func(s *compute.Service) (any, error) {
			return s.GlobalAddresses.Get(refusedProject, "none").Do()
		})},
		{"address delete missing", networkCall(func(s *compute.Service) (any, error) {
			return s.GlobalAddresses.Delete(refusedProject, "none").Do()
		})},
		{"address labels missing", networkCall(func(s *compute.Service) (any, error) {
			return s.GlobalAddresses.SetLabels(refusedProject, "none", &compute.GlobalSetLabelsRequest{}).Do()
		})},
	}
}

func badRoutes() []refusal {
	route := func(r *compute.Route) func(context.Context, option.ClientOption) error {
		return networkCall(func(s *compute.Service) (any, error) { return s.Routes.Insert(refusedProject, r).Do() })
	}
	router := func(r *compute.Router) func(context.Context, option.ClientOption) error {
		return networkCall(func(s *compute.Service) (any, error) {
			return s.Routers.Insert(refusedProject, refusedRegion, r).Do()
		})
	}

	const dest, hop = "172.16.0.0/24", "10.10.0.5"

	return []refusal{
		{"route without a name", route(&compute.Route{Network: refusedNetwork, DestRange: dest, NextHopIp: hop})},
		{"route name", route(&compute.Route{Name: "Bad_Name", Network: refusedNetwork, DestRange: dest, NextHopIp: hop})},
		{"route that exists", route(&compute.Route{Name: "refused-route", Network: refusedNetwork, DestRange: dest, NextHopIp: hop})},
		{"route range", route(&compute.Route{Name: "r", Network: refusedNetwork, DestRange: "bad", NextHopIp: hop})},
		{"route priority", route(&compute.Route{Name: "r", Network: refusedNetwork, DestRange: dest, NextHopIp: hop, Priority: 70000})},
		{"route without a hop", route(&compute.Route{Name: "r", Network: refusedNetwork, DestRange: dest})},
		{"route with two hops", route(&compute.Route{
			Name: "r", Network: refusedNetwork, DestRange: dest, NextHopIp: hop, NextHopGateway: "global/gateways/default-internet-gateway",
		})},
		{"route hop address", route(&compute.Route{Name: "r", Network: refusedNetwork, DestRange: dest, NextHopIp: "bad"})},
		{"route without a network", route(&compute.Route{Name: "r", DestRange: dest, NextHopIp: hop})},
		{"route of a missing network", route(&compute.Route{
			Name: "r", Network: "global/networks/none", DestRange: dest, NextHopIp: hop,
		})},
		{"route to a missing tunnel", route(&compute.Route{
			Name: "r", Network: refusedNetwork, DestRange: dest, NextHopVpnTunnel: "regions/us-central1/vpnTunnels/none",
		})},
		{"route to a missing instance", route(&compute.Route{
			Name: "r", Network: refusedNetwork, DestRange: dest, NextHopInstance: "zones/us-central1-a/instances/none",
		})},
		{"route missing", networkCall(func(s *compute.Service) (any, error) { return s.Routes.Get(refusedProject, "none").Do() })},
		{"route delete missing", networkCall(func(s *compute.Service) (any, error) {
			return s.Routes.Delete(refusedProject, "none").Do()
		})},
		{"route delete of a local route", networkCall(func(s *compute.Service) (any, error) {
			routes, err := s.Routes.List(refusedProject).Filter("name eq default-route-.*").Do()
			if err != nil {
				return nil, err
			}

			for _, r := range routes.Items {
				if r.NextHopGateway == "" {
					return s.Routes.Delete(refusedProject, r.Name).Do()
				}
			}

			return routes, nil
		})},
		{"router without a name", router(&compute.Router{Network: refusedNetwork})},
		{"router name", router(&compute.Router{Name: "Bad_Name", Network: refusedNetwork})},
		{"router that exists", router(&compute.Router{Name: "refused-router", Network: refusedNetwork})},
		{"router without a network", router(&compute.Router{Name: "r"})},
		{"router of a missing network", router(&compute.Router{Name: "r", Network: "global/networks/none"})},
		{"router missing", networkCall(func(s *compute.Service) (any, error) {
			return s.Routers.Get(refusedProject, refusedRegion, "none").Do()
		})},
		{"router update without a network", networkCall(func(s *compute.Service) (any, error) {
			return s.Routers.Update(refusedProject, refusedRegion, "refused-router", &compute.Router{}).Do()
		})},
		{"router delete missing", networkCall(func(s *compute.Service) (any, error) {
			return s.Routers.Delete(refusedProject, refusedRegion, "none").Do()
		})},
	}
}
