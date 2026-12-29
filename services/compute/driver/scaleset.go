package driver

import "context"

// ScaleSets is an optional capability: Azure Virtual Machine Scale Sets and
// their instances. providers/azure/virtualmachines implements it. A missing
// scale set or instance is NotFound.
type ScaleSets interface {
	// CreateScaleSet stores a scale set, defaulting the fields Azure fills in.
	CreateScaleSet(ctx context.Context, s ScaleSet) (*ScaleSet, error)
	// ListScaleSets returns every scale set.
	ListScaleSets(ctx context.Context) ([]ScaleSet, error)
	// GetScaleSet returns one scale set. A scale set without a recorded
	// subscription or resource group matches any.
	GetScaleSet(ctx context.Context, subscription, resourceGroup, name string) (*ScaleSet, error)
	// UpdateScaleSet changes only the fields the patch sets.
	UpdateScaleSet(ctx context.Context, subscription, resourceGroup, name string, patch ScaleSetPatch) (*ScaleSet, error)
	// DeleteScaleSet deletes a scale set and its instances.
	DeleteScaleSet(ctx context.Context, subscription, resourceGroup, name string) error
	// PowerScaleSet runs a power action on the named instances, or on all when none is named.
	PowerScaleSet(ctx context.Context, subscription, resourceGroup, vmssName, action string, instanceIDs []string) error
	// ListScaleSetVMs returns the instances of a scale set.
	ListScaleSetVMs(ctx context.Context, subscription, resourceGroup, vmssName string) ([]ScaleSetVM, error)
	// GetScaleSetVM returns one instance.
	GetScaleSetVM(ctx context.Context, subscription, resourceGroup, vmssName, instanceID string) (*ScaleSetVM, error)
	// DeleteScaleSetVM removes one instance and lowers the capacity by one.
	DeleteScaleSetVM(ctx context.Context, subscription, resourceGroup, vmssName, instanceID string) error
	// PowerScaleSetVM runs a power action on one instance.
	PowerScaleSetVM(ctx context.Context, subscription, resourceGroup, vmssName, instanceID, action string) error
	// LatestScaleSetUpgrade returns NotFound with AzureReasonNotFound: no rolling
	// upgrade ever runs here. A missing scale set is a plain NotFound.
	LatestScaleSetUpgrade(ctx context.Context, subscription, resourceGroup, name string) error
}

// ScaleSet is an Azure Virtual Machine Scale Set (VMSS). Only the fields a
// discoverer prices on are modeled: the SKU (VM size / tier / instance count)
// and the per-VM profile (Spot priority, hybrid-benefit license, OS type).
type ScaleSet struct {
	Name string
	ID   string
	// Subscription is the subscription the scale set was created in. Empty for
	// one created through the portable API.
	Subscription string
	Location     string
	SKUName      string
	SKUTier      string
	Capacity     int
	// CapacityZero must be set true when Capacity==0 is an explicit
	// scale-in-to-zero request rather than an omitted field. Without it,
	// CreateScaleSet cannot tell "capacity not specified" (default to 1)
	// apart from "capacity explicitly 0" (honor it): real Azure
	// tooling sends the latter via a nullable capacity field.
	CapacityZero bool
	Priority     string // Spot / Regular
	LicenseType  string
	OSType       string // Linux / Windows
	Tags         map[string]string
	// ResourceGroup is the ARM resource group the scale set belongs to, so a
	// resource-group cascade delete can find and tear down its scale sets.
	ResourceGroup string
	// Instances are the per-instance VMs materialized from Capacity. Each holds
	// its ordinal instanceId and mutable power/provisioning state so a VMSS VM
	// can be enumerated, addressed, powered off, and deleted individually
	// (Microsoft.Compute/virtualMachineScaleSets/{vmss}/virtualMachines).
	Instances []ScaleSetVM
}

// ScaleSetVM is one materialized virtual machine of a scale set. instanceId is
// the string ordinal ("0", "1", …) Azure addresses the VM by; the name Azure
// renders is "{vmss}_{instanceId}", built by the wire layer.
type ScaleSetVM struct {
	InstanceID        string
	ProvisioningState string
	PowerState        string // running / stopped / deallocated
}

// ScaleSetPatch carries the mutable fields a whole-VMSS PATCH (ARM
// VirtualMachineScaleSets Update) can change. A zero-valued field leaves the
// stored value untouched; a non-nil Tags map replaces the tag set wholesale
// (an empty map wipes it), matching ARM resource-level PATCH semantics; a
// non-nil Capacity rescales the set, reconciling its materialized instances.
type ScaleSetPatch struct {
	Tags        map[string]string
	SKUName     string
	SKUTier     string
	Capacity    *int64
	Priority    string
	LicenseType string
}
