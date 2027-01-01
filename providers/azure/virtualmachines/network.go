package virtualmachines

import (
	"cmp"
	"context"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	networkProvider = "Microsoft.Network"
	nicType         = "networkInterfaces"
)

// NetworkLookup is what the VM lifecycle needs of the networking provider: the
// network interfaces a VM names must exist, and each reports the VM it is
// attached to in properties.virtualMachine. It is nil until SetNetworkLookup.
type NetworkLookup interface {
	GetNetworkInterface(ctx context.Context, resourceGroup, name string) (*netdriver.AzureNIC, error)
	// AttachNetworkInterface associates the NIC (resourceGroup, name) with
	// vmID, the ARM resource id of the owning VM. It must fail when the NIC is
	// already attached to a different VM (a NIC attaches to only one VM at a
	// time) and succeed idempotently when it is already attached to vmID.
	AttachNetworkInterface(ctx context.Context, resourceGroup, name, vmID string) error
	// DetachNetworkInterface clears the NIC's back-reference, but only when it
	// currently points at vmID; detaching a NIC that points elsewhere (or
	// isn't attached) is a no-op.
	DetachNetworkInterface(ctx context.Context, resourceGroup, name, vmID string) error
}

// SetNetworkLookup wires the networking provider in. Without it the network
// interfaces of a VM are neither checked nor attached.
func (m *Mock) SetNetworkLookup(n NetworkLookup) {
	m.network = n
}

// resolveNICs returns the network interfaces cfg names, as references and as
// ARM ids. One that does not exist, or is attached to a VM other than vmID, is
// refused before anything is written. The VM keeps no subnet of its
// own: that follows from its interfaces, which can move. held are the ones the
// VM has: a reference without a subscription to one of them means that one.
func (m *Mock) resolveNICs(
	ctx context.Context, cfg *driver.InstanceConfig, vmID string, held []nicAt,
) (refs []driver.AzureNICRef, ids []string, err error) {
	refs, ids, err = m.namedNICs(ctx, cfg)
	if err != nil || m.network == nil {
		return nil, ids, err
	}

	for i, ref := range refs {
		in := ctx
		if at := slices.IndexFunc(held, func(h nicAt) bool { return h.AzureNICRef == ref }); at >= 0 && len(cfg.NetworkInterfaces) > 0 {
			in = held[at].in(ctx)
		}

		nic, err := m.network.GetNetworkInterface(in, ref.ResourceGroup, ref.Name)
		if err != nil {
			return nil, nil, nicReferenceError(ref, err)
		}

		if nic.VirtualMachineID != "" && nic.VirtualMachineID != vmID {
			return nil, nil, netdriver.AzureNICInUse(netdriver.AzureNICHolder{
				ResourceGroup: ref.ResourceGroup, Name: ref.Name, VMID: nic.VirtualMachineID,
			})
		}

		// A reference has no subscription: the interface it found says which.
		if len(cfg.NetworkInterfaces) > 0 && nic.Subscription != "" {
			ids[i] = nicID(nic.Subscription, ref)
		}
	}

	return refs, ids, nil
}

// namedNICs returns the network interfaces cfg names, before any lookup.
func (m *Mock) namedNICs(ctx context.Context, cfg *driver.InstanceConfig) (refs []driver.AzureNICRef, ids []string, err error) {
	vmSub := scope.SubscriptionOr(ctx, m.opts.AccountID)

	if len(cfg.NetworkInterfaces) > 0 {
		for _, ref := range cfg.NetworkInterfaces {
			refs = append(refs, ref)
			ids = append(ids, nicID(vmSub, ref))
		}

		return refs, ids, nil
	}

	for _, id := range cfg.NetworkInterfaceIDs {
		ref, nicSub, ok := parseNICID(id)
		if !ok {
			return nil, nil, cerrors.NewReasonf(cerrors.InvalidArgument, netdriver.AzureReasonNICNotFound,
				"malformed networkInterface id %q", id)
		}

		// A VM only takes network interfaces of its own subscription.
		if !m.reaches(nicSub, vmSub) {
			return nil, nil, cerrors.NewReasonf(cerrors.InvalidArgument, netdriver.AzureReasonNICNotFound,
				"network interface %q is not in subscription %q of the virtual machine", id, vmSub)
		}

		refs = append(refs, ref)
		ids = append(ids, id)
	}

	return refs, ids, nil
}

// nicID is the ARM id of ref in subscription.
func nicID(subscription string, ref driver.AzureNICRef) string {
	return idgen.AzureID(subscription, ref.ResourceGroup, networkProvider, nicType, ref.Name)
}

