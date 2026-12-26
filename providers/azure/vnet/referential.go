package vnet

import (
	"cmp"
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	pddriver "github.com/stackshy/cloudemu/v2/services/privatedns/driver"
)

// LoadBalancers is what a network interface checks its backend pool and
// inbound NAT rule references against.
type LoadBalancers interface {
	GetAzureLoadBalancer(ctx context.Context, rg, name string) (*lbdriver.AzureLoadBalancer, error)
}

// PrivateDNS is where a private endpoint's DNS zone groups keep their records.
type PrivateDNS interface {
	GetPrivateZone(ctx context.Context, rg, name string) (*pddriver.PrivateZone, error)
	CreateOrUpdateRecordSet(ctx context.Context, rg, zone, recordType, name string,
		rs pddriver.RecordSet) (stored *pddriver.RecordSet, created bool, err error)
	DeleteRecordSet(ctx context.Context, rg, zone, recordType, name string) error
}

// VMPower is where effective routes read the power state of the virtual
// machine a network interface is attached to.
type VMPower interface {
	DescribeInstances(ctx context.Context, instanceIDs []string, filters []computedriver.DescribeFilter,
		opts ...computedriver.DescribeInstancesOptions) ([]computedriver.Instance, error)
}

// SetLoadBalancers wires the load balancers in. Without them a network
// interface's load balancer references are stored unchecked.
func (m *Mock) SetLoadBalancers(l LoadBalancers) {
	m.loadBalancers = l
}

// SetPrivateDNS wires the private DNS zones in. Without them a DNS zone group
// is stored but writes no records.
func (m *Mock) SetPrivateDNS(p PrivateDNS) {
	m.privateDNS = p
}

// SetVMPower wires the virtual machines in. Without them every attached
// network interface has effective routes.
func (m *Mock) SetVMPower(v VMPower) {
	m.vmPower = v
}

// Tags the ARM wire handlers store resource names under. They mirror the
// server/azure constants: a provider must not depend on the server layer.
const (
	armVNetNameTag         = "cloudemu:azureNetName"
	armVNetRGTag           = "cloudemu:azureVNetResourceGroup"
	armSubnetNameTag       = "cloudemu:azureSubnet"
	armSubnetRouteTableTag = "cloudemu:azureSubnetRouteTable"
	armRouteTableNameTag   = "cloudemu:azureRouteTableName"
	armRouteTableRGTag     = "cloudemu:azureRouteTableResourceGroup"
	armVMNameTag           = "cloudemu:azureName"
)

// The load balancer children an ipConfiguration can join.
const (
	lbChildPools    = "backendAddressPools"
	lbChildNatRules = "inboundNatRules"
)

// checkLoadBalancerRefs refuses an ipConfiguration that joins a backend pool
// or an inbound NAT rule that does not exist.
func (m *Mock) checkLoadBalancerRefs(ctx context.Context, configs []driver.AzureIPConfig) error {
	if m.loadBalancers == nil {
		return nil
	}

	for i := range configs {
		for _, id := range configs[i].LBBackendPoolIDs {
			if err := m.checkLoadBalancerRef(ctx, lbChildPools, id); err != nil {
				return err
			}
		}

		for _, id := range configs[i].LBInboundNatRuleIDs {
			if err := m.checkLoadBalancerRef(ctx, lbChildNatRules, id); err != nil {
				return err
			}
		}
	}

	return nil
}

func (m *Mock) checkLoadBalancerRef(ctx context.Context, child, id string) error {
	ref, ok := driver.ParseAzureResourceID(id)
	if !ok || !strings.EqualFold(ref.Type, "loadBalancers") || !strings.EqualFold(ref.Child, child) {
		return cerrors.Newf(cerrors.InvalidArgument, "malformed loadBalancer %s id %q", child, id)
	}

	lb, err := m.loadBalancers.GetAzureLoadBalancer(ctx, ref.ResourceGroup, ref.Name)
	if err != nil || !hasLBChild(lb, child, ref.ChildName) {
		return cerrors.NewReasonf(cerrors.InvalidArgument, driver.AzureCodeInvalidResourceReference,
			"Resource %s referenced by resource was not found.", id)
	}

	return nil
}

func hasLBChild(lb *lbdriver.AzureLoadBalancer, child, name string) bool {
	if child == lbChildPools {
		for _, p := range lb.BackendPools {
			if strings.EqualFold(p, name) {
				return true
			}
		}

		return false
	}

	for i := range lb.NatRules {
		if strings.EqualFold(lb.NatRules[i].Name, name) {
			return true
		}
	}

	return false
}

// stoppedVM reports whether vmID names a virtual machine that is not running.
// An id that names no known virtual machine is not stopped: deleting a VM
// detaches its network interfaces, so only a caller that attached the
// interface itself has one.
func (m *Mock) stoppedVM(ctx context.Context, vmID string) bool {
	ref, ok := driver.ParseAzureResourceID(vmID)
	if m.vmPower == nil || !ok {
		return false
	}

	vms, err := m.vmPower.DescribeInstances(ctx, nil, nil)
	if err != nil {
		return false
	}

	for i := range vms {
		if vms[i].State == computedriver.StateTerminated || !strings.EqualFold(vms[i].ResourceGroup, ref.ResourceGroup) ||
			!strings.EqualFold(cmp.Or(vms[i].Tags[armVMNameTag], vms[i].ID), ref.Name) {
			continue
		}

		return cmp.Or(vms[i].PowerState, vms[i].State) != computedriver.StateRunning
	}

	return false
}

// subnetByID resolves a subnet and its virtual network from the subnet's ARM
// id, or from the driver id a library caller holds.
func (m *Mock) subnetByID(id string) (sub *subnetData, vnet *vpcData, ok bool) {
	if s, found := m.subnets.Get(id); found {
		v, vok := m.vpcs.Get(s.VPCID)

		return s, v, vok
	}

	ref, parsed := driver.ParseAzureResourceID(id)
	if !parsed || !strings.EqualFold(ref.Type, "virtualNetworks") || !strings.EqualFold(ref.Child, "subnets") {
		return nil, nil, false
	}

	for _, s := range m.subnets.SortedValues() {
		if s.Tags[armSubnetNameTag] != ref.ChildName {
			continue
		}

		v, vok := m.vpcs.Get(s.VPCID)
		if vok && v.Tags[armVNetNameTag] == ref.Name && strings.EqualFold(v.Tags[armVNetRGTag], ref.ResourceGroup) {
			return s, v, true
		}
	}

	return nil, nil, false
}
