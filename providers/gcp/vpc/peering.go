package vpc

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Peering status constants.
const (
	PeeringStatusPending  = "pending-acceptance"
	PeeringStatusActive   = "active"
	PeeringStatusRejected = "rejected"
	PeeringStatusDeleted  = "deleted"
)

type peeringData struct {
	ID           string
	RequesterVPC string
	AccepterVPC  string
	Status       string
	CreatedAt    string
	Tags         map[string]string
}

// CreatePeeringConnection creates a VPC network peering between two networks.
func (m *Mock) CreatePeeringConnection(
	_ context.Context, cfg driver.PeeringConfig,
) (*driver.PeeringConnection, error) {
	if cfg.RequesterVPC == "" || cfg.AccepterVPC == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "both requester and accepter VPC IDs are required")
	}

	reqVPC, ok := m.vpcs.Get(cfg.RequesterVPC)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "requester VPC %q not found", cfg.RequesterVPC)
	}

	accVPC, ok := m.vpcs.Get(cfg.AccepterVPC)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "accepter VPC %q not found", cfg.AccepterVPC)
	}

	if cidrsOverlap(reqVPC.CIDRBlock, accVPC.CIDRBlock) {
		return nil, cerrors.New(cerrors.InvalidArgument, "VPC CIDRs must not overlap for peering")
	}

	id := idgen.GCPID(m.opts.ProjectID, "networkPeerings", idgen.GenerateID("peering-"))
	p := &peeringData{
		ID:           id,
		RequesterVPC: cfg.RequesterVPC,
		AccepterVPC:  cfg.AccepterVPC,
		Status:       PeeringStatusPending,
		CreatedAt:    m.opts.Clock.Now().Format(timeFormat),
		Tags:         copyTags(cfg.Tags),
	}
	m.peerings.Set(id, p)

	info := toPeeringInfo(p)

	return &info, nil
}

// AcceptPeeringConnection accepts a pending VPC network peering.
func (m *Mock) AcceptPeeringConnection(_ context.Context, peeringID string) error {
	return m.settlePeering(peeringID, PeeringStatusActive)
}

// RejectPeeringConnection rejects a pending VPC network peering.
func (m *Mock) RejectPeeringConnection(_ context.Context, peeringID string) error {
	return m.settlePeering(peeringID, PeeringStatusRejected)
}

// settlePeering moves a pending peering to status.
func (m *Mock) settlePeering(peeringID, status string) error {
	found, err := m.peerings.Mutate(peeringID, func(p **peeringData) error {
		if (*p).Status != PeeringStatusPending {
			return cerrors.Newf(cerrors.FailedPrecondition, "peering %q is in state %q, expected %q",
				peeringID, (*p).Status, PeeringStatusPending)
		}

		(*p).Status = status

		return nil
	})
	if !found {
		return cerrors.Newf(cerrors.NotFound, "peering %q not found", peeringID)
	}

	return err
}

// DeletePeeringConnection deletes a VPC network peering.
func (m *Mock) DeletePeeringConnection(_ context.Context, peeringID string) error {
	if !m.peerings.Delete(peeringID) {
		return cerrors.Newf(cerrors.NotFound, "peering %q not found", peeringID)
	}

	return nil
}

// DescribePeeringConnections returns VPC network peerings matching the given IDs.
func (m *Mock) DescribePeeringConnections(
	_ context.Context, ids []string,
) ([]driver.PeeringConnection, error) {
	return describeResources(m.peerings, ids, toPeeringInfo), nil
}

func toPeeringInfo(p *peeringData) driver.PeeringConnection {
	return driver.PeeringConnection{
		ID:           p.ID,
		RequesterVPC: p.RequesterVPC,
		AccepterVPC:  p.AccepterVPC,
		Status:       p.Status,
		CreatedAt:    p.CreatedAt,
		Tags:         copyTags(p.Tags),
	}
}

// cidrsOverlap checks whether two CIDR blocks overlap.
func cidrsOverlap(cidrA, cidrB string) bool {
	_, netA, errA := net.ParseCIDR(cidrA)
	_, netB, errB := net.ParseCIDR(cidrB)

	if errA != nil || errB != nil {
		return cidrA == cidrB
	}

	return netA.Contains(netB.IP) || netB.Contains(netA.IP)
}