// nicAt is a network interface and its subscription in lower case, "" when the
// VM does not know it.
type nicAt struct {
	driver.AzureNICRef

	sub string
}

// in scopes ctx to the subscription of the interface.
func (n nicAt) in(ctx context.Context) context.Context { return scope.WithSubscription(ctx, n.sub) }

// nicsAt returns refs with the subscription each has in ids, the ARM ids of the
// interfaces of a VM with tags.
func (m *Mock) nicsAt(refs []driver.AzureNICRef, ids []string, tags map[string]string) []nicAt {
	subs := make(map[driver.AzureNICRef]string, len(ids))
	vmSub := cmp.Or(tags[subTag], m.opts.AccountID)

	for _, id := range ids {
		if ref, named, ok := parseNICID(id); ok {
			subs[ref] = strings.ToLower(scope.Means(named, vmSub, m.opts.AccountID, m.subscriptionExists))
		}
	}

	out := make([]nicAt, 0, len(refs))
	for _, ref := range refs {
		out = append(out, nicAt{AzureNICRef: ref, sub: subs[ref]})
	}

	return out
}

// heldNICs returns the network interfaces attached to inst.
func (m *Mock) heldNICs(inst *instanceData) []nicAt {
	return m.nicsAt(inst.NICRefs, inst.NetworkInterfaceIDs, inst.Tags)
}

// attachNIC points one network interface at vmID. The interface can disappear
// after resolveNICs, so a missing one is reported the same way here.
func (m *Mock) attachNIC(ctx context.Context, nic nicAt, vmID string) error {
	if err := m.network.AttachNetworkInterface(nic.in(ctx), nic.ResourceGroup, nic.Name, vmID); err != nil {
		return nicReferenceError(nic.AzureNICRef, err)
	}

	return nil
}

// detachNIC takes one network interface off vmID.
func (m *Mock) detachNIC(ctx context.Context, nic nicAt, vmID string) error {
	return m.network.DetachNetworkInterface(nic.in(ctx), nic.ResourceGroup, nic.Name, vmID)
}

// nicReferenceError turns the network service's NotFound into the refusal of
// the VM request that names the interface; any other error stays as it is.
func nicReferenceError(ref driver.AzureNICRef, err error) error {
	if !cerrors.IsNotFound(err) {
		return err
	}

	return cerrors.NewReasonf(cerrors.InvalidArgument, netdriver.AzureReasonNICNotFound,
		"networkProfile references network interface %q which does not exist", ref.Name)
}

// reaches reports whether an id naming subscription named reaches a record of
// subscription have, see scope.Reaches.
func (m *Mock) reaches(named, have string) bool {
	return scope.Reaches(named, have, m.opts.AccountID, m.subscriptionExists)
}

// SetSubscriptions wires the store of the subscriptions that exist, for the
// references between them. Without it only the configured ones exist.
func (m *Mock) SetSubscriptions(exists func(subscription string) bool) { m.subscriptionExists = exists }

// inVMSubscription scopes ctx to the subscription recorded in the tags of a VM,
// so its network interfaces are looked up there also for a caller that names none.
func inVMSubscription(ctx context.Context, tags map[string]string) context.Context {
	if sub := tags[subTag]; sub != "" {
		return scope.WithSubscription(ctx, sub)
	}

	return ctx
}

// nicContext is the scope in which the interfaces of cfg are found, for the VM
// with tags. An id says which interface is meant, so the one of the VM's own
// subscription is taken or none. A reference without a subscription may also
// find one elsewhere.
func (m *Mock) nicContext(ctx context.Context, tags map[string]string, cfg *driver.InstanceConfig) context.Context {
	ctx = inVMSubscription(ctx, tags)
	if len(cfg.NetworkInterfaces) > 0 {
		return ctx
	}

	return scope.WithSubscription(ctx, scope.SubscriptionOr(ctx, m.opts.AccountID))
}

// parseNICID reads the resource group, name and subscription of a network
// interface id.
func parseNICID(id string) (ref driver.AzureNICRef, subscription string, ok bool) {
	// /subscriptions/{s}/resourceGroups/{rg}/providers/Microsoft.Network/networkInterfaces/{name}
	const (
		segments, subAt, groupAt, typeAt, nameAt = 9, 2, 4, 7, 8
	)

	p := strings.Split(strings.TrimSuffix(id, "/"), "/")
	if len(p) != segments || p[groupAt] == "" || !strings.EqualFold(p[typeAt], nicType) || p[nameAt] == "" {
		return driver.AzureNICRef{}, "", false
	}

	return driver.AzureNICRef{ResourceGroup: p[groupAt], Name: p[nameAt]}, p[subAt], true
}
