// Package vcn provides an in-memory mock implementation of OCI Virtual Cloud
// Network. It implements the portable networking driver: a VCN is the VPC, a
// network security group is the security group, and a security list is the
// network ACL.
package vcn

import (
	"context"
	"encoding/binary"
	"net"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/ocierr"
	"github.com/stackshy/cloudemu/v2/internal/ocitags"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const timeFormat = time.RFC3339

// OCI lifecycle states. Real VCN resources report these rather than EC2's
// lowercase ones, and the wire layer passes them straight through.
const (
	StateDetached = "DETACHED"
	StateAttached = "ATTACHED"
)

// OCID resource type segments.
const (
	typeVCN            = "vcn"
	typeSubnet         = "subnet"
	typeNSG            = "networksecuritygroup"
	typeSecurityList   = "securitylist"
	typeRouteTable     = "routetable"
	typeInternetGW     = "internetgateway"
	typeNATGateway     = "natgateway"
	typeServiceGateway = "servicegateway"
	typeDHCPOptions    = "dhcpoptions"
	typeVNIC           = "vnic"
	typePrivateIP      = "privateip"
	typePublicIP       = "publicip"
	typeLocalPeering   = "localpeeringgateway"
	typeLog            = "log"
)

// Compile-time check that Mock implements driver.Networking.
var (
	_ driver.Networking = (*Mock)(nil)
	_ driver.OCINetwork = (*Mock)(nil)
)

// Optional driver capabilities, discovered by type assertion.
var (
	_ driver.VPCAttributes           = (*Mock)(nil)
	_ driver.NetworkInterfaces       = (*Mock)(nil)
	_ driver.NetworkInterfaceCreator = (*Mock)(nil)
)

type vcnData struct {
	ID string
	// CIDRBlocks holds every block the VCN carries; the first is the one the
	// portable projection reports, since it has room for a single block.
	CIDRBlocks            []string
	State                 string
	Tags                  map[string]string
	DefinedTags           map[string]map[string]string
	DNSSupport            bool
	DNSHostnames          bool
	DefaultRouteTableID   string
	DefaultSecurityListID string
	DefaultDHCPOptionsID  string
}

// Mock is an in-memory mock implementation of the OCI VCN service.
type Mock struct {
	// mu spans the reads and writes a single operation makes across stores:
	// checks such as AssociateAddress's 1:1 guard read one store before writing
	// another.
	mu sync.RWMutex

	vcns          *memstore.Store[*vcnData]
	subnets       *memstore.Store[*subnetData]
	nsgs          *memstore.Store[*nsgData]
	securityLists *memstore.Store[*securityListData]
	routeTables   *memstore.Store[*routeTableData]
	rtAssocs      *memstore.Store[*rtAssocData]
	igws          *memstore.Store[*igwData]
	natGateways   *memstore.Store[*natGatewayData]
	serviceGWs    *memstore.Store[*serviceGatewayData]
	publicIPs     *memstore.Store[*publicIPData]
	vnics         *memstore.Store[*vnicData]
	privateIPs    *memstore.Store[*privateIPData]
	dhcpOptions   *memstore.Store[*dhcpOptionsData]
	peerings      *memstore.Store[*peeringData]
	lpgs          *memstore.Store[*lpgData]
	flowLogs      *memstore.Store[*flowLogData]
	// scopes and created hold what the portable projections have no room for:
	// the compartment a resource was created in and when, keyed by OCID.
	scopes  *memstore.Store[scope.Scope]
	created *memstore.Store[string]
	opts    *config.Options

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates a new OCI VCN mock.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:        writes,
		vcns:          memstore.New[*vcnData](counted),
		subnets:       memstore.New[*subnetData](counted),
		nsgs:          memstore.New[*nsgData](counted),
		securityLists: memstore.New[*securityListData](counted),
		routeTables:   memstore.New[*routeTableData](counted),
		rtAssocs:      memstore.New[*rtAssocData](counted),
		igws:          memstore.New[*igwData](counted),
		natGateways:   memstore.New[*natGatewayData](counted),
		serviceGWs:    memstore.New[*serviceGatewayData](counted),
		publicIPs:     memstore.New[*publicIPData](counted),
		vnics:         memstore.New[*vnicData](counted),
		privateIPs:    memstore.New[*privateIPData](counted),
		dhcpOptions:   memstore.New[*dhcpOptionsData](counted),
		peerings:      memstore.New[*peeringData](counted),
		lpgs:          memstore.New[*lpgData](counted),
		flowLogs:      memstore.New[*flowLogData](counted),
		scopes:        memstore.New[scope.Scope](counted),
		created:       memstore.New[string](counted),
		opts:          opts,
	}
}

