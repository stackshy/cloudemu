package vpc

import (
	"context"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

var (
	_ driver.GCPNetworks      = (*Mock)(nil)
	_ driver.GCPNetworkChecks = (*Mock)(nil)
)

const (
	minNetworkMTU = 1300
	maxNetworkMTU = 8896

	// placeholderCIDR is the range of a network that has none of its own: the
	// portable driver needs one, and only a legacy network shows it.
	placeholderCIDR = "10.0.0.0/16"
)

// checkNewName checks the name of a compute resource being created.
func checkNewName(name string) error {
	if name == "" {
		return cerrors.New(cerrors.InvalidArgument, "name required")
	}

	if !validRFC1035(name) {
		return invalidField("resource.name", name, "Must be a match of regex '"+nameRegex+"'")
	}

	return nil
}

// FindNetworkGCP implements driver.GCPNetworks.
func (m *Mock) FindNetworkGCP(ctx context.Context, name string) (*driver.VPCInfo, error) {
	infos, err := m.DescribeVPCs(ctx, nil)
	if err != nil {
		return nil, err
	}

	for i := range infos {
		if infos[i].Tags[NetworkNameTag] == name {
			return &infos[i], nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "network %s not found", name)
}

// networkOfRef returns the network that a URL, a relative path or a bare name
// stands for in the project of ctx.
func (m *Mock) networkOfRef(ctx context.Context, ref string) (*driver.VPCInfo, error) {
	const collection = "/networks/"

	if i := strings.LastIndex(ref, collection); i >= 0 {
		ref = ref[i+len(collection):]
	}

	return m.FindNetworkGCP(ctx, ref)
}

// NewNetworkGCP implements driver.GCPNetworks.
func (m *Mock) NewNetworkGCP(ctx context.Context, n *driver.GCPNewNetwork) (*driver.VPCConfig, error) {
	if err := checkNewName(n.Name); err != nil {
		return nil, err
	}

	if err := checkNetworkSettings(&n.GCPNetworkSettings); err != nil {
		return nil, err
	}

	if _, err := m.FindNetworkGCP(ctx, n.Name); err == nil {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "network %s already exists", n.Name)
	}

	cfg := driver.VPCConfig{CIDRBlock: placeholderCIDR, Tags: copyTags(n.Tags)}
	if cfg.Tags == nil {
		cfg.Tags = map[string]string{}
	}

	cfg.Tags[NetworkNameTag] = n.Name

	if n.IPv4Range != "" {
		cfg.CIDRBlock = n.IPv4Range
		cfg.Tags[driver.GCPLegacyNetworkTag] = tagTrue
	}

	return &cfg, nil
}

func checkNetworkSettings(s *driver.GCPNetworkSettings) error {
	if s.MTU != 0 && (s.MTU < minNetworkMTU || s.MTU > maxNetworkMTU) {
		return invalidField("resource.mtu", strconv.Itoa(int(s.MTU)), "Must be between 1300 and 8896.")
	}

	switch s.RoutingMode {
	case "", "REGIONAL", "GLOBAL":
		return nil
	}

	return invalidField("resource.routingConfig.routingMode", s.RoutingMode, "Must be REGIONAL or GLOBAL.")
}

// CheckNetworkPatchGCP implements driver.GCPNetworks.
func (m *Mock) CheckNetworkPatchGCP(_ context.Context, id string, s *driver.GCPNetworkSettings) error {
	if err := checkNetworkSettings(s); err != nil {
		return err
	}

	v, ok := m.vpcs.Get(id)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "VPC %q not found", id)
	}

	if s.AutoMode != nil && *s.AutoMode != (v.Tags[driver.GCPAutoModeTag] == tagTrue) {
		return invalidField("resource.autoCreateSubnetworks", strconv.FormatBool(*s.AutoMode),
			"The subnet mode of a network cannot be changed by patch; use switchToCustomMode.")
	}

	return nil
}

// SwitchToCustomModeGCP implements driver.GCPNetworks.
//
//cloudemu:operation compute
func (m *Mock) SwitchToCustomModeGCP(ctx context.Context, name string) error {
	v, err := m.FindNetworkGCP(ctx, name)
	if err != nil {
		return err
	}

	if v.Tags[driver.GCPAutoModeTag] != tagTrue {
		return invalidField("network", name, "The network is not an auto mode network.")
	}

	for _, s := range m.subnets.All() {
		if s.VPCID == v.ID && s.Tags[driver.GCPAutoSubnetTag] == tagTrue {
			if err := m.RemoveSubnetTags(ctx, s.ID, []string{driver.GCPAutoSubnetTag}); err != nil {
				return err
			}
		}
	}

	return m.RemoveVPCTags(ctx, v.ID, []string{driver.GCPAutoModeTag})
}

// CheckNetworkUnusedGCP implements driver.GCPNetworks.
func (m *Mock) CheckNetworkUnusedGCP(ctx context.Context, name string) error {
	project := m.project(ctx)
	path := "projects/" + project + "/global/networks/" + name

	user := m.routeUser(project, name)
	if user == "" {
		user = m.GCPNetworkUser(ctx, path)
	}

	if user == "" {
		user = m.peeringRangeUser(project, name)
	}

	if user == "" {
		return nil
	}

	return cerrors.NewReasonf(cerrors.FailedPrecondition, driver.GCPReasonResourceInUse,
		"The network resource '%s' is already being used by '%s'", path, user)
}

// routeUser returns the first route, else the first router, of project on the
// network.
func (m *Mock) routeUser(project, network string) string {
	for _, collection := range []string{driver.GCPColRoutes, driver.GCPColRouters} {
		for _, r := range m.netResources.SortedValues() {
			if r.Collection != collection || r.Project != project {
				continue
			}

			if obj, err := decodeObject(r.Body); err == nil && lastSegment(str(obj, fieldNetwork)) == network {
				return netPath(r.GCPNetKey)
			}
		}
	}

	return ""
}

func (m *Mock) peeringRangeUser(project, network string) string {
	for _, a := range m.addresses.SortedValues() {
		if a.Project != project || a.Scope != driver.GCPScopeGlobal {
			continue
		}

		obj, err := addressObject(a.Body)
		if err == nil && str(obj, "purpose") == purposeVPCPeering && lastSegment(str(obj, fieldNetwork)) == network {
			return "projects/" + project + "/global/addresses/" + a.Name
		}
	}

	return ""
}

func lastSegment(ref string) string { return ref[strings.LastIndex(ref, "/")+1:] }
