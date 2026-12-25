package vpc

import (
	"context"
	"encoding/json"
	"net"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/ipalloc"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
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
)

// subnetLease is one IP of a subnetwork and the resource holding it.
type subnetLease struct {
	Holder string `json:"holder"`
	// Address is the store key of the reserved address that holds the IP. Its
	// one user, when set, is the resource using the address.
	Address string `json:"address,omitempty"`
	User    string `json:"user,omitempty"`
}

// ReserveSubnetIP leases want, or the first free host address, in subnet to
// holder. Reserving the IP of a reserved address makes holder its user.
func (m *Mock) ReserveSubnetIP(ctx context.Context, subnet, want, holder string) (string, error) {
	return m.reserve(ctx, subnet, want, holder, "")
}

// ReleaseSubnetIP drops holder's lease on ip. A reserved address holder used
// goes back to RESERVED with no users.
func (m *Mock) ReleaseSubnetIP(ctx context.Context, subnet, ip, holder string) {
	_ = m.release(ctx, subnet, ip, holder)
}

// release drops holder's lease on ip. A reserved address that another
// resource still uses keeps its lease: release then fails with
// FailedPrecondition naming the user.
func (m *Mock) release(ctx context.Context, subnet, ip, holder string) error {
	// A lease in a missing subnetwork is already gone.
	id, _, lookupErr := m.subnetByRef(ctx, subnet)
	if lookupErr != nil || ip == "" {
		return nil
	}

	var (
		freed string
		err   error
	)

	m.subnets.Update(id, func(s *subnetData) *subnetData {
		l, ok := s.Leases[ip]

		switch {
		case !ok:
			return s
		case l.User == holder:
			freed = l.Address
			l.User = ""
		case l.Holder == holder && l.User != "":
			err = cerrors.Newf(cerrors.FailedPrecondition,
				"The address resource '%s' is already being used by '%s'", holder, l.User)

			return s
		case l.Holder != holder:
			return s
		}

		next := *s
		next.Leases = cloneLeases(s.Leases)

		if l.Holder == holder {
			delete(next.Leases, ip)
		} else {
			next.Leases[ip] = l
		}

		return &next
	})

	if freed != "" {
		m.setAddressUser(freed, "")
	}

	return err
}

// leasePick is the change a reservation makes to a subnetwork's leases.
type leasePick struct {
	ip string
	// address is the key of the reserved address whose IP the holder uses.
	address string
	// held is true when the holder already holds the IP.
	held bool
}

// reserve leases an IP of subnet to holder. addrKey is set when holder is a
// reserved address, so another resource can later use its IP.
func (m *Mock) reserve(ctx context.Context, subnet, want, holder, addrKey string) (string, error) {
	id, path, err := m.subnetByRef(ctx, subnet)
	if err != nil {
		return "", err
	}

	var pick leasePick

	found := m.subnets.Update(id, func(s *subnetData) *subnetData {
		pick, err = pickLease(s, path, want, holder, addrKey != "")
		if err != nil || pick.held {
			return s
		}

		next := *s
		next.Leases = cloneLeases(s.Leases)

		if pick.address != "" {
			l := next.Leases[pick.ip]
			l.User = holder
			next.Leases[pick.ip] = l
		} else {
			next.Leases[pick.ip] = subnetLease{Holder: holder, Address: addrKey}
		}

		return &next
	})
	if !found {
		return "", subnetNotFound(path)
	}

	if err != nil {
		return "", err
	}

	if pick.address != "" {
		m.setAddressUser(pick.address, holder)
	}

	return pick.ip, nil
}

// pickLease decides the IP of a new lease: want, or the first free host
// address. A holder other than an address may take the IP of a reserved
// address nobody uses yet.
func pickLease(s *subnetData, path, want, holder string, isAddress bool) (leasePick, error) {
	if want == "" {
		return firstFreeLease(s, path)
	}

	if !ipalloc.GCP.Usable(s.CIDRBlock, want) {
		return leasePick{}, cerrors.Newf(cerrors.InvalidArgument,
			"Requested internal IP address '%s' is outside the subnetwork '%s' range %s", want, path, s.CIDRBlock)
	}

	l, taken := s.Leases[want]

	switch {
	case !taken:
		return leasePick{ip: want}, nil
	case l.Holder == holder || l.User == holder:
		return leasePick{ip: want, held: true}, nil
	case !isAddress && l.Address != "" && l.User == "":
		return leasePick{ip: want, address: l.Address}, nil
	}

	return leasePick{}, cerrors.Newf(cerrors.InvalidArgument, "IP address '%s' is already being used by another resource", want)
}

// firstFreeLease picks the lowest host address of s no lease holds.
func firstFreeLease(s *subnetData, path string) (leasePick, error) {
	taken := make(map[string]bool, len(s.Leases))
	for k := range s.Leases {
		taken[k] = true
	}

	ip := ipalloc.GCP.FirstFree(s.CIDRBlock, taken)
	if ip == "" {
		return leasePick{}, cerrors.Newf(cerrors.ResourceExhausted, "The subnetwork resource '%s' has no free IP addresses", path)
	}

	return leasePick{ip: ip}, nil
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

// subnetInUse is the error for deleting a subnetwork that still holds a lease.
func (m *Mock) subnetInUse(s *subnetData) error {
	holder := ""

	for _, l := range s.Leases {
		if holder == "" || l.Holder < holder {
			holder = l.Holder
		}
	}

	return cerrors.Newf(cerrors.FailedPrecondition,
		"The subnetwork resource '%s' is already being used by '%s'", m.subnetPath(s), holder)
}

func cloneLeases(in map[string]subnetLease) map[string]subnetLease {
	out := make(map[string]subnetLease, len(in)+1)
	for k, v := range in {
		out[k] = v
	}

	return out
}

// setAddressUser records the resource using a reserved address: status IN_USE
// with user in users, or, for an empty user, RESERVED with no users.
func (m *Mock) setAddressUser(key, user string) {
	m.addresses.Update(key, func(a *driver.GCPAddress) *driver.GCPAddress {
		obj, err := addressObject(a.Body)
		if err != nil {
			return a
		}

		if user == "" {
			obj[fieldStatus] = statusReserved
			delete(obj, fieldUsers)
		} else {
			obj[fieldStatus] = statusInUse
			obj[fieldUsers] = []string{user}
		}

		body, err := json.Marshal(obj)
		if err != nil {
			return a
		}

		next := *a
		next.Body = body

		return &next
	})
}

// internalAddressSubnet is the subnetwork an INTERNAL regional address takes
// its IP from, or "" for any other address.
func internalAddressSubnet(addr *driver.GCPAddress, obj map[string]any) string {
	if addr.Scope == driver.GCPScopeGlobal || str(obj, "addressType") != addressTypeInternal {
		return ""
	}

	return str(obj, "subnetwork")
}

// addressHolder is the relative path of a reserved address, the holder of its lease.
func addressHolder(addr *driver.GCPAddress) string {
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
