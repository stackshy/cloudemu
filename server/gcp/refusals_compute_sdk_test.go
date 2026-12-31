package gcp_test

import (
	"context"

	"google.golang.org/api/compute/v1"
	"google.golang.org/api/option"
)

const (
	refusedProject = "demo"
	refusedZone    = "us-central1-a"
	refusedMachine = "zones/us-central1-a/machineTypes/e2-micro"
)

// computeCall is a Compute Engine call on a project that has the instance
// refused-vm with its boot disk, refused-locked, which is protected, and the
// disk refused-disk.
func computeCall(do func(*compute.Service) (any, error)) func(context.Context, option.ClientOption) error {
	refused := sdkCall(compute.NewService, do)

	return func(ctx context.Context, o option.ClientOption) error {
		_ = sdkCall(compute.NewService, func(s *compute.Service) (any, error) {
			_, _ = s.Disks.Insert(refusedProject, refusedZone, &compute.Disk{Name: "refused-disk", SizeGb: 20}).Do()

			vm := newInstance("refused-vm")
			_, _ = s.Instances.Insert(refusedProject, refusedZone, vm).Do()

			vm = newInstance("refused-locked")
			vm.DeletionProtection = true

			return s.Instances.Insert(refusedProject, refusedZone, vm).Do()
		})(ctx, o)

		return refused(ctx, o)
	}
}

func newInstance(name string) *compute.Instance {
	return &compute.Instance{
		Name: name, MachineType: refusedMachine,
		Disks: []*compute.AttachedDisk{{Boot: true, InitializeParams: &compute.AttachedDiskInitializeParams{DiskSizeGb: 10}}},
		NetworkInterfaces: []*compute.NetworkInterface{{
			Network: "global/networks/default", AccessConfigs: []*compute.AccessConfig{{}},
		}},
	}
}

// badDisks sends the disk, image and snapshot requests Compute Engine refuses.
func badDisks() []refusal {
	insert := func(zone string, d *compute.Disk) func(context.Context, option.ClientOption) error {
		return computeCall(func(s *compute.Service) (any, error) { return s.Disks.Insert(refusedProject, zone, d).Do() })
	}
	snapshot := func(snap *compute.Snapshot) func(context.Context, option.ClientOption) error {
		return computeCall(func(s *compute.Service) (any, error) { return s.Snapshots.Insert(refusedProject, snap).Do() })
	}
	image := func(img *compute.Image) func(context.Context, option.ClientOption) error {
		return computeCall(func(s *compute.Service) (any, error) { return s.Images.Insert(refusedProject, img).Do() })
	}

	return []refusal{
		{"compute disk without a name", insert(refusedZone, &compute.Disk{})},
		{"compute disk name", insert(refusedZone, &compute.Disk{Name: "Bad_Name"})},
		{"compute disk that exists", insert(refusedZone, &compute.Disk{Name: "refused-disk"})},
		{"compute disk in an unknown zone", insert("mars-1a", &compute.Disk{Name: "d"})},
		{"compute disk type", insert(refusedZone, &compute.Disk{Name: "d", Type: "zones/us-central1-a/diskTypes/none"})},
		{"compute disk of a missing image", insert(refusedZone, &compute.Disk{Name: "d", SourceImage: "global/images/none"})},
		{"compute disk of a missing family", insert(refusedZone, &compute.Disk{Name: "d", SourceImage: "global/images/family/none"})},
		{"compute disk of a missing snapshot", insert(refusedZone, &compute.Disk{Name: "d", SourceSnapshot: "global/snapshots/none"})},
		{"compute disk smaller than its image", insert(refusedZone, &compute.Disk{
			Name: "d", SizeGb: 1, SourceImage: "projects/debian-cloud/global/images/family/debian-12",
		})},
		{"compute missing disk", computeCall(func(s *compute.Service) (any, error) {
			return s.Disks.Get(refusedProject, refusedZone, "none").Do()
		})},
		{"compute smaller disk", computeCall(func(s *compute.Service) (any, error) {
			return s.Disks.Resize(refusedProject, refusedZone, "refused-disk", &compute.DisksResizeRequest{SizeGb: 5}).Do()
		})},
		{"compute snapshot of a disk without a name", computeCall(func(s *compute.Service) (any, error) {
			return s.Disks.CreateSnapshot(refusedProject, refusedZone, "refused-disk", &compute.Snapshot{}).Do()
		})},
		{"compute snapshot of a missing disk by path", computeCall(func(s *compute.Service) (any, error) {
			return s.Disks.CreateSnapshot(refusedProject, refusedZone, "none", &compute.Snapshot{Name: "s"}).Do()
		})},
		{"compute snapshot without a name", snapshot(&compute.Snapshot{SourceDisk: "zones/us-central1-a/disks/refused-disk"})},
		{"compute snapshot without a disk", snapshot(&compute.Snapshot{Name: "s"})},
		{"compute snapshot of a missing disk", snapshot(&compute.Snapshot{Name: "s", SourceDisk: "zones/us-central1-a/disks/none"})},
		{"compute missing snapshot", computeCall(func(s *compute.Service) (any, error) {
			return s.Snapshots.Get(refusedProject, "none").Do()
		})},
		{"compute image without a name", image(&compute.Image{SourceDisk: "zones/us-central1-a/disks/refused-disk"})},
		{"compute image without a source", image(&compute.Image{Name: "i"})},
		{"compute image of a missing disk", image(&compute.Image{Name: "i", SourceDisk: "zones/us-central1-a/disks/none"})},
		{"compute missing image", computeCall(func(s *compute.Service) (any, error) {
			return s.Images.Get(refusedProject, "none").Do()
		})},
	}
}

