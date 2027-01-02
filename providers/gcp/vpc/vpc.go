// Package vpc provides an in-memory mock implementation of Google Cloud VPC networking.
package vpc

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// Time format and mock constants.
const (
	timeFormat                = time.RFC3339
	maxOctetValue             = 256
	defaultFlowLogRecordLimit = 10
)

// Compile-time check that Mock implements driver.Networking.
var _ driver.Networking = (*Mock)(nil)

type vpcData struct {
	ID        string
	CIDRBlock string
	State     string
	Tags      map[string]string
	CreatedAt time.Time
}

type subnetData struct {
	ID               string
	VPCID            string
	CIDRBlock        string
	AvailabilityZone string
	State            string
	Tags             map[string]string
	// Leases are the subnetwork's IPs held by instances, addresses and
	// forwarding rules, keyed by IP.
	Leases map[string]subnetLease `json:",omitempty"`
	// FlowLogs is the subnetwork's VPC flow log settings, as JSON.
	FlowLogs  json.RawMessage `json:",omitempty"`
	CreatedAt time.Time
}

type sgData struct {
	ID           string
	Name         string
	Description  string
	VPCID        string
	IngressRules []driver.SecurityRule
	EgressRules  []driver.SecurityRule
	Tags         map[string]string
	CreatedAt    time.Time
}

// Mock is an in-memory mock implementation of GCP VPC networking.
type Mock struct {
	vpcs           *memstore.Store[*vpcData]
	subnets        *memstore.Store[*subnetData]
	securityGroups *memstore.Store[*sgData]
	peerings       *memstore.Store[*peeringData]
	natGateways    *memstore.Store[*natGatewayData]
	flowLogs       *memstore.Store[*flowLogData]
	routeTables    *memstore.Store[*routeTableData]
	networkACLs    *memstore.Store[*networkACLData]
	igws           *memstore.Store[*igwData]
	eips           *memstore.Store[*eipData]
	rtAssocs       *memstore.Store[*rtAssocData]
	endpoints      *memstore.Store[*driver.VPCEndpoint]
	// addresses holds compute reserved addresses (driver.GCPAddressStore),
	// keyed project/scope/name; addressIPSeq is the synthetic IP allocator.
	addresses    *memstore.Store[*driver.GCPAddress]
	addressIPSeq atomic.Uint32
	// addrMu makes an address insert or delete one step with the lease of its
	// IP, so two inserts of one name never share a lease.
	addrMu sync.Mutex
	// netResources holds the GCP-only networking collections
	// (driver.GCPNetResourceStore). netMu makes each reference check and the
	// write that relies on it one step.
	netResources *memstore.Store[*driver.GCPNetResource]
	netMu        sync.Mutex
	// defaulted holds the projects that were given their default network.
	defaulted *memstore.Store[bool]
	// peeringMu makes each network peering change, with the checks it reads
	// from both networks, one step.
	peeringMu sync.Mutex
	// firewalls holds the firewall rules, keyed project/name. firewallMu makes a
	// rule write, with the network it checks, and a network delete one step.
	firewalls  *memstore.Store[*driver.GCPFirewall]
	firewallMu sync.Mutex
	// rangeMu makes each VPC_PEERING range pick and the insert that holds it
	// one step, so two reservations never share a range.
	rangeMu sync.Mutex
	// leaseHolders are set while the provider is built.
	leaseHolders []LeaseHolder
	instances    instanceLister
	opts         *config.Options
}

// New creates a new GCP VPC mock.
func New(opts *config.Options) *Mock {
	return &Mock{
		vpcs:           memstore.New[*vpcData](),
		subnets:        memstore.New[*subnetData](),
		securityGroups: memstore.New[*sgData](),
		peerings:       memstore.New[*peeringData](),
		natGateways:    memstore.New[*natGatewayData](),
		flowLogs:       memstore.New[*flowLogData](),
		routeTables:    memstore.New[*routeTableData](),
		networkACLs:    memstore.New[*networkACLData](),
		igws:           memstore.New[*igwData](),
		eips:           memstore.New[*eipData](),
		rtAssocs:       memstore.New[*rtAssocData](),
		endpoints:      memstore.New[*driver.VPCEndpoint](),
		addresses:      memstore.New[*driver.GCPAddress](),
		netResources:   memstore.New[*driver.GCPNetResource](),
		defaulted:      memstore.New[bool](),
		firewalls:      memstore.New[*driver.GCPFirewall](),
		opts:           opts,
	}
}