// Scope returns the compartment a resource was created in. It is an OPTIONAL
// capability, discovered by type assertion: the portable Networking driver
// has no compartment parameter, so OCI scoping is exposed alongside it.
//
//cloudemu:nointercept a part of an answer; no OCI operation
func (m *Mock) Scope(id string) scope.Scope {
	m.mu.RLock()
	defer m.mu.RUnlock()

	s, _ := m.scopes.Get(id)

	return s
}

// ChangeCompartment moves a resource to another compartment. Deleting the
// resource forgets it.
//
//cloudemu:operation workrequest
func (m *Mock) ChangeCompartment(_ context.Context, id, compartmentID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := ocierr.RequireCompartment(compartmentID); err != nil {
		return err
	}

	if !m.created.Has(id) {
		return cerrors.Newf(cerrors.NotFound, "resource %q not found", id)
	}

	m.scopes.Set(id, scope.Scope{Compartment: compartmentID})

	return nil
}

// Created returns the OCI timestamp a resource was created at, or the empty
// string for an unknown OCID. Part of the same optional capability as Scope.
//
//cloudemu:nointercept a part of an answer; no OCI operation
func (m *Mock) Created(id string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	t, _ := m.created.Get(id)

	return t
}

// newOCID mints an OCID for the given resource type in the configured realm
// and region.
func (m *Mock) newOCID(resourceType string) string {
	return idgen.OCID(resourceType, m.opts.Realm, m.opts.OCIRegion())
}

// now returns the current time in OCI's timestamp format.
func (m *Mock) now() string {
	return m.opts.Clock.Now().UTC().Format(timeFormat)
}

// record stamps a newly created resource with its creation time and the
// compartment of the call, the default one when ctx names none.
func (m *Mock) record(ctx context.Context, id string) {
	m.scopes.Set(id, scope.Scope{Compartment: scope.CompartmentOr(ctx, m.opts.CompartmentID)})
	m.created.Set(id, m.now())
}

// forget drops the scope and creation time of a deleted resource.
func (m *Mock) forget(id string) {
	m.scopes.Delete(id)
	m.created.Delete(id)
}

// CreateVPC creates a VCN along with the default route table, security list
// and DHCP options real OCI creates with it.
func (m *Mock) CreateVPC(ctx context.Context, cfg driver.VPCConfig) (*driver.VPCInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := validateCIDR(cfg.CIDRBlock, "VCN"); err != nil {
		return nil, err
	}

	id := m.newOCID(typeVCN)
	v := &vcnData{
		ID:          id,
		CIDRBlocks:  []string{cfg.CIDRBlock},
		State:       driver.OCIStateAvailable,
		Tags:        copyTags(cfg.Tags),
		DefinedTags: ocitags.CloneDefined(cfg.DefinedTags),
		DNSSupport:  true,
	}

	m.record(ctx, id)

	v.DefaultRouteTableID = m.newDefaultRouteTable(ctx, v)
	v.DefaultSecurityListID = m.newDefaultSecurityList(ctx, v)
	v.DefaultDHCPOptionsID = m.newDefaultDHCPOptions(ctx, v)

	m.vcns.Set(id, v)

	info := toVPCInfo(v)

	return &info, nil
}