// mockPublicIP generates a mock public IP from a counter value.
func mockPublicIP(id string) string {
	var sum int
	for _, c := range id {
		sum += int(c)
	}

	octet3 := sum % maxOctetValue
	octet4 := (sum / maxOctetValue) % maxOctetValue

	return fmt.Sprintf("10.0.%d.%d", octet3, octet4)
}

// Compile-time check that Mock owns the GCP network peerings.
var _ driver.GCPPeerings = (*Mock)(nil)

// Network peering values GCP reads back.
const (
	// peeringsTag holds a network's peerings[] as JSON. Each side of a GCP
	// peering is its own entry on its own network, so the record lives with
	// the network and snapshots with it.
	peeringsTag = "cloudemu:gcpNetPeerings"
	// subnetSecondaryTag mirrors the tag holding a subnetwork's secondary ranges.
	subnetSecondaryTag = "cloudemu:gcpSubnetSecondary"

	peeringActive       = "ACTIVE"
	peeringInactive     = "INACTIVE"
	defaultPeeringStack = stackIPv4Only

	updateStrategyIndependent = "INDEPENDENT"
	updateStrategyUnspecified = "UNSPECIFIED"
)

// storedPeering is one entry of a network's peerings tag. Its fields are
// those of driver.GCPNetworkPeering; State and StateDetails are computed on
// read and never stored.
type storedPeering struct {
	Name                           string `json:"name"`
	Network                        string `json:"network"`
	State                          string `json:"state,omitempty"`
	StateDetails                   string `json:"stateDetails,omitempty"`
	AutoCreateRoutes               bool   `json:"autoCreateRoutes"`
	ExchangeSubnetRoutes           bool   `json:"exchangeSubnetRoutes"`
	ExportCustomRoutes             *bool  `json:"exportCustomRoutes,omitempty"`
	ImportCustomRoutes             *bool  `json:"importCustomRoutes,omitempty"`
	ExportSubnetRoutesWithPublicIP *bool  `json:"exportSubnetRoutesWithPublicIp,omitempty"`
	ImportSubnetRoutesWithPublicIP *bool  `json:"importSubnetRoutesWithPublicIp,omitempty"`
	StackType                      string `json:"stackType,omitempty"`
	UpdateStrategy                 string `json:"updateStrategy,omitempty"`
}

// ListGCPPeerings returns a network's peerings, ACTIVE where the peer network
// has a peering back.
func (m *Mock) ListGCPPeerings(_ context.Context, project, network string) ([]driver.GCPNetworkPeering, error) {
	v, ok := m.findNetwork(project, network)
	if !ok {
		return nil, networkNotFound(network)
	}

	stored := peeringsOf(v.Tags)
	out := make([]driver.GCPNetworkPeering, 0, len(stored))

	for i := range stored {
		p := &stored[i]
		p.State, p.StateDetails = peeringInactive, "Waiting for peer network to connect."

		peerProj, peerName := peerOf(p.Network, project)
		if peer, found := m.findNetwork(peerProj, peerName); found && peersBack(peer, network, project, peerProj) {
			p.State, p.StateDetails = peeringActive, "Connected."
		}

		out = append(out, driver.GCPNetworkPeering(*p))
	}

	return out, nil
}

// AddGCPPeering adds a peering to a network after the checks GCP makes.
//
//cloudemu:operation compute
func (m *Mock) AddGCPPeering(_ context.Context, project, network string, p *driver.GCPNetworkPeering) error {
	if err := checkPeeringFields(p); err != nil {
		return err
	}

	if p.Name != "" && !validRFC1035(p.Name) {
		return invalidField("networkPeering.name", p.Name, "Must be a match of regex '"+nameRegex+"'")
	}

	return m.changePeerings(project, network, p.Name, func(v *vpcData, existing []storedPeering, _ int) ([]storedPeering, error) {
		if err := m.checkNewPeering(project, v, p, existing); err != nil {
			return nil, err
		}

		return append(existing, newPeering(p, project)), nil
	})
}