// CreateVPC creates a new VPC network. An auto mode one gets a subnetwork per
// region.
//
//cloudemu:operation compute
func (m *Mock) CreateVPC(ctx context.Context, cfg driver.VPCConfig) (*driver.VPCInfo, error) {
	if cfg.CIDRBlock == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "CIDR block is required")
	}

	project := m.project(ctx)
	id := idgen.GCPID(project, "networks", idgen.GenerateID("vpc-"))
	tags := stampProject(cfg.Tags, project)

	v := &vpcData{
		ID:        id,
		CIDRBlock: cfg.CIDRBlock,
		State:     "READY",
		Tags:      tags,
		CreatedAt: m.opts.Clock.Now().UTC(),
	}
	m.vpcs.Set(id, v)

	if tags[driver.GCPAutoModeTag] == tagTrue {
		if err := m.createAutoSubnets(ctx, v); err != nil {
			return nil, err
		}
	}

	info := toVPCInfo(v)

	return &info, nil
}

// DeleteVPC deletes the VPC network with the given ID. Real GCP refuses to
// delete a network that still has child resources (subnetworks, firewall
// rules or what GCPNetworkUser finds) answering resourceInUseByAnotherResource; the children must be removed
// first. The subnetworks of an auto mode network go with it: all of them, or
// none while one leases an IP. Enforcing this in the driver (not only in the
// wire handler) means the typed Go API and the in-process library get the same
// protection an SDK/CLI caller does, matching how the AWS VPC provider guards
// DeleteVPC.
//
// The dependency scan reads the subnets and firewall (security-group) stores
// while the delete writes the networks store: independent memstores whose
// per-store locks cannot span all three, so a child inserted in the same instant
// may slip past the check. Real GCP has the same eventual-consistency window;
// the emulator does not model a cross-store lock, so the narrow gap is accepted.
//
//cloudemu:operation compute
func (m *Mock) DeleteVPC(ctx context.Context, id string) error {
	// Held so that no peering is added between the check and the delete.
	m.peeringMu.Lock()
	defer m.peeringMu.Unlock()

	m.firewallMu.Lock()
	defer m.firewallMu.Unlock()

	if !m.vpcs.Has(id) {
		return cerrors.Newf(cerrors.NotFound, "VPC %q not found", id)
	}

	if dep, blocked := m.networkDependency(ctx, id); blocked {
		return m.networkInUse(id, dep)
	}

	deleted, err := m.subnets.DeleteWhere(func(_ string, s *subnetData) (bool, error) {
		switch {
		case s.VPCID != id:
			return false, nil
		case s.Tags[driver.GCPAutoSubnetTag] != tagTrue:
			return false, m.networkInUse(id, m.subnetPath(s))
		case len(s.Leases) > 0:
			return false, m.networkInUse(id, s.leaseHolder())
		}

		return true, nil
	})
	if err != nil {
		return err
	}

	m.dropSubnetAssociations(deleted)
	m.vpcs.Delete(id)

	return nil
}

// networkInUse is the error for deleting a network that user still needs.
func (m *Mock) networkInUse(id, user string) error {
	path := m.networkPathOf(id)
	if strings.HasSuffix(path, "/") {
		path = id // the GCP API did not name it
	}

	return cerrors.NewReasonf(cerrors.FailedPrecondition, driver.GCPReasonResourceInUse,
		"The network resource '%s' is already being used by '%s'", path, user)
}