// CreateVCN creates a VCN with all its CIDR blocks. A refused block leaves no
// VCN behind.
func (m *Mock) CreateVCN(ctx context.Context, spec driver.OCIVCNSpec) (*driver.VPCInfo, error) {
	if err := ocierr.RequireCompartment(spec.CompartmentID); err != nil {
		return nil, err
	}

	if err := checkDNSLabel(spec.Tags); err != nil {
		return nil, err
	}

	if spec.CIDRBlock != "" && len(spec.CIDRBlocks) > 0 {
		return nil, cerrors.New(cerrors.InvalidArgument, "cidrBlock and cidrBlocks are mutually exclusive")
	}

	cidrs := spec.CIDRBlocks
	if len(cidrs) == 0 {
		cidrs = []string{spec.CIDRBlock}
	}

	info, err := m.CreateVPC(scope.WithCompartment(ctx, spec.CompartmentID),
		driver.VPCConfig{CIDRBlock: cidrs[0], Tags: spec.Tags, DefinedTags: spec.DefinedTags})
	if err != nil {
		return nil, err
	}

	if err := m.AddVCNCIDRs(ctx, info.ID, cidrs[1:]); err != nil {
		_ = m.DeleteVPC(ctx, info.ID)

		return nil, err
	}

	return info, nil
}

// FindVCNs lists the VCNs with the given display name (exact) and state (any
// case). A state OCI does not know is refused.
func (m *Mock) FindVCNs(ctx context.Context, filter driver.OCIVCNFilter) ([]driver.VPCInfo, error) {
	if !validState(filter.State) {
		return nil, cerrors.New(cerrors.InvalidArgument, "lifecycleState "+filter.State+
			" is not one of PROVISIONING, AVAILABLE, TERMINATING, TERMINATED")
	}

	infos, err := m.DescribeVPCs(ctx, nil)
	if err != nil {
		return nil, err
	}

	return slices.DeleteFunc(infos, func(v driver.VPCInfo) bool {
		return filter.DisplayName != "" && v.Tags[driver.OCITagDisplayName] != filter.DisplayName ||
			filter.State != "" && !strings.EqualFold(v.State, filter.State)
	}), nil
}

func validState(state string) bool {
	switch strings.ToUpper(state) {
	case "", "PROVISIONING", "AVAILABLE", "TERMINATING", "TERMINATED":
		return true
	default:
		return false
	}
}