// RemoveGCPPeering removes the named peering from a network.
//
//cloudemu:operation compute
func (m *Mock) RemoveGCPPeering(_ context.Context, project, network, name string) error {
	return m.changePeerings(project, network, name, func(_ *vpcData, existing []storedPeering, idx int) ([]storedPeering, error) {
		if idx < 0 {
			return nil, peeringNotFound(name)
		}

		return slices.Delete(existing, idx, idx+1), nil
	})
}

// UpdateGCPPeering changes the mutable fields p sets on the named peering.
//
//cloudemu:operation compute
func (m *Mock) UpdateGCPPeering(_ context.Context, project, network string, p *driver.GCPNetworkPeering) error {
	if err := checkPeeringFields(p); err != nil {
		return err
	}

	return m.changePeerings(project, network, p.Name, func(_ *vpcData, existing []storedPeering, idx int) ([]storedPeering, error) {
		if idx < 0 {
			return nil, peeringNotFound(p.Name)
		}

		mergePeeringUpdate(&existing[idx], p)

		return existing, nil
	})
}

// changePeerings reads a network's peerings, lets change compute the new
// list and writes it, all under peeringMu, so two changes never interleave.
// idx is the position of the peering named name, or -1.
func (m *Mock) changePeerings(project, network, name string,
	change func(v *vpcData, existing []storedPeering, idx int) ([]storedPeering, error),
) error {
	m.peeringMu.Lock()
	defer m.peeringMu.Unlock()

	v, ok := m.findNetwork(project, network)
	if !ok {
		return networkNotFound(network)
	}

	if name == "" {
		return cerrors.New(cerrors.InvalidArgument, "peering name required")
	}

	existing := peeringsOf(v.Tags)
	idx := slices.IndexFunc(existing, func(e storedPeering) bool { return e.Name == name })

	next, err := change(v, existing, idx)
	if err != nil {
		return err
	}

	return m.savePeerings(v.ID, next)
}

// savePeerings writes a network's peerings tag, removing it when empty.
func (m *Mock) savePeerings(id string, peerings []storedPeering) error {
	var raw []byte

	if len(peerings) > 0 {
		b, err := json.Marshal(peerings)
		if err != nil {
			return cerrors.Newf(cerrors.Internal, "encode peerings: %v", err)
		}

		raw = b
	}

	if !m.vpcs.Update(id, func(v *vpcData) *vpcData {
		next := *v
		if raw == nil {
			next.Tags = removeTagMapKeys(v.Tags, []string{peeringsTag})
		} else {
			next.Tags = mergeTagMap(v.Tags, map[string]string{peeringsTag: string(raw)})
		}

		return &next
	}) {
		return cerrors.Newf(cerrors.NotFound, "network %q not found", id)
	}

	return nil
}

// checkNewPeering rejects an addPeering whose peer is missing or the network
// itself, whose name or peer network is taken, or, once the peer peers back
// so the peering would go ACTIVE, whose two networks have overlapping subnet
// ranges.
func (m *Mock) checkNewPeering(project string, self *vpcData, p *driver.GCPNetworkPeering, existing []storedPeering) error {
	if p.Network == "" {
		return cerrors.New(cerrors.InvalidArgument, "peer network required")
	}

	name := self.Tags[NetworkNameTag]
	peerProj, peerName := peerOf(p.Network, project)

	if peerName == name && peerProj == project {
		return cerrors.New(cerrors.InvalidArgument, "a network cannot peer with itself")
	}

	for i := range existing {
		if existing[i].Name == p.Name {
			return cerrors.Newf(cerrors.InvalidArgument, "There is already a peering %s on network %s", p.Name, name)
		}

		if proj, n := peerOf(existing[i].Network, project); n == peerName && proj == peerProj {
			return cerrors.Newf(cerrors.InvalidArgument, "Network %s is already peered with %s as %s",
				name, peerName, existing[i].Name)
		}
	}

	peer, ok := m.findNetwork(peerProj, peerName)
	if !ok {
		return networkNotFound(p.Network)
	}

	if !peersBack(peer, name, project, peerProj) {
		return nil
	}

	return m.checkPeeringRanges(project, self, peerProj, peer)
}