// networkDependency reports the first resource other than a subnetwork that
// blocks deleting the network, or ("", false) when none remains.
func (m *Mock) networkDependency(ctx context.Context, id string) (string, bool) {
	if user := m.peeringUser(id); user != "" {
		return user, true
	}

	for _, sg := range m.securityGroups.All() {
		if sg.VPCID == id {
			return "firewall " + sg.ID, true
		}
	}

	for _, f := range m.firewalls.SortedValues() {
		if f.NetworkID == id {
			return "projects/" + f.Project + "/global/firewalls/" + f.Name, true
		}
	}

	return m.netResourceDependency(ctx, id)
}

// netResourceDependency returns the VPN gateway, packet mirroring or firewall
// policy association that still refers to the network with driver id.
func (m *Mock) netResourceDependency(ctx context.Context, id string) (string, bool) {
	path := m.networkPathOf(id)
	if path == "" {
		return "", false
	}

	user := m.GCPNetworkUser(ctx, path)

	return user, user != ""
}

// DescribeVPCs returns VPCs matching the given IDs, or all VPCs if ids is empty.
func (m *Mock) DescribeVPCs(ctx context.Context, ids []string) ([]driver.VPCInfo, error) {
	return describeScoped(ctx, m, m.vpcs, ids, func(v *vpcData) map[string]string { return v.Tags }, toVPCInfo), nil
}

// CreateSubnet creates a new subnetwork.
//
//cloudemu:operation compute
func (m *Mock) CreateSubnet(ctx context.Context, cfg driver.SubnetConfig) (*driver.SubnetInfo, error) {
	if cfg.VPCID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "VPC ID is required")
	}

	if cfg.CIDRBlock == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "CIDR block is required")
	}

	if !m.vpcs.Has(cfg.VPCID) {
		return nil, cerrors.Newf(cerrors.NotFound, "VPC %q not found", cfg.VPCID)
	}

	project := m.project(ctx)
	id := idgen.GCPID(project, "subnetworks", idgen.GenerateID("subnet-"))
	tags := stampProject(cfg.Tags, project)

	// Held so that no peering and no other range lands between the check and
	// the write.
	m.peeringMu.Lock()
	defer m.peeringMu.Unlock()

	s := &subnetData{
		ID:               id,
		VPCID:            cfg.VPCID,
		CIDRBlock:        cfg.CIDRBlock,
		AvailabilityZone: cfg.AvailabilityZone,
		State:            "READY",
		Tags:             tags,
		FlowLogs:         slices.Clone(cfg.GCPLogConfig),
		CreatedAt:        m.opts.Clock.Now().UTC(),
	}

	if err := m.checkNewSubnet(ctx, s); err != nil {
		return nil, err
	}

	m.subnets.Set(id, s)

	info := toSubnetInfo(s)

	return &info, nil
}

// DeleteSubnet deletes the subnetwork with the given ID. A subnetwork that
// still leases an IP to a resource, or that a Cloud NAT gateway names, is
// refused, as GCP does.
//
//cloudemu:operation compute
func (m *Mock) DeleteSubnet(_ context.Context, id string) error {
	var inUse error

	// Held so that no router changes between the check and the delete.
	m.netMu.Lock()
	defer m.netMu.Unlock()

	router := ""
	if s, ok := m.subnets.Get(id); ok {
		router = m.natRouterOfSubnet(s)
	}

	if !m.subnets.UpdateOrDelete(id, func(s *subnetData) (*subnetData, bool) {
		if len(s.Leases) == 0 && router != "" {
			inUse = cerrors.NewReasonf(cerrors.FailedPrecondition, driver.GCPReasonResourceInUse,
				"The subnetwork resource '%s' is already being used by '%s'", m.subnetPath(s), router)

			return s, true
		}

		if len(s.Leases) > 0 {
			inUse = cerrors.NewReasonf(cerrors.FailedPrecondition, driver.GCPReasonResourceInUse,
				"The subnetwork resource '%s' is already being used by '%s'", m.subnetPath(s), s.leaseHolder())

			return s, true
		}

		return s, false
	}) {
		return cerrors.Newf(cerrors.NotFound, "subnet %q not found", id)
	}

	if inUse != nil {
		return inUse
	}

	m.dropSubnetAssociations([]string{id})

	return nil
}