// dnsLabelPattern is OCI's rule for the DNS label of a VCN or subnet.
var dnsLabelPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]{0,14}$`)

// checkDNSLabel checks the DNS label among a resource's tags, if it has one.
func checkDNSLabel(tags map[string]string) error {
	if label := tags[driver.OCITagDNSLabel]; label != "" && !dnsLabelPattern.MatchString(label) {
		return cerrors.New(cerrors.InvalidArgument,
			"dnsLabel must start with a letter, contain only letters and digits, and be at most 15 characters")
	}

	return nil
}

// DeleteVPC deletes a VCN. Real OCI refuses while the VCN still holds
// subnets or gateways, and takes its default resources down with it.
func (m *Mock) DeleteVPC(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	v, ok := m.vcns.Get(id)
	if !ok {
		return vcnNotFound(id)
	}

	if err := m.vcnIsEmpty(id); err != nil {
		return err
	}

	m.routeTables.Delete(v.DefaultRouteTableID)
	m.securityLists.Delete(v.DefaultSecurityListID)
	m.dhcpOptions.Delete(v.DefaultDHCPOptionsID)
	m.forget(v.DefaultRouteTableID)
	m.forget(v.DefaultSecurityListID)
	m.forget(v.DefaultDHCPOptionsID)
	m.vcns.Delete(id)
	m.forget(id)

	return nil
}

// vcnIsEmpty reports whether anything still references the VCN. Real OCI
// refuses the delete until every attached resource is gone; only the three
// default resources OCI created with the VCN go down with it, so a non-default
// route table, security list or DHCP options set blocks the same way a subnet
// does.
func (m *Mock) vcnIsEmpty(id string) error {
	attached := []struct {
		what string
		held bool
	}{
		{"subnets", anyIn(m.subnets, func(s *subnetData) bool { return s.VCNID == id })},
		{"internet gateways", anyIn(m.igws, func(g *igwData) bool { return g.VCNID == id })},
		{"NAT gateways", anyIn(m.natGateways, func(g *natGatewayData) bool { return g.VCNID == id })},
		{"service gateways", anyIn(m.serviceGWs, func(g *serviceGatewayData) bool { return g.VCNID == id })},
		{"network security groups", anyIn(m.nsgs, func(n *nsgData) bool { return n.VCNID == id })},
		{"route tables", anyIn(m.routeTables, func(rt *routeTableData) bool {
			return rt.VCNID == id && !rt.IsDefault
		})},
		{"security lists", anyIn(m.securityLists, func(sl *securityListData) bool {
			return sl.VCNID == id && !sl.IsDefault
		})},
		{"DHCP options", anyIn(m.dhcpOptions, func(d *dhcpOptionsData) bool {
			return d.VCNID == id && !d.IsDefault
		})},
		{"peerings", anyIn(m.peerings, func(p *peeringData) bool {
			return p.RequesterVCN == id || p.AccepterVCN == id
		})},
		{"local peering gateways", anyIn(m.lpgs, func(g *lpgData) bool { return g.VCNID == id })},
	}

	for _, a := range attached {
		if a.held {
			return cerrors.Newf(cerrors.FailedPrecondition, "VCN %q still has %s", id, a.what)
		}
	}

	return nil
}

// DescribeVPCs returns VCNs matching the given OCIDs, or all if ids is empty.
func (m *Mock) DescribeVPCs(_ context.Context, ids []string) ([]driver.VPCInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return describeResources(m.vcns, ids, toVPCInfo), nil
}

// ModifyVPCAttribute toggles the VCN's internal DNS resolver, which OCI
// drives off the VCN's DNS label rather than a pair of standalone flags.
func (m *Mock) ModifyVPCAttribute(_ context.Context, id string, update driver.VPCAttributeUpdate) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.vcns.Update(id, func(v *vcnData) *vcnData {
		if update.EnableDNSSupport != nil {
			v.DNSSupport = *update.EnableDNSSupport
		}

		if update.EnableDNSHostnames != nil {
			v.DNSHostnames = *update.EnableDNSHostnames
		}

		return v
	}) {
		return vcnNotFound(id)
	}

	return nil
}

// UpdateVPCTags merges freeform tags into the VCN's tag map.
func (m *Mock) UpdateVPCTags(_ context.Context, id string, tags map[string]string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.vcns.Update(id, func(v *vcnData) *vcnData {
		v.Tags = mergeTagMap(v.Tags, tags)
		return v
	}) {
		return vcnNotFound(id)
	}

	return nil
}

// RemoveVPCTags removes the given freeform tag keys from a VCN.
func (m *Mock) RemoveVPCTags(_ context.Context, id string, keys []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.vcns.Update(id, func(v *vcnData) *vcnData {
		v.Tags = removeTagMapKeys(v.Tags, keys)
		return v
	}) {
		return vcnNotFound(id)
	}

	return nil
}

// VCNCIDRs returns every CIDR block a VCN carries, primary first. It is part
// of the same optional capability as Scope: the portable VPC projection holds
// a single block, while OCI lets a VCN carry several.
//
//cloudemu:nointercept a part of an answer; no OCI operation
func (m *Mock) VCNCIDRs(vcnID string) []string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	v, ok := m.vcns.Get(vcnID)
	if !ok {
		return nil
	}

	return copyStringSlice(v.CIDRBlocks)
}

// AddVCNCIDR adds a secondary CIDR block to a VCN, refusing one that overlaps
// a block it already carries.
//
//cloudemu:operation workrequest
func (m *Mock) AddVCNCIDR(_ context.Context, vcnID, cidr string) error {
	if err := ocierr.Required("cidrBlock", cidr); err != nil {
		return err
	}

	return m.addCIDR(vcnID, cidr)
}

func (m *Mock) addCIDR(vcnID, cidr string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := validateCIDR(cidr, "VCN"); err != nil {
		return err
	}

	// The read and the write below are separated so neither runs inside the
	// other's store lock; m.mu is what makes the pair atomic.
	v, ok := m.vcns.Get(vcnID)
	if !ok {
		return vcnNotFound(vcnID)
	}

	for _, held := range v.CIDRBlocks {
		if cidrsOverlap(held, cidr) {
			return cerrors.Newf(cerrors.InvalidArgument,
				"CIDR block %q overlaps CIDR block %q of VCN %q", cidr, held, vcnID)
		}
	}

	m.vcns.Update(vcnID, func(edit *vcnData) *vcnData {
		edit.CIDRBlocks = append(edit.CIDRBlocks, cidr)

		return edit
	})

	return nil
}

// AddVCNCIDRs adds the further blocks a CreateVcn names. OCI reports no work
// request for them, unlike AddVCNCIDR.
func (m *Mock) AddVCNCIDRs(_ context.Context, vcnID string, cidrs []string) error {
	for _, cidr := range cidrs {
		if err := m.addCIDR(vcnID, cidr); err != nil {
			return err
		}
	}

	return nil
}

// RemoveVCNCIDR drops a CIDR block from a VCN. Real OCI refuses while a subnet
// still sits in the block, and a VCN always keeps at least one block.
//
//cloudemu:operation workrequest
func (m *Mock) RemoveVCNCIDR(_ context.Context, vcnID, cidr string) error {
	if err := ocierr.Required("cidrBlock", cidr); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	v, ok := m.vcns.Get(vcnID)
	if !ok {
		return vcnNotFound(vcnID)
	}

	at := indexOf(v.CIDRBlocks, cidr)
	if at < 0 {
		return cerrors.Newf(cerrors.NotFound, "VCN %q has no CIDR block %q", vcnID, cidr)
	}

	if len(v.CIDRBlocks) == 1 {
		return cerrors.Newf(cerrors.FailedPrecondition, "VCN %q must keep at least one CIDR block", vcnID)
	}

	for _, s := range m.subnets.All() {
		if s.VCNID == vcnID && cidrContains(cidr, s.CIDRBlock) {
			return cerrors.Newf(cerrors.FailedPrecondition,
				"CIDR block %q still holds subnet %q", cidr, s.ID)
		}
	}

	m.vcns.Update(vcnID, func(edit *vcnData) *vcnData {
		edit.CIDRBlocks = slices.Delete(edit.CIDRBlocks, at, at+1)

		return edit
	})

	return nil
}

// Defaults returns the default resources created with a VCN.
//
//cloudemu:nointercept a part of an answer; no OCI operation
func (m *Mock) Defaults(vcnID string) driver.OCIDefaultResources {
	m.mu.RLock()
	defer m.mu.RUnlock()

	v, ok := m.vcns.Get(vcnID)
	if !ok {
		return driver.OCIDefaultResources{}
	}

	return driver.OCIDefaultResources{
		RouteTableID:   v.DefaultRouteTableID,
		SecurityListID: v.DefaultSecurityListID,
		DHCPOptionsID:  v.DefaultDHCPOptionsID,
	}
}

func toVPCInfo(v *vcnData) driver.VPCInfo {
	return driver.VPCInfo{
		ID:                 v.ID,
		CIDRBlock:          primaryCIDR(v),
		State:              v.State,
		Tags:               copyTags(v.Tags),
		DefinedTags:        ocitags.CloneDefined(v.DefinedTags),
		EnableDNSSupport:   v.DNSSupport,
		EnableDNSHostnames: v.DNSHostnames,
	}
}

func vcnNotFound(id string) error {
	return cerrors.Newf(cerrors.NotFound, "VCN %q not found", id)
}

// primaryCIDR is the block a VCN was created with, and the one the portable
// projection reports.
func primaryCIDR(v *vcnData) string {
	if len(v.CIDRBlocks) == 0 {
		return ""
	}

	return v.CIDRBlocks[0]
}

// describeResources lists a store, filtered to ids when any are given.
// Unfiltered lists come back ordered by OCID so paging is deterministic.
func describeResources[T any, R any](store *memstore.Store[T], ids []string, toInfo func(T) R) []R {
	if len(ids) == 0 {
		all := store.SortedValues()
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

// mutate applies fn to a clone of a stored resource and stores it, so a
// read-modify-write never races another writer. It reports notFound when the
// OCID is unknown, and otherwise whatever fn returns; a failed fn changes
// nothing.
func mutate[T any](store *memstore.Store[*T], id string, notFound error, fn func(*T) error) error {
	found, err := store.Mutate(id, func(p **T) error { return fn(*p) })
	if !found {
		return notFound
	}

	return err
}

// validateCIDR rejects an empty or unparseable CIDR block.
func validateCIDR(cidr, what string) error {
	if cidr == "" {
		return cerrors.Newf(cerrors.InvalidArgument, "%s CIDR block is required", what)
	}

	if _, _, err := net.ParseCIDR(cidr); err != nil {
		return cerrors.Newf(cerrors.InvalidArgument, "invalid %s CIDR block %q", what, cidr)
	}

	return nil
}

// cidrContains reports whether outer fully contains inner.
func cidrContains(outer, inner string) bool {
	_, outerNet, err := net.ParseCIDR(outer)
	if err != nil {
		return false
	}

	innerIP, innerNet, err := net.ParseCIDR(inner)
	if err != nil {
		return false
	}

	outerOnes, _ := outerNet.Mask.Size()
	innerOnes, _ := innerNet.Mask.Size()

	return outerNet.Contains(innerIP) && outerOnes <= innerOnes
}

// containedInAny reports whether any of the outer blocks fully contains inner.
func containedInAny(outer []string, inner string) bool {
	for _, o := range outer {
		if cidrContains(o, inner) {
			return true
		}
	}

	return false
}

// anyOverlap reports whether any block on one side overlaps any on the other.
func anyOverlap(left, right []string) bool {
	for _, l := range left {
		for _, r := range right {
			if cidrsOverlap(l, r) {
				return true
			}
		}
	}

	return false
}

// indexOf returns the position of want in src, or -1.
func indexOf(src []string, want string) int {
	for i, v := range src {
		if v == want {
			return i
		}
	}

	return -1
}

// cidrsOverlap reports whether two CIDR blocks share any address.
func cidrsOverlap(cidrA, cidrB string) bool {
	_, netA, errA := net.ParseCIDR(cidrA)
	_, netB, errB := net.ParseCIDR(cidrB)

	if errA != nil || errB != nil {
		return cidrA == cidrB
	}

	return netA.Contains(netB.IP) || netB.Contains(netA.IP)
}

// hostIP returns the address offset hosts into a CIDR block, or the empty
// string when the block is not a parseable IPv4 network.
func hostIP(cidr string, offset uint32) string {
	_, ipnet, err := net.ParseCIDR(cidr)
	if err != nil {
		return ""
	}

	base := ipnet.IP.To4()
	if base == nil {
		return ""
	}

	out := make(net.IP, net.IPv4len)
	binary.BigEndian.PutUint32(out, binary.BigEndian.Uint32(base)+offset)

	return out.String()
}

// mergeTagMap returns a fresh map containing existing's keys plus tags's keys
// (tags wins on overlap). The original map is not modified.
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

// copyStringSlice creates a shallow copy of a string slice.
func copyStringSlice(src []string) []string {
	if src == nil {
		return nil
	}

	out := make([]string, len(src))
	copy(out, src)

	return out
}

// anyIn reports whether any value in a store satisfies match.
func anyIn[T any](store *memstore.Store[T], match func(T) bool) bool {
	for _, v := range store.All() {
		if match(v) {
			return true
		}
	}

	return false
}

// getOne reads one resource through its listing and names its kind when there
// is none.
func getOne[T any](
	ctx context.Context, describe func(context.Context, []string) ([]T, error), kind, id string,
) (*T, error) {
	found, err := describe(ctx, []string{id})
	if err != nil {
		return nil, err
	}

	if len(found) == 0 {
		return nil, cerrors.Newf(cerrors.NotFound, "%s %s not found", kind, id)
	}

	return &found[0], nil
}

// GetVCN implements driver.OCINetwork.
func (m *Mock) GetVCN(ctx context.Context, id string) (*driver.VPCInfo, error) {
	return getOne(ctx, m.DescribeVPCs, "vcn", id)
}

// GetVCNSubnet implements driver.OCINetwork.
func (m *Mock) GetVCNSubnet(ctx context.Context, id string) (*driver.SubnetInfo, error) {
	return getOne(ctx, m.DescribeSubnets, "subnet", id)
}

// GetVCNRouteTable implements driver.OCINetwork.
func (m *Mock) GetVCNRouteTable(ctx context.Context, id string) (*driver.RouteTable, error) {
	return getOne(ctx, m.DescribeRouteTables, "routeTable", id)
}

// GetSecurityList implements driver.OCINetwork.
func (m *Mock) GetSecurityList(ctx context.Context, id string) (*driver.NetworkACL, error) {
	return getOne(ctx, m.DescribeNetworkACLs, "securityList", id)
}

// GetNSG implements driver.OCINetwork.
func (m *Mock) GetNSG(ctx context.Context, id string) (*driver.SecurityGroupInfo, error) {
	return getOne(ctx, m.DescribeSecurityGroups, "networkSecurityGroup", id)
}

// GetInternetGateway implements driver.OCINetwork.
func (m *Mock) GetInternetGateway(ctx context.Context, id string) (*driver.InternetGateway, error) {
	return getOne(ctx, m.DescribeInternetGateways, "internetGateway", id)
}

// GetNATGateway implements driver.OCINetwork.
func (m *Mock) GetNATGateway(ctx context.Context, id string) (*driver.NATGateway, error) {
	return getOne(ctx, m.DescribeNATGateways, "natGateway", id)
}

// GetServiceGateway implements driver.OCINetwork.
func (m *Mock) GetServiceGateway(ctx context.Context, id string) (*driver.VPCEndpoint, error) {
	return getOne(ctx, m.DescribeVPCEndpoints, "serviceGateway", id)
}

// GetLocalPeeringGateway implements driver.OCINetwork.
func (m *Mock) GetLocalPeeringGateway(ctx context.Context, id string) (*driver.OCILocalPeeringGateway, error) {
	return getOne(ctx, m.DescribeLocalPeeringGateways, "localPeeringGateway", id)
}

// GetDHCPOptions implements driver.OCINetwork.
func (m *Mock) GetDHCPOptions(ctx context.Context, id string) (*driver.OCIDHCPOptions, error) {
	return getOne(ctx, m.DescribeDHCPOptions, "dhcpOptions", id)
}

// GetPublicIP implements driver.OCINetwork.
func (m *Mock) GetPublicIP(ctx context.Context, id string) (*driver.ElasticIP, error) {
	return getOne(ctx, m.DescribeAddresses, "publicIp", id)
}

// GetPrivateIP implements driver.OCINetwork.
func (m *Mock) GetPrivateIP(ctx context.Context, id string) (*driver.OCIPrivateIP, error) {
	return getOne(ctx, m.DescribePrivateIPs, "privateIp", id)
}

// GetVNIC implements driver.OCINetwork.
func (m *Mock) GetVNIC(ctx context.Context, id string) (*driver.OCIVNIC, error) {
	return getOne(ctx, m.DescribeVNICs, "vnic", id)
}
