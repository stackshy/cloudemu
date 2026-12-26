package vpc

import (
	"context"
	"encoding/json"
	"net"
	"slices"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/ipalloc"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Compile-time check that Mock owns the subnet IP leases.
var _ driver.SubnetIPs = (*Mock)(nil)

// Address body members the leases read and write.
const (
	addressTypeInternal = "INTERNAL"
	fieldAddress        = "address"
	fieldUsers          = "users"
	statusReserved      = "RESERVED"
	statusInUse         = "IN_USE"

	// purposeSharedVIP lets several internal forwarding rules use one address.
	purposeSharedVIP = "SHARED_LOADBALANCER_VIP"

	// reasonIPSpaceExhausted is Compute's name for a range with no free IP.
	reasonIPSpaceExhausted = "IP_SPACE_EXHAUSTED"
)

// subnetLease is one IP of a subnetwork and what holds it.
type subnetLease struct {
	// Holder is the path of the reserved address that holds the IP or, for an
	// ephemeral IP, of the resource using it.
	Holder string `json:"holder"`
	// Address is true when Holder is a reserved address. Users are then the
	// resources using it.
	Address bool     `json:"address,omitempty"`
	Users   []string `json:"users,omitempty"`
	// Shared lets several forwarding rules use the address.
	Shared bool `json:"shared,omitempty"`
}

// takes reports whether holder may use the reserved address of l beside its
// current users.
func (l *subnetLease) takes(holder string) bool {
	isRule := func(path string) bool { return strings.Contains(path, "/forwardingRules/") }

	return len(l.Users) == 0 || l.Shared && isRule(holder) && isRule(l.Users[0])
}

// ReserveSubnetIP leases want, or the first free host address, in subnet to
// holder. Reserving the IP of a reserved address makes holder its user.
func (m *Mock) ReserveSubnetIP(ctx context.Context, subnet, want, holder string) (string, error) {
	return m.reserve(ctx, subnet, want, func(s *subnetData, ip string) error {
		l, taken := s.Leases[ip]

		switch {
		case !taken:
			l = subnetLease{Holder: holder}
		case l.Holder == holder || slices.Contains(l.Users, holder):
			return nil
		case l.Address && l.takes(holder):
			l.Users = append(l.Users, holder)
		default:
			return ipInUse(ip)
		}

		s.Leases[ip] = l

		return nil
	})
}

// ReleaseSubnetIP drops holder's lease on ip. A reserved address holder used
// goes back to RESERVED with no users.
func (m *Mock) ReleaseSubnetIP(ctx context.Context, subnet, ip, holder string) {
	// A lease in a missing subnetwork is already gone.
	id, _, err := m.subnetByRef(ctx, subnet)
	if err != nil {
		return
	}

	m.subnets.Update(id, func(s *subnetData) *subnetData {
		l := s.Leases[ip]

		switch {
		case l.Address:
			l.Users = slices.DeleteFunc(l.Users, func(u string) bool { return u == holder })
			s.Leases[ip] = l
		case l.Holder == holder:
			delete(s.Leases, ip)
		}

		return s
	})
}

// reserveAddress leases want, or the first free host address, in subnet to the
// reserved address with path addr. The ephemeral IP of a resource is promoted:
// the address holds it from now on, with the resource as its user.
func (m *Mock) reserveAddress(ctx context.Context, subnet, want, addr string, shared bool) (string, error) {
	return m.reserve(ctx, subnet, want, func(s *subnetData, ip string) error {
		next := subnetLease{Holder: addr, Address: true, Shared: shared}

		if l, taken := s.Leases[ip]; taken {
			if l.Address {
				return ipInUse(ip)
			}

			next.Users = []string{l.Holder}
		}

		s.Leases[ip] = next

		return nil
	})
}

// releaseAddress drops the lease of the reserved address with path addr. While
// a resource uses the address it fails with GCPReasonResourceInUse naming the user.
func (m *Mock) releaseAddress(ctx context.Context, subnet, ip, addr string) error {
	id, _, err := m.subnetByRef(ctx, subnet)
	if cerrors.IsNotFound(err) {
		return nil
	}

	_, err = m.subnets.Mutate(id, func(p **subnetData) error {
		l := (*p).Leases[ip]

		switch {
		case !l.Address || l.Holder != addr:
			return nil
		case len(l.Users) > 0:
			return cerrors.NewReasonf(cerrors.FailedPrecondition, driver.GCPReasonResourceInUse,
				"The address resource '%s' is already being used by '%s'", addr, l.Users[0])
		}

		delete((*p).Leases, ip)

		return nil
	})

	return err
}

// reserve picks the IP of a new lease in subnet, want or the first free host
// address, and records it with take. All of it is one step under the store lock.
func (m *Mock) reserve(ctx context.Context, subnet, want string, take func(s *subnetData, ip string) error) (string, error) {
	id, path, err := m.subnetByRef(ctx, subnet)
	if err != nil {
		return "", err
	}

	ip := want

	found, err := m.subnets.Mutate(id, func(p **subnetData) error {
		s := *p

		if s.Leases == nil {
			s.Leases = map[string]subnetLease{}
		}

		if want == "" {
			ip = firstFreeIP(s)
			if ip == "" {
				return cerrors.NewReasonf(cerrors.ResourceExhausted, reasonIPSpaceExhausted, "IP space of '%s' is exhausted.", path)
			}
		} else if !ipalloc.GCP.Usable(s.CIDRBlock, want) {
			return cerrors.Newf(cerrors.InvalidArgument,
				"Requested internal IP address '%s' is outside the subnetwork '%s' range %s", want, path, s.CIDRBlock)
		}

		return take(s, ip)
	})

	switch {
	case !found:
		return "", subnetNotFound(path)
	case err != nil:
		return "", err
	}

	return ip, nil
}

func ipInUse(ip string) error {
	return cerrors.Newf(cerrors.InvalidArgument, "IP address '%s' is already being used by another resource", ip)
}

// firstFreeIP is the lowest host address of s no lease holds, or "".
func firstFreeIP(s *subnetData) string {
	taken := make(map[string]bool, len(s.Leases))
	for k := range s.Leases {
		taken[k] = true
	}

	return ipalloc.GCP.FirstFree(s.CIDRBlock, taken)
}

// subnetByRef finds the subnetwork a reference names: a driver id, or a GCP
// path (projects/P/regions/R/subnetworks/N, regions/R/subnetworks/N, or a URL
// ending in one). It returns the driver id and the subnetwork's relative path.
func (m *Mock) subnetByRef(ctx context.Context, ref string) (id, path string, err error) {
	if s, ok := m.subnets.Get(ref); ok {
		return s.ID, m.subnetPath(s), nil
	}

	path = relativeRef(ref, m.project(ctx), "regions/-", fieldSubnets)

	key, ok := parseRef(path)
	if !ok || key.Collection != fieldSubnets {
		return "", path, subnetNotFound(path)
	}

	for _, s := range m.subnets.All() {
		if s.Tags[subnetNameTag] == key.Name && m.ownerOf(s.Tags) == key.Project &&
			(key.Scope == "-" || s.AvailabilityZone == key.Scope) {
			return s.ID, m.subnetPath(s), nil
		}
	}

	return "", path, subnetNotFound(path)
}

// subnetPath is the relative path of a subnetwork, or its driver id when the
// GCP API did not name it.
func (m *Mock) subnetPath(s *subnetData) string {
	name := s.Tags[subnetNameTag]
	if name == "" {
		return s.ID
	}

	return "projects/" + m.ownerOf(s.Tags) + "/regions/" + s.AvailabilityZone + "/subnetworks/" + name
}

// ownerOf is the project a record's tags name, or the default project.
func (m *Mock) ownerOf(tags map[string]string) string {
	if p := tags[ProjectTag]; p != "" {
		return p
	}

	return m.opts.ProjectID
}

func subnetNotFound(path string) error {
	return cerrors.Newf(cerrors.NotFound, "The resource '%s' was not found", path)
}

// leaseHolder names one resource that leases an IP of s, or "" when none does.
func (s *subnetData) leaseHolder() string {
	holder := ""

	for _, l := range s.Leases {
		if holder == "" || l.Holder < holder {
			holder = l.Holder
		}
	}

	return holder
}

// withUsage returns a copy of a stored address. An internal address reads
// IN_USE with its users while a resource leases its IP: the lease alone says
// who uses it, so the two never disagree.
func (m *Mock) withUsage(ctx context.Context, a *driver.GCPAddress) driver.GCPAddress {
	out := cloneAddress(a)

	obj, err := addressObject(a.Body)
	if err != nil {
		return out
	}

	subnet := internalAddressSubnet(a, obj)
	if subnet == "" {
		return out
	}

	id, _, err := m.subnetByRef(scope.WithProject(ctx, a.Project), subnet)
	if err != nil {
		return out
	}

	s, ok := m.subnets.Get(id)
	if !ok {
		return out
	}

	l := s.Leases[str(obj, fieldAddress)]
	if l.Holder != addressPath(a) || len(l.Users) == 0 {
		return out
	}

	obj[fieldStatus], obj[fieldUsers] = statusInUse, l.Users

	if body, err := json.Marshal(obj); err == nil {
		out.Body = body
	}

	return out
}

// internalAddressSubnet is the subnetwork an INTERNAL regional address takes
// its IP from, or "" for any other address.
func internalAddressSubnet(addr *driver.GCPAddress, obj map[string]any) string {
	if addr.Scope == driver.GCPScopeGlobal || str(obj, "addressType") != addressTypeInternal {
		return ""
	}

	return str(obj, "subnetwork")
}

// addressPath is the relative path of a reserved address, as its lease names it.
func addressPath(addr *driver.GCPAddress) string {
	return "projects/" + addr.Project + "/regions/" + addr.Scope + "/addresses/" + addr.Name
}

// VPC_PEERING ranges (private services access) come from 10.0.0.0/8.
const (
	purposeVPCPeering = "VPC_PEERING"
	peeringRangePool  = "10.0.0.0/8"
	fieldPrefixLength = "prefixLength"
)

// needsPeeringRange reports whether an address body is a VPC_PEERING range
// the caller did not pin to an address.
func needsPeeringRange(obj map[string]any) bool {
	return str(obj, "purpose") == purposeVPCPeering && str(obj, fieldAddress) == ""
}

// pickPeeringRange gives a VPC_PEERING address the first free block of its
// prefixLength, aligned to its size and clear of every subnetwork range and
// every other VPC_PEERING range of project. The caller holds rangeMu until
// the address is stored.
func (m *Mock) pickPeeringRange(project string, obj map[string]any) error {
	prefix, _ := num(obj, fieldPrefixLength)

	ip := ipalloc.FreeBlock(peeringRangePool, int(prefix), m.takenRanges(project))
	if ip == "" {
		return cerrors.New(cerrors.ResourceExhausted, "no free range of the requested size is available")
	}

	obj[fieldAddress] = ip

	return nil
}

// takenRanges returns the subnetwork ranges and the VPC_PEERING ranges of
// project.
func (m *Mock) takenRanges(project string) []*net.IPNet {
	var taken []*net.IPNet

	for _, s := range m.subnets.All() {
		if m.ownerOf(s.Tags) != project {
			continue
		}

		if _, n, err := net.ParseCIDR(s.CIDRBlock); err == nil {
			taken = append(taken, n)
		}
	}

	ranges := m.addresses.Filter(func(_ string, a *driver.GCPAddress) bool {
		return a.Project == project && a.Scope == driver.GCPScopeGlobal
	})

	for _, a := range ranges {
		obj, err := addressObject(a.Body)
		if err != nil || str(obj, "purpose") != purposeVPCPeering {
			continue
		}

		prefix, _ := num(obj, fieldPrefixLength)
		if prefix <= 0 {
			continue
		}

		if _, n, err := net.ParseCIDR(str(obj, fieldAddress) + "/" + strconv.Itoa(int(prefix))); err == nil {
			taken = append(taken, n)
		}
	}

	return taken
}
