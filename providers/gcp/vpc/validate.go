package vpc

import (
	"context"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Validator = (*Mock)(nil)

// LeaseHolder is a service whose resources lease subnet IPs.
type LeaseHolder interface {
	// HoldsSubnetIP reports whether the resource with the path holder exists
	// and leases a subnet IP.
	HoldsSubnetIP(holder string) bool
}

// SetLeaseHolders names the services whose resources lease subnet IPs. ValidateRestored
// asks them; without any it checks the reserved addresses only.
func (m *Mock) SetLeaseHolders(holders ...LeaseHolder) { m.leaseHolders = holders }

// ValidateRestored reports the leased subnet IPs whose holder does not exist.
//
//cloudemu:nointercept restore validation
func (m *Mock) ValidateRestored(context.Context) error {
	reserved := map[string]bool{}
	for _, a := range m.addresses.All() {
		reserved[addressPath(a)] = true
	}

	var orphans []string

	for _, s := range m.subnets.All() {
		for ip, l := range s.Leases {
			holders := l.Users
			if !l.Address {
				holders = []string{l.Holder}
			} else if !reserved[l.Holder] {
				orphans = append(orphans, ip+" of "+m.subnetPath(s)+" held by "+l.Holder)
			}

			for _, h := range holders {
				if !m.holderExists(h) {
					orphans = append(orphans, ip+" of "+m.subnetPath(s)+" held by "+h)
				}
			}
		}
	}

	if len(orphans) == 0 {
		return nil
	}

	slices.Sort(orphans)

	return cerrors.Newf(cerrors.FailedPrecondition, "subnet IPs leased to a resource that does not exist: %s", strings.Join(orphans, ", "))
}

func (m *Mock) holderExists(holder string) bool {
	return len(m.leaseHolders) == 0 ||
		slices.ContainsFunc(m.leaseHolders, func(h LeaseHolder) bool { return h.HoldsSubnetIP(holder) })
}