// badInstances sends the instances.insert requests Compute Engine refuses.
func badInstances() []refusal {
	insert := func(zone, name string, edit func(*compute.Instance)) func(context.Context, option.ClientOption) error {
		return computeCall(func(s *compute.Service) (any, error) {
			vm := newInstance(name)
			edit(vm)

			return s.Instances.Insert(refusedProject, zone, vm).Do()
		})
	}
	scheduled := func(sched *compute.Scheduling) func(context.Context, option.ClientOption) error {
		return insert(refusedZone, "vm", func(vm *compute.Instance) { vm.Scheduling = sched })
	}
	unchanged := func(*compute.Instance) {}
	yes := true

	return []refusal{
		{"compute instance without a name", insert(refusedZone, "", unchanged)},
		{"compute instance that exists", insert(refusedZone, "refused-vm", unchanged)},
		{"compute instance in an unknown zone", insert("mars-1a", "vm", unchanged)},
		{"compute instance without a machine type", insert(refusedZone, "vm", func(vm *compute.Instance) { vm.MachineType = "" })},
		{"compute instance machine type", insert(refusedZone, "vm", func(vm *compute.Instance) { vm.MachineType = "none" })},
		{"compute instance hostname", insert(refusedZone, "vm", func(vm *compute.Instance) { vm.Hostname = "short" })},
		{"compute instance disk type", insert(refusedZone, "vm", func(vm *compute.Instance) {
			vm.Disks[0].InitializeParams.DiskType = "none"
		})},
		{"compute instance disk name", insert(refusedZone, "vm", func(vm *compute.Instance) {
			vm.Disks[0].InitializeParams.DiskName = "Bad_Name"
		})},
		{"compute instance with a missing disk", insert(refusedZone, "vm", func(vm *compute.Instance) {
			vm.Disks = []*compute.AttachedDisk{{Boot: true, Source: "zones/us-central1-a/disks/none"}}
		})},
		{"compute instance with an attached disk", insert(refusedZone, "vm", func(vm *compute.Instance) {
			vm.Disks = []*compute.AttachedDisk{{Boot: true, Source: "zones/us-central1-a/disks/refused-vm"}}
		})},
		{"compute provisioning model", scheduled(&compute.Scheduling{ProvisioningModel: "NONE"})},
		{"compute host maintenance", scheduled(&compute.Scheduling{OnHostMaintenance: "NONE"})},
		{"compute termination action", scheduled(&compute.Scheduling{InstanceTerminationAction: "NONE"})},
		{"compute termination action of a standard instance", scheduled(&compute.Scheduling{InstanceTerminationAction: "STOP"})},
		{"compute spot instance that restarts", scheduled(&compute.Scheduling{ProvisioningModel: "SPOT", AutomaticRestart: &yes})},
		{"compute spot instance that migrates", scheduled(&compute.Scheduling{ProvisioningModel: "SPOT", OnHostMaintenance: "MIGRATE"})},
	}
}