// dropSubnetAssociations deletes the route-table associations of deleted
// subnetworks, which must not outlive them.
func (m *Mock) dropSubnetAssociations(subnetIDs []string) {
	for assocID, a := range m.rtAssocs.All() {
		if slices.Contains(subnetIDs, a.SubnetID) {
			m.rtAssocs.Delete(assocID)
		}
	}
}

// DescribeSubnets returns subnets matching the given IDs, or all subnets if ids is empty.
func (m *Mock) DescribeSubnets(ctx context.Context, ids []string) ([]driver.SubnetInfo, error) {
	return describeScoped(ctx, m, m.subnets, ids, func(s *subnetData) map[string]string { return s.Tags }, toSubnetInfo), nil
}

// CreateSecurityGroup creates a new firewall rule group.
//
//cloudemu:operation compute
func (m *Mock) CreateSecurityGroup(ctx context.Context, cfg driver.SecurityGroupConfig) (*driver.SecurityGroupInfo, error) {
	if cfg.Name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "firewall rule name is required")
	}

	if cfg.VPCID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "VPC ID is required")
	}

	if !m.vpcs.Has(cfg.VPCID) {
		return nil, cerrors.Newf(cerrors.NotFound, "VPC %q not found", cfg.VPCID)
	}

	project := m.project(ctx)
	id := idgen.GCPID(project, collFirewalls, idgen.GenerateID("fw-"))
	tags := stampProject(cfg.Tags, project)

	sg := &sgData{
		ID:           id,
		Name:         cfg.Name,
		Description:  cfg.Description,
		VPCID:        cfg.VPCID,
		IngressRules: []driver.SecurityRule{},
		EgressRules:  []driver.SecurityRule{},
		Tags:         tags,
		CreatedAt:    m.opts.Clock.Now().UTC(),
	}
	m.securityGroups.Set(id, sg)

	info := toSGInfo(sg)

	return &info, nil
}

// DeleteSecurityGroup deletes the firewall rule group with the given ID.
//
//cloudemu:operation compute
func (m *Mock) DeleteSecurityGroup(_ context.Context, id string) error {
	if !m.securityGroups.Delete(id) {
		return cerrors.Newf(cerrors.NotFound, "firewall rule %q not found", id)
	}

	return nil
}

// DescribeSecurityGroups returns firewall rule groups matching the given IDs, or all if ids is empty.
func (m *Mock) DescribeSecurityGroups(ctx context.Context, ids []string) ([]driver.SecurityGroupInfo, error) {
	return describeScoped(ctx, m, m.securityGroups, ids, func(s *sgData) map[string]string { return s.Tags }, toSGInfo), nil
}

// describeResources is a generic helper for Describe* methods that list or filter by IDs.
func describeResources[T any, R any](store *memstore.Store[T], ids []string, toInfo func(T) R) []R {
	if len(ids) == 0 {
		all := store.All()
		result := make([]R, 0, len(all))

		for _, item := range all {
			result = append(result, toInfo(item))
		}

		return result
	}

	result := make([]R, 0, len(ids))

	for _, id := range ids {
		item, ok := store.Get(id)
		if !ok {
			continue
		}

		result = append(result, toInfo(item))
	}

	return result
}

// AddIngressRule adds an ingress rule to the specified firewall rule group.
func (m *Mock) AddIngressRule(_ context.Context, groupID string, rule driver.SecurityRule) error {
	if err := driver.ValidateSecurityRule(&rule); err != nil {
		return err
	}

	found, err := m.securityGroups.Mutate(groupID, func(p **sgData) error {
		sg := *p

		sg.IngressRules = append(sg.IngressRules, rule)

		return nil
	})
	if !found {
		return cerrors.Newf(cerrors.NotFound, "firewall rule %q not found", groupID)
	}

	return err
}

