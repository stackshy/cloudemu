package vpc

import (
	"context"
	"encoding/json"
	"net"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	maxRoutePriority       = 65535
	defaultRoutePriority   = 1000
	defaultInternetGateway = "default-internet-gateway"
	routeTypeStatic        = "STATIC"
)

// instanceLister is the part of Compute Engine that routes are checked against.
type instanceLister interface {
	DescribeInstances(
		ctx context.Context, instanceIDs []string, filters []computedriver.DescribeFilter,
		opts ...computedriver.DescribeInstancesOptions,
	) ([]computedriver.Instance, error)
}

// SetInstances names the instances a route can point at. Without them the next
// hop of a route is not checked.
func (m *Mock) SetInstances(instances instanceLister) { m.instances = instances }

type routeBody struct {
	Name            string `json:"name"`
	Network         string `json:"network"`
	DestRange       string `json:"destRange"`
	Priority        *int   `json:"priority"`
	NextHopInstance string `json:"nextHopInstance"`
	NextHopIP       string `json:"nextHopIp"`
	NextHopGateway  string `json:"nextHopGateway"`
	NextHopVPN      string `json:"nextHopVpnTunnel"`
	NextHopILB      string `json:"nextHopIlb"`
}

// CheckNewRouteGCP implements driver.GCPNetworkChecks.
func (m *Mock) CheckNewRouteGCP(ctx context.Context, project string, body json.RawMessage) error {
	var b routeBody

	malformed := json.Unmarshal(body, &b)

	if err := checkNewName(b.Name); err != nil {
		return err
	}

	if malformed != nil {
		return cerrors.New(cerrors.InvalidArgument, "malformed route body")
	}

	if err := checkRouteFields(&b); err != nil {
		return err
	}

	if err := m.checkNetworkField(ctx, b.Network); err != nil {
		return err
	}

	if err := m.checkNextHopTunnel(ctx, b.NextHopVPN); err != nil {
		return err
	}

	if err := m.checkNextHopInstance(ctx, b.NextHopInstance); err != nil {
		return err
	}

	return m.checkNetNameFree(driver.GCPNetKey{
		Collection: driver.GCPColRoutes, Project: project, Scope: driver.GCPScopeGlobal, Name: b.Name,
	}, "route")
}

// prepareRoute checks a route about to be stored and sets the priority and
// routeType a caller leaves out.
func prepareRoute(key driver.GCPNetKey, obj map[string]any) error {
	if err := checkNewName(key.Name); err != nil {
		return err
	}

	raw, err := json.Marshal(obj)
	if err != nil {
		return cerrors.New(cerrors.InvalidArgument, "malformed route body")
	}

	var b routeBody
	if err := json.Unmarshal(raw, &b); err != nil {
		return cerrors.New(cerrors.InvalidArgument, "malformed route body")
	}

	if err := checkRouteFields(&b); err != nil {
		return err
	}

	if b.Network == "" {
		return missingField("resource.network")
	}

	if b.Priority == nil {
		obj["priority"] = defaultRoutePriority
	}

	obj["routeType"] = routeTypeStatic

	return nil
}

func checkRouteFields(b *routeBody) error {
	if _, _, err := net.ParseCIDR(b.DestRange); err != nil {
		return invalidField("resource.destRange", b.DestRange, "Invalid IPv4 or IPv6 range.")
	}

	if _, ok := parseCIDR(b.DestRange); !ok {
		return invalidField("resource.destRange", b.DestRange,
			"Must be an IPv4 or IPv6 CIDR range that starts at its network address.")
	}

	if b.Priority != nil && (*b.Priority < 0 || *b.Priority > maxRoutePriority) {
		return invalidField("resource.priority", strconv.Itoa(*b.Priority), "Must be between 0 and 65535.")
	}

	hops := 0

	for _, v := range []string{b.NextHopInstance, b.NextHopIP, b.NextHopGateway, b.NextHopVPN, b.NextHopILB} {
		if v != "" {
			hops++
		}
	}

	if hops != 1 {
		return cerrors.New(cerrors.InvalidArgument,
			"Exactly one of nextHopInstance, nextHopIp, nextHopVpnTunnel, nextHopGateway or nextHopIlb must be specified.")
	}

	if b.NextHopIP != "" && net.ParseIP(b.NextHopIP) == nil {
		return invalidField("resource.nextHopIp", b.NextHopIP, "Invalid IP address.")
	}

	if b.NextHopGateway != "" && !isInternetGatewayRef(b.NextHopGateway) {
		return invalidField("resource.nextHopGateway", b.NextHopGateway,
			"The only supported gateway is "+defaultInternetGateway+".")
	}

	return nil
}

// checkNetworkField requires the network of a route or router, and that it
// exists in the project of ctx.
func (m *Mock) checkNetworkField(ctx context.Context, ref string) error {
	if ref == "" {
		return missingField("resource.network")
	}

	_, err := m.networkOfRef(ctx, ref)

	return err
}

func missingField(field string) error {
	return cerrors.NewReasonf(cerrors.InvalidArgument, "required", "Required field '%s' not specified", field)
}

func (m *Mock) checkNextHopTunnel(ctx context.Context, ref string) error {
	if ref == "" {
		return nil
	}

	key := driver.GCPNetKey{
		Collection: driver.GCPColVPNTunnels, Project: scope.FromPath(ref), Scope: segmentAfter(ref, "regions"), Name: lastSegment(ref),
	}
	if key.Project == "" {
		key.Project = scope.ProjectOr(ctx, "")
	}

	if !m.netResources.Has(netStoreKey(key)) {
		return netNotFound(key)
	}

	return nil
}

func (m *Mock) checkNextHopInstance(ctx context.Context, ref string) error {
	if ref == "" || m.instances == nil {
		return nil
	}

	all, err := m.instances.DescribeInstances(scope.AllProjects(ctx), nil, nil)
	if err != nil {
		return err
	}

	name, zone := lastSegment(ref), segmentAfter(ref, "zones")

	for i := range all {
		own := all[i].Tags[computedriver.GCPNameTag]
		if own == "" {
			own = all[i].ID
		}

		if own == name && (zone == "" || all[i].Tags[computedriver.GCPZoneTag] == zone) {
			return nil
		}
	}

	if i := strings.Index(ref, "projects/"); i >= 0 {
		ref = ref[i:]
	}

	return cerrors.Newf(cerrors.NotFound, "The resource '%s' was not found", ref)
}

// segmentAfter returns the segment of a resource path that follows name.
func segmentAfter(ref, name string) string {
	parts := strings.Split(ref, "/")

	out := ""

	for i := range len(parts) - 1 {
		if parts[i] == name {
			out = parts[i+1]
		}
	}

	return out
}

func (m *Mock) checkNetNameFree(key driver.GCPNetKey, kind string) error {
	if m.netResources.Has(netStoreKey(key)) {
		return cerrors.Newf(cerrors.AlreadyExists, "%s %s already exists", kind, key.Name)
	}

	return nil
}

// isInternetGatewayRef reports whether ref names the default internet gateway,
// by bare name or by partial or full URL.
func isInternetGatewayRef(ref string) bool {
	const partial = "global/gateways/" + defaultInternetGateway

	return ref == defaultInternetGateway || ref == partial || strings.HasSuffix(ref, "/"+partial)
}
