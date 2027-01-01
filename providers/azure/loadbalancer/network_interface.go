package loadbalancer

import (
	"cmp"
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// The load balancer children a NIC ipConfiguration can join.
const (
	childPools    = "backendAddressPools"
	childNatRules = "inboundNatRules"
)

// NetworkInterfaces lists the NICs whose ipConfigurations join backend pools
// and inbound NAT rules. The NIC holds the reference, so the load balancer
// reads its members from here.
type NetworkInterfaces interface {
	ListNetworkInterfaces(ctx context.Context, resourceGroup string) ([]netdriver.AzureNIC, error)
}

// SetNetworkInterfaces wires the network interfaces in. Without them pools
// have no members and no NIC holds a load balancer.
func (m *Mock) SetNetworkInterfaces(n NetworkInterfaces) {
	m.nics = n
}

// SetSubscriptions wires the store of the subscriptions that exist, for the
// references between them. Without it only the configured ones exist.
func (m *Mock) SetSubscriptions(exists func(subscription string) bool) { m.subscriptionExists = exists }

// attachment is one reference from a NIC ipConfiguration to a load balancer
// child.
type attachment struct {
	child  netdriver.AzureResourceID
	member driver.AzureLBPoolMember
}

// attachments returns every reference a stored NIC holds to a load balancer
// child, in NIC order.
func (m *Mock) attachments(ctx context.Context) []attachment {
	if m.nics == nil {
		return nil
	}

	// A NIC can refer to a load balancer of another subscription.
	nics, err := m.nics.ListNetworkInterfaces(scope.AllSubscriptions(ctx), "")
	if err != nil {
		return nil
	}

	var out []attachment

	for i := range nics {
		sub := cmp.Or(nics[i].Subscription, m.opts.AccountID)

		for j := range nics[i].IPConfigs {
			cfg := &nics[i].IPConfigs[j]
			member := driver.AzureLBPoolMember{
				Subscription: sub, ResourceGroup: nics[i].ResourceGroup,
				NetworkInterface: nics[i].Name, IPConfiguration: cfg.Name,
			}

			for _, refs := range [][]string{cfg.LBBackendPoolIDs, cfg.LBInboundNatRuleIDs} {
				for _, id := range refs {
					if child, ok := netdriver.ParseAzureResourceID(id); ok {
						child.Subscription = scope.Means(child.Subscription, sub, m.opts.AccountID, m.subscriptionExists)
						out = append(out, attachment{child: child, member: member})
					}
				}
			}
		}
	}

	return out
}

// on reports whether a references a child of the load balancer sub/rg/name.
func (a *attachment) on(sub, rg, name string) bool {
	return strings.EqualFold(a.child.Subscription, sub) && strings.EqualFold(a.child.ResourceGroup, rg) &&
		strings.EqualFold(a.child.Name, name)
}

// withMembers fills in the members of lb's backend pools from refs.
func withMembers(lb *driver.AzureLoadBalancer, refs []attachment) {
	lb.PoolMembers = nil

	for i := range refs {
		if !refs[i].on(lb.Subscription, lb.ResourceGroup, lb.Name) || !strings.EqualFold(refs[i].child.Child, childPools) {
			continue
		}

		idx := indexOfString(lb.BackendPools, refs[i].child.ChildName)
		if idx == -1 {
			continue
		}

		if lb.PoolMembers == nil {
			lb.PoolMembers = map[string][]driver.AzureLBPoolMember{}
		}

		pool := lb.BackendPools[idx]
		lb.PoolMembers[pool] = append(lb.PoolMembers[pool], refs[i].member)
	}
}

// checkNotInUse refuses to delete a load balancer a NIC still references.
func (m *Mock) checkNotInUse(ctx context.Context, sub, rg, name string) error {
	refs := m.attachments(ctx)

	for i := range refs {
		if !refs[i].on(sub, rg, name) {
			continue
		}

		through := "a backend address pool"
		if strings.EqualFold(refs[i].child.Child, childNatRules) {
			through = "an inbound NAT rule"
		}

		return cerrors.NewReasonf(cerrors.FailedPrecondition, driver.AzureCodeLoadBalancerInUse,
			"Load balancer %s is in use by network interface %s through %s. "+
				"Remove the association before deleting the load balancer.", name, refs[i].member.NetworkInterface, through)
	}

	return nil
}