// AddEgressRule adds an egress rule to the specified firewall rule group.
func (m *Mock) AddEgressRule(_ context.Context, groupID string, rule driver.SecurityRule) error {
	if err := driver.ValidateSecurityRule(&rule); err != nil {
		return err
	}

	found, err := m.securityGroups.Mutate(groupID, func(p **sgData) error {
		sg := *p

		sg.EgressRules = append(sg.EgressRules, rule)

		return nil
	})
	if !found {
		return cerrors.Newf(cerrors.NotFound, "firewall rule %q not found", groupID)
	}

	return err
}

// RemoveIngressRule removes a matching ingress rule from the specified firewall rule group.
func (m *Mock) RemoveIngressRule(_ context.Context, groupID string, rule driver.SecurityRule) error {
	found, err := m.securityGroups.Mutate(groupID, func(p **sgData) error {
		sg := *p

		for i := range sg.IngressRules {
			if sg.IngressRules[i].Equal(&rule) {
				sg.IngressRules = append(sg.IngressRules[:i], sg.IngressRules[i+1:]...)

				return nil
			}
		}

		return cerrors.Newf(cerrors.NotFound, "ingress rule not found in firewall rule %q", groupID)
	})
	if !found {
		return cerrors.Newf(cerrors.NotFound, "firewall rule %q not found", groupID)
	}

	return err
}

// RemoveEgressRule removes a matching egress rule from the specified firewall rule group.
func (m *Mock) RemoveEgressRule(_ context.Context, groupID string, rule driver.SecurityRule) error {
	found, err := m.securityGroups.Mutate(groupID, func(p **sgData) error {
		sg := *p

		for i := range sg.EgressRules {
			if sg.EgressRules[i].Equal(&rule) {
				sg.EgressRules = append(sg.EgressRules[:i], sg.EgressRules[i+1:]...)

				return nil
			}
		}

		return cerrors.Newf(cerrors.NotFound, "egress rule not found in firewall rule %q", groupID)
	})
	if !found {
		return cerrors.Newf(cerrors.NotFound, "firewall rule %q not found", groupID)
	}

	return err
}

// UpdateVPCTags merges the given labels into the network's label map. GCP
// calls these labels; the cross-cloud Networking interface uses the term tags.
// The mutation runs under memstore.Update's lock; a fresh map is swapped in
// so concurrent readers iterating the old map are unaffected.
//
//cloudemu:operation compute
func (m *Mock) UpdateVPCTags(_ context.Context, id string, tags map[string]string) error {
	if !m.vpcs.Update(id, func(v *vpcData) *vpcData {
		v.Tags = mergeTagMap(v.Tags, tags)
		return v
	}) {
		return cerrors.Newf(cerrors.NotFound, "network %q not found", id)
	}

	return nil
}

// RemoveVPCTags removes the given label keys from a network.
//
//cloudemu:operation compute
func (m *Mock) RemoveVPCTags(_ context.Context, id string, keys []string) error {
	if !m.vpcs.Update(id, func(v *vpcData) *vpcData {
		v.Tags = removeTagMapKeys(v.Tags, keys)
		return v
	}) {
		return cerrors.Newf(cerrors.NotFound, "network %q not found", id)
	}

	return nil
}

// UpdateSubnetTags merges labels into the subnetwork's label map.
//
//cloudemu:operation compute
func (m *Mock) UpdateSubnetTags(_ context.Context, id string, tags map[string]string) error {
	if !m.subnets.Update(id, func(s *subnetData) *subnetData {
		s.Tags = mergeTagMap(s.Tags, tags)
		return s
	}) {
		return cerrors.Newf(cerrors.NotFound, "subnetwork %q not found", id)
	}

	return nil
}

// RemoveSubnetTags removes the given label keys from a subnetwork.
//
//cloudemu:operation compute
func (m *Mock) RemoveSubnetTags(_ context.Context, id string, keys []string) error {
	if !m.subnets.Update(id, func(s *subnetData) *subnetData {
		s.Tags = removeTagMapKeys(s.Tags, keys)
		return s
	}) {
		return cerrors.Newf(cerrors.NotFound, "subnetwork %q not found", id)
	}

	return nil
}

