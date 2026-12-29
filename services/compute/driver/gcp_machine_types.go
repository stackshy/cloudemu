package driver

import cerrors "github.com/stackshy/cloudemu/v2/errors"

// GCPMachineType is one entry of the machine type catalog.
type GCPMachineType struct {
	Name        string
	GuestCPUs   int64
	MemoryMb    int64
	Description string
}

// GCPMachineTypes is the representative machine type set machineTypes.list
// reports. Memory follows GCP's published specs. KnownGCPMachineType accepts
// more names than the catalog has.
func GCPMachineTypes() []GCPMachineType {
	return []GCPMachineType{
		{"e2-micro", 2, 1024, "Efficient Instance, 2 vCPUs (shared), 1 GB RAM"},
		{"e2-small", 2, 2048, "Efficient Instance, 2 vCPUs (shared), 2 GB RAM"},
		{"e2-medium", 2, 4096, "Efficient Instance, 2 vCPUs (shared), 4 GB RAM"},
		{"e2-standard-2", 2, 8192, "Efficient Instance, 2 vCPUs, 8 GB RAM"},
		{"e2-standard-4", 4, 16384, "Efficient Instance, 4 vCPUs, 16 GB RAM"},
		{"n1-standard-1", 1, 3840, "1 vCPU, 3.75 GB RAM"},
		{"n1-standard-2", 2, 7680, "2 vCPUs, 7.5 GB RAM"},
		{"n1-standard-4", 4, 15360, "4 vCPUs, 15 GB RAM"},
		{"n2-standard-2", 2, 8192, "2 vCPUs, 8 GB RAM"},
		{"n2-standard-4", 4, 16384, "4 vCPUs, 16 GB RAM"},
		{"f1-micro", 1, 614, "1 vCPU (shared), 0.6 GB RAM"},
		{"g1-small", 1, 1740, "1 vCPU (shared), 1.7 GB RAM"},
	}
}

// FindGCPMachineType returns the catalog entry named name, or NotFound.
func FindGCPMachineType(name string) (GCPMachineType, error) {
	for _, t := range GCPMachineTypes() {
		if t.Name == name {
			return t, nil
		}
	}

	return GCPMachineType{}, cerrors.New(cerrors.NotFound, "unknown machine type: "+name)
}