// checkPeeringRanges refuses a peering that would bring overlapping subnet
// ranges together once ACTIVE.
func (m *Mock) checkPeeringRanges(project string, self *vpcData, peerProj string, peer *vpcData) error {
	mine, theirs := m.networkRanges(project, self.ID), m.networkRanges(peerProj, peer.ID)
	if err := checkNoOverlap(mine, theirs); err != nil {
		return err
	}

	// A network may not see the same range through two of its peers either
	// (https://cloud.google.com/vpc/docs/vpc-peering#limitations).
	if err := m.checkCommonPeer(self, peer.ID, theirs, "peer", "local"); err != nil {
		return err
	}

	return m.checkCommonPeer(peer, self.ID, mine, "local", "peer")
}

// checkCommonPeer refuses ranges, those of the side network, that overlap a
// network actively peered with hub, the of network, other than skip.
func (m *Mock) checkCommonPeer(hub *vpcData, skip string, ranges []*net.IPNet, side, of string) error {
	for _, other := range m.activePeers(hub) {
		if other.data.ID == skip {
			continue
		}

		for _, a := range ranges {
			for _, b := range m.networkRanges(m.ownerOf(other.data.Tags), other.data.ID) {
				if a.Contains(b.IP) || b.Contains(a.IP) {
					return cerrors.Newf(cerrors.InvalidArgument,
						"An IP range in the %s network (%s) overlaps with an IP range (%s) in an active peer (%s) of the %s network.",
						side, a, b, other.data.Tags[NetworkNameTag], of)
				}
			}
		}
	}

	return nil
}

// checkNoOverlap returns InvalidArgument when a range of one network overlaps
// a range of the other.
func checkNoOverlap(mine, theirs []*net.IPNet) error {
	for _, a := range mine {
		for _, b := range theirs {
			if a.Contains(b.IP) || b.Contains(a.IP) {
				return cerrors.Newf(cerrors.InvalidArgument,
					"An IP range in the local network (%s) overlaps with an IP range (%s) in the peer network", a, b)
			}
		}
	}

	return nil
}

// networkRanges returns the primary and secondary ranges of the subnetworks
// project holds in the network with driver id.
func (m *Mock) networkRanges(project, id string) []*net.IPNet {
	var out []*net.IPNet

	add := func(cidr string) {
		if _, n, err := net.ParseCIDR(cidr); err == nil {
			out = append(out, n)
		}
	}

	for _, s := range m.subnets.All() {
		if s.VPCID != id || m.ownerOf(s.Tags) != project {
			continue
		}

		add(s.CIDRBlock)

		var secondary []struct {
			IPCIDRRange string `json:"ipCidrRange"`
		}

		if raw := s.Tags[subnetSecondaryTag]; raw != "" && json.Unmarshal([]byte(raw), &secondary) == nil {
			for _, r := range secondary {
				add(r.IPCIDRRange)
			}
		}
	}

	return out
}

// newPeering stores a peering with the defaults GCP applies: routes are always
// exchanged for subnets, subnet routes with public IPs are exported unless the
// caller opts out, and the stack is IPv4 only.
func newPeering(p *driver.GCPNetworkPeering, project string) storedPeering {
	out := storedPeering(*p)
	peerProj, peerName := peerOf(p.Network, project)

	out.Network = "projects/" + peerProj + "/global/networks/" + peerName
	out.State, out.StateDetails = "", ""
	out.AutoCreateRoutes = true
	out.ExchangeSubnetRoutes = true
	out.ExportSubnetRoutesWithPublicIP = boolOr(out.ExportSubnetRoutesWithPublicIP, true)
	out.ExportCustomRoutes = boolOr(out.ExportCustomRoutes, false)
	out.ImportCustomRoutes = boolOr(out.ImportCustomRoutes, false)
	out.ImportSubnetRoutesWithPublicIP = boolOr(out.ImportSubnetRoutesWithPublicIP, false)

	if out.StackType == "" {
		out.StackType = defaultPeeringStack
	}

	if out.UpdateStrategy == "" || out.UpdateStrategy == updateStrategyUnspecified {
		out.UpdateStrategy = updateStrategyIndependent
	}

	return out
}

// boolOr returns p, or a pointer to def when p is nil.
func boolOr(p *bool, def bool) *bool {
	if p != nil {
		return p
	}

	return &def
}