// badInstanceChanges sends the changes of an instance Compute Engine refuses.
func badInstanceChanges() []refusal {
	const vm = "refused-vm"

	return []refusal{
		{"compute missing instance", computeCall(func(s *compute.Service) (any, error) {
			return s.Instances.Get(refusedProject, refusedZone, "none").Do()
		})},
		{"compute delete of a protected instance", computeCall(func(s *compute.Service) (any, error) {
			return s.Instances.Delete(refusedProject, refusedZone, "refused-locked").Do()
		})},
		{"compute machine type of a running instance", computeCall(func(s *compute.Service) (any, error) {
			return s.Instances.SetMachineType(refusedProject, refusedZone, vm,
				&compute.InstancesSetMachineTypeRequest{MachineType: refusedMachine}).Do()
		})},
		{"compute scheduling of a running instance", computeCall(func(s *compute.Service) (any, error) {
			return s.Instances.SetScheduling(refusedProject, refusedZone, vm, &compute.Scheduling{ProvisioningModel: "SPOT"}).Do()
		})},
		{"compute scheduling value", computeCall(func(s *compute.Service) (any, error) {
			return s.Instances.SetScheduling(refusedProject, refusedZone, vm, &compute.Scheduling{OnHostMaintenance: "NONE"}).Do()
		})},
		{"compute shielded config of a running instance", computeCall(func(s *compute.Service) (any, error) {
			return s.Instances.UpdateShieldedInstanceConfig(refusedProject, refusedZone, vm,
				&compute.ShieldedInstanceConfig{EnableSecureBoot: true}).Do()
		})},
		{"compute detach without a device", computeCall(func(s *compute.Service) (any, error) {
			return s.Instances.DetachDisk(refusedProject, refusedZone, vm, "").Do()
		})},
		{"compute detach of another device", computeCall(func(s *compute.Service) (any, error) {
			return s.Instances.DetachDisk(refusedProject, refusedZone, vm, "none").Do()
		})},
		{"compute auto-delete without a device", computeCall(func(s *compute.Service) (any, error) {
			return s.Instances.SetDiskAutoDelete(refusedProject, refusedZone, vm, true, "").Do()
		})},
		{"compute auto-delete of another device", computeCall(func(s *compute.Service) (any, error) {
			return s.Instances.SetDiskAutoDelete(refusedProject, refusedZone, vm, true, "none").Do()
		})},
		{"compute delete of an unnamed access config", computeCall(func(s *compute.Service) (any, error) {
			return s.Instances.DeleteAccessConfig(refusedProject, refusedZone, vm, "", "nic0").Do()
		})},
		{"compute delete of another access config", computeCall(func(s *compute.Service) (any, error) {
			return s.Instances.DeleteAccessConfig(refusedProject, refusedZone, vm, "none", "nic0").Do()
		})},
		{"compute update of another access config", computeCall(func(s *compute.Service) (any, error) {
			return s.Instances.UpdateAccessConfig(refusedProject, refusedZone, vm, "nic0", &compute.AccessConfig{Name: "none"}).Do()
		})},
		{"compute access config of another interface", computeCall(func(s *compute.Service) (any, error) {
			return s.Instances.UpdateAccessConfig(refusedProject, refusedZone, vm, "nic7", &compute.AccessConfig{}).Do()
		})},
		{"compute rename with another current name", computeCall(func(s *compute.Service) (any, error) {
			return s.Instances.SetName(refusedProject, refusedZone, vm, &compute.InstancesSetNameRequest{Name: "new", CurrentName: "none"}).Do()
		})},
		{"compute rename to a name in use", computeCall(func(s *compute.Service) (any, error) {
			return s.Instances.SetName(refusedProject, refusedZone, vm,
				&compute.InstancesSetNameRequest{Name: "refused-locked", CurrentName: vm}).Do()
		})},
		{"compute resume of a running instance", computeCall(func(s *compute.Service) (any, error) {
			return s.Instances.Resume(refusedProject, refusedZone, vm).Do()
		})},
	}
}

// badGroups sends the template and group requests Compute Engine refuses.
func badGroups() []refusal {
	group := func(g *compute.InstanceGroupManager) func(context.Context, option.ClientOption) error {
		return computeCall(func(s *compute.Service) (any, error) {
			return s.InstanceGroupManagers.Insert(refusedProject, refusedZone, g).Do()
		})
	}

	return []refusal{
		{"compute template without a name", computeCall(func(s *compute.Service) (any, error) {
			return s.InstanceTemplates.Insert(refusedProject, &compute.InstanceTemplate{Properties: &compute.InstanceProperties{}}).Do()
		})},
		{"compute template without properties", computeCall(func(s *compute.Service) (any, error) {
			return s.InstanceTemplates.Insert(refusedProject, &compute.InstanceTemplate{Name: "t"}).Do()
		})},
		{"compute missing template", computeCall(func(s *compute.Service) (any, error) {
			return s.InstanceTemplates.Get(refusedProject, "none").Do()
		})},
		{"compute group without a name", group(&compute.InstanceGroupManager{InstanceTemplate: "global/instanceTemplates/none"})},
		{"compute group without a template", group(&compute.InstanceGroupManager{Name: "g"})},
		{"compute group of a missing template", group(&compute.InstanceGroupManager{
			Name: "g", InstanceTemplate: "global/instanceTemplates/none",
		})},
	}
}