// UpdateSecurityGroupTags merges labels into the firewall rule's label map.
//
//cloudemu:operation compute
func (m *Mock) UpdateSecurityGroupTags(_ context.Context, id string, tags map[string]string) error {
	if !m.securityGroups.Update(id, func(sg *sgData) *sgData {
		sg.Tags = mergeTagMap(sg.Tags, tags)
		return sg
	}) {
		return cerrors.Newf(cerrors.NotFound, "firewall rule %q not found", id)
	}

	return nil
}

// RemoveSecurityGroupTags removes the given label keys from a firewall rule.
//
//cloudemu:operation compute
func (m *Mock) RemoveSecurityGroupTags(_ context.Context, id string, keys []string) error {
	if !m.securityGroups.Update(id, func(sg *sgData) *sgData {
		sg.Tags = removeTagMapKeys(sg.Tags, keys)
		return sg
	}) {
		return cerrors.Newf(cerrors.NotFound, "firewall rule %q not found", id)
	}

	return nil
}

// mergeTagMap returns a fresh map containing existing's keys plus tags's
// keys (tags wins on overlap). The original existing map is not modified.
func mergeTagMap(existing, tags map[string]string) map[string]string {
	// Size the hint from the existing map only; adding len(tags) risks an integer
	// overflow in the allocation size. The map grows to absorb tags as needed, so
	// the result is unchanged.
	out := make(map[string]string, len(existing))

	for k, v := range existing {
		out[k] = v
	}

	for k, v := range tags {
		out[k] = v
	}

	return out
}

// removeTagMapKeys returns a fresh map with the listed keys removed.
func removeTagMapKeys(existing map[string]string, keys []string) map[string]string {
	if len(existing) == 0 {
		return existing
	}

	drop := make(map[string]struct{}, len(keys))
	for _, k := range keys {
		drop[k] = struct{}{}
	}

	out := make(map[string]string, len(existing))

	for k, v := range existing {
		if _, gone := drop[k]; gone {
			continue
		}

		out[k] = v
	}

	return out
}

// copyTags creates a shallow copy of a tags map.
func copyTags(tags map[string]string) map[string]string {
	if tags == nil {
		return make(map[string]string)
	}

	out := make(map[string]string, len(tags))
	for k, v := range tags {
		out[k] = v
	}

	return out
}

func toVPCInfo(v *vpcData) driver.VPCInfo {
	return driver.VPCInfo{
		ID:        v.ID,
		CIDRBlock: v.CIDRBlock,
		State:     v.State,
		Tags:      copyTags(v.Tags),
		CreatedAt: v.CreatedAt,
	}
}

func toSubnetInfo(s *subnetData) driver.SubnetInfo {
	return driver.SubnetInfo{
		ID:               s.ID,
		VPCID:            s.VPCID,
		CIDRBlock:        s.CIDRBlock,
		AvailabilityZone: s.AvailabilityZone,
		State:            s.State,
		Tags:             copyTags(s.Tags),
		GCPLogConfig:     slices.Clone(s.FlowLogs),
		CreatedAt:        s.CreatedAt,
	}
}

func toSGInfo(sg *sgData) driver.SecurityGroupInfo {
	ingress := make([]driver.SecurityRule, len(sg.IngressRules))
	copy(ingress, sg.IngressRules)

	egress := make([]driver.SecurityRule, len(sg.EgressRules))
	copy(egress, sg.EgressRules)

	return driver.SecurityGroupInfo{
		ID:           sg.ID,
		Name:         sg.Name,
		Description:  sg.Description,
		VPCID:        sg.VPCID,
		IngressRules: ingress,
		EgressRules:  egress,
		Tags:         copyTags(sg.Tags),
		CreatedAt:    sg.CreatedAt,
	}
}