// mergePeeringUpdate applies updatePeering: the route exchange flags, stack
// type and update strategy are mutable, and only the fields src sets change.
func mergePeeringUpdate(dst *storedPeering, src *driver.GCPNetworkPeering) {
	for _, f := range []struct{ dst, src **bool }{
		{&dst.ExportCustomRoutes, &src.ExportCustomRoutes},
		{&dst.ImportCustomRoutes, &src.ImportCustomRoutes},
		{&dst.ExportSubnetRoutesWithPublicIP, &src.ExportSubnetRoutesWithPublicIP},
		{&dst.ImportSubnetRoutesWithPublicIP, &src.ImportSubnetRoutesWithPublicIP},
	} {
		if *f.src != nil {
			*f.dst = *f.src
		}
	}

	if src.StackType != "" {
		dst.StackType = src.StackType
	}

	if src.UpdateStrategy != "" && src.UpdateStrategy != updateStrategyUnspecified {
		dst.UpdateStrategy = src.UpdateStrategy
	}
}

// peeringsOf decodes the peerings stored in a network's tags.
func peeringsOf(tags map[string]string) []storedPeering {
	var out []storedPeering

	if raw := tags[peeringsTag]; raw != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}

	return out
}

// peersBack reports whether peer has a peering to the network named name in
// project.
func peersBack(peer *vpcData, name, project, peerProj string) bool {
	backs := peeringsOf(peer.Tags)

	for i := range backs {
		if proj, n := peerOf(backs[i].Network, peerProj); n == name && proj == project {
			return true
		}
	}

	return false
}

// peerOf returns the project and name a network reference names: a self
// link, a relative path or a bare name in project.
func peerOf(ref, project string) (peerProject, name string) {
	peerProject = scope.FromPath(ref)
	if peerProject == "" {
		peerProject = project
	}

	return peerProject, ref[strings.LastIndex(ref, "/")+1:]
}

// findNetwork returns the network named name in project.
func (m *Mock) findNetwork(project, name string) (*vpcData, bool) {
	for _, v := range m.vpcs.All() {
		if m.ownerOf(v.Tags) == project && v.Tags[NetworkNameTag] == name {
			return v, true
		}
	}

	return nil, false
}

func networkNotFound(name string) error {
	return cerrors.Newf(cerrors.NotFound, "network %s not found", name)
}

func peeringNotFound(name string) error {
	return cerrors.Newf(cerrors.NotFound, "peering %s not found", name)
}

// checkPeeringFields rejects a stackType or updateStrategy that the compute API
// does not define.
func checkPeeringFields(p *driver.GCPNetworkPeering) error {
	switch p.StackType {
	case "", stackIPv4Only, stackDual:
	default:
		return invalidField("networkPeering.stackType", p.StackType, "Must be IPV4_ONLY or IPV4_IPV6.")
	}

	switch p.UpdateStrategy {
	case "", updateStrategyUnspecified, updateStrategyIndependent, "CONSENSUS":
		return nil
	}

	return invalidField("networkPeering.updateStrategy", p.UpdateStrategy, "Must be INDEPENDENT or CONSENSUS.")
}

// peerNetwork is a network at the other end of an active peering.
type peerNetwork struct {
	data *vpcData
	path string
}

// activePeers returns the networks that v has an ACTIVE peering with.
func (m *Mock) activePeers(v *vpcData) []peerNetwork {
	project, name := m.ownerOf(v.Tags), v.Tags[NetworkNameTag]

	var out []peerNetwork

	peerings := peeringsOf(v.Tags)

	for i := range peerings {
		peerProj, peerName := peerOf(peerings[i].Network, project)

		peer, ok := m.findNetwork(peerProj, peerName)
		if !ok || !peersBack(peer, name, project, peerProj) {
			continue
		}

		out = append(out, peerNetwork{data: peer, path: peerings[i].Network})
	}

	return out
}

// peeringUser returns the path of the first peering the network with driver id
// has, or "". A peering that only the other network still has does not count.
func (m *Mock) peeringUser(id string) string {
	v, ok := m.vpcs.Get(id)
	if !ok {
		return ""
	}

	peerings := peeringsOf(v.Tags)
	if len(peerings) == 0 {
		return ""
	}

	return "projects/" + m.ownerOf(v.Tags) + "/global/networks/" + v.Tags[NetworkNameTag] + "/peerings/" + peerings[0].Name
}
