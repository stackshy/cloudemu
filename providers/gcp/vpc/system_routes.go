package vpc

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	// netNoDefaultRouteTag marks a network whose internet route was deleted.
	netNoDefaultRouteTag = "cloudemu:gcpNetNoDefaultRoute"

	internetRange = "0.0.0.0/0"
)

var _ driver.GCPSystemRoutes = (*Mock)(nil)

// systemRoute is a system route with the id of its network.
type systemRoute struct {
	driver.GCPSystemRoute
	vpcID string
}

// systemRouteName is the real default-route-<hash> naming, hashed from the
// route's identity so it is stable across reads.
func systemRouteName(key string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(key))

	return fmt.Sprintf("default-route-%016x", h.Sum64())
}

// SystemRoutesGCP implements driver.GCPSystemRoutes.
func (m *Mock) SystemRoutesGCP(ctx context.Context, project string) ([]driver.GCPSystemRoute, error) {
	routes, err := m.systemRoutes(ctx, project)
	if err != nil {
		return nil, err
	}

	out := make([]driver.GCPSystemRoute, 0, len(routes))
	for i := range routes {
		out = append(out, routes[i].GCPSystemRoute)
	}

	return out, nil
}

// DeleteSystemRouteGCP implements driver.GCPSystemRoutes. Terraform deletes the
// internet route for delete_default_routes_on_create.
//
//cloudemu:operation compute
func (m *Mock) DeleteSystemRouteGCP(ctx context.Context, project, name string) error {
	routes, err := m.systemRoutes(ctx, project)
	if err != nil {
		return err
	}

	for i := range routes {
		if routes[i].Name != name {
			continue
		}

		if !routes[i].Internet {
			return cerrors.New(cerrors.InvalidArgument,
				"Invalid value for field 'route': '"+name+"'. The local route cannot be deleted.")
		}

		return m.UpdateVPCTags(ctx, routes[i].vpcID, map[string]string{netNoDefaultRouteTag: tagTrue})
	}

	return cerrors.Newf(cerrors.NotFound, "route %s not found", name)
}

func (m *Mock) systemRoutes(ctx context.Context, project string) ([]systemRoute, error) {
	ctx = scope.WithProject(ctx, project)

	vpcs, err := m.DescribeVPCs(ctx, nil)
	if err != nil {
		return nil, err
	}

	subnets, err := m.DescribeSubnets(ctx, nil)
	if err != nil {
		return nil, err
	}

	nets := make(map[string]*driver.VPCInfo, len(vpcs))

	var out []systemRoute

	for i := range vpcs {
		v := &vpcs[i]
		if v.Tags[driver.GCPLegacyNetworkTag] == tagTrue {
			continue
		}

		nets[v.ID] = v

		if v.Tags[netNoDefaultRouteTag] != tagTrue {
			net := networkName(v)
			out = append(out, systemRoute{vpcID: v.ID, GCPSystemRoute: driver.GCPSystemRoute{
				Name: systemRouteName(project + "/" + net + "/internet"), Network: net,
				DestRange: internetRange, Internet: true, CreatedAt: v.CreatedAt,
			}})
		}
	}

	for i := range subnets {
		if v := nets[subnets[i].VPCID]; v != nil {
			out = append(out, localRoutes(project, &subnets[i], v)...)
		}
	}

	return out, nil
}

func networkName(v *driver.VPCInfo) string { return cmp.Or(v.Tags[driver.GCPNetworkNameTag], v.ID) }

// localRoutes returns the routes of a subnetwork: one for its primary range and
// one for each secondary range.
func localRoutes(project string, s *driver.SubnetInfo, v *driver.VPCInfo) []systemRoute {
	ranges := []string{s.CIDRBlock}

	var secondary []driver.GCPSecondaryRange

	if raw := s.Tags[subnetSecondaryTag]; raw != "" && json.Unmarshal([]byte(raw), &secondary) == nil {
		for _, r := range secondary {
			ranges = append(ranges, r.IPCIDRRange)
		}
	}

	name := cmp.Or(s.Tags[subnetNameTag], s.ID)
	out := make([]systemRoute, 0, len(ranges))

	for _, cidr := range ranges {
		out = append(out, systemRoute{vpcID: v.ID, GCPSystemRoute: driver.GCPSystemRoute{
			Name:    systemRouteName(project + "/" + s.AvailabilityZone + "/" + name + "/" + cidr),
			Network: networkName(v), DestRange: cidr, CreatedAt: s.CreatedAt,
		}})
	}

	return out
}
