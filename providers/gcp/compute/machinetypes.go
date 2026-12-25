package compute

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
)

const (
	mbPerGB = 1024

	// sharedCoreVCPUs is how many vCPUs a shared-core type exposes to the guest.
	sharedCoreVCPUs = 2

	decimalBase  = 10
	int64BitSize = 64
)

// MachineType is a predefined or custom Compute Engine machine type. MemoryMb is
// 0 when Google does not publish the memory of the type.
type MachineType struct {
	Name        string
	Description string
	GuestCPUs   int64
	MemoryMb    int64
}

// machineShape is one row of Google's machine type tables. Those tables say GB
// for units of 1024 MB. A memoryGB of 0 means Google does not publish it.
type machineShape struct {
	vCPUs    int64
	memoryGB float64
}

// machineFamily is the machine types that share a name pattern, in which "*"
// stands for the vCPU count.
type machineFamily struct {
	pattern string
	shapes  []machineShape
}

// machineFamilies is copied from the tables of the pages named in each group. It
// lists every size because memory does not grow by a constant ratio per vCPU.
var machineFamilies = []machineFamily{ //nolint:gochecknoglobals // static lookup table
	// General-purpose series: cloud.google.com/compute/docs/general-purpose-machines.
	{"c4d-standard-*", []machineShape{
		{2, 7}, {4, 15}, {8, 31}, {16, 62}, {32, 124}, {48, 186}, {64, 248}, {96, 372}, {192, 744}, {384, 1488},
	}},
	{"c4d-standard-*-metal", []machineShape{{384, 1536}}},
	{"c4d-highcpu-*", []machineShape{
		{2, 3}, {4, 7}, {8, 15}, {16, 30}, {32, 60}, {48, 90}, {64, 120}, {96, 180}, {192, 360}, {384, 720},
	}},
	{"c4d-highcpu-*-metal", []machineShape{{384, 768}}},
	{"c4d-highmem-*", []machineShape{
		{2, 15}, {4, 31}, {8, 63}, {16, 126}, {32, 252}, {48, 378}, {64, 504}, {96, 756}, {192, 1512}, {384, 3024},
	}},
	{"c4d-highmem-*-metal", []machineShape{{384, 3072}}},
	{"c4d-standard-*-lssd", []machineShape{
		{8, 31}, {16, 62}, {32, 124}, {48, 186}, {64, 248}, {96, 372}, {192, 744}, {384, 1488},
	}},
	{"c4d-standard-*-lssd-metal", []machineShape{{384, 1536}}},
	{"c4d-highmem-*-lssd", []machineShape{
		{8, 63}, {16, 126}, {32, 252}, {48, 378}, {64, 504}, {96, 756}, {192, 1512}, {384, 3024},
	}},
	{"c4d-highmem-*-lssd-metal", []machineShape{{384, 3072}}},
	{"c4a-standard-*", []machineShape{{1, 4}, {2, 8}, {4, 16}, {8, 32}, {16, 64}, {32, 128}, {48, 192}, {64, 256}, {72, 288}}},
	{"c4a-highcpu-*", []machineShape{{1, 2}, {2, 4}, {4, 8}, {8, 16}, {16, 32}, {32, 64}, {48, 96}, {64, 128}, {72, 144}}},
	{"c4a-highmem-*", []machineShape{{1, 8}, {2, 16}, {4, 32}, {8, 64}, {16, 128}, {32, 256}, {48, 384}, {64, 512}, {72, 576}}},
	{"c4a-highmem-*-metal", []machineShape{{96, 768}}},
	{"c4a-standard-*-lssd", []machineShape{{4, 16}, {8, 32}, {16, 64}, {32, 128}, {48, 192}, {64, 256}, {72, 288}}},
	{"c4a-highmem-*-lssd", []machineShape{{4, 32}, {8, 64}, {16, 128}, {32, 256}, {48, 384}, {64, 512}, {72, 576}}},
	{"c4-standard-*", []machineShape{
		{2, 7}, {4, 15}, {8, 30}, {16, 60}, {24, 90}, {32, 120}, {48, 180}, {96, 360}, {144, 540}, {192, 720},
		{288, 1080},
	}},
	{"c4-standard-*-metal", []machineShape{{288, 1080}}},
	{"c4-highcpu-*", []machineShape{
		{2, 4}, {4, 8}, {8, 16}, {16, 32}, {24, 48}, {32, 64}, {48, 96}, {96, 192}, {144, 288}, {192, 384}, {288, 576},
	}},
	{"c4-highmem-*", []machineShape{
		{2, 15}, {4, 31}, {8, 62}, {16, 124}, {24, 186}, {32, 248}, {48, 372}, {96, 744}, {144, 1116}, {192, 1488},
		{288, 2232},
	}},
	{"c4-highmem-*-metal", []machineShape{{288, 2232}}},
	{"c4-standard-*-lssd", []machineShape{
		{4, 15}, {8, 30}, {16, 60}, {24, 90}, {32, 120}, {48, 180}, {96, 360}, {144, 540}, {192, 720}, {288, 1080},
	}},
	{"c4-standard-*-lssd-metal", []machineShape{{288, 1080}}},
	{"c4-highmem-*-lssd", []machineShape{
		{4, 31}, {8, 62}, {16, 124}, {24, 186}, {32, 248}, {48, 372}, {96, 744}, {144, 1116}, {192, 1488}, {288, 2232},
	}},
	{"c4-highmem-*-lssd-metal", []machineShape{{288, 2232}}},
	{"n4d-standard-*", []machineShape{
		{2, 8}, {4, 16}, {8, 32}, {16, 64}, {32, 128}, {48, 192}, {64, 256}, {80, 320}, {96, 384},
	}},
	{"n4d-highcpu-*", []machineShape{{2, 4}, {4, 8}, {8, 16}, {16, 32}, {32, 64}, {48, 96}, {64, 128}, {80, 160}, {96, 192}}},
	{"n4d-highmem-*", []machineShape{
		{2, 16}, {4, 32}, {8, 64}, {16, 128}, {32, 256}, {48, 384}, {64, 512}, {80, 640}, {96, 768},
	}},
	{"n4a-standard-*", []machineShape{{1, 4}, {2, 8}, {4, 16}, {8, 32}, {16, 64}, {32, 128}, {48, 192}, {64, 256}}},
	{"n4a-highcpu-*", []machineShape{{1, 2}, {2, 4}, {4, 8}, {8, 16}, {16, 32}, {32, 64}, {48, 96}, {64, 128}}},
	{"n4a-highmem-*", []machineShape{{1, 8}, {2, 16}, {4, 32}, {8, 64}, {16, 128}, {32, 256}, {48, 384}, {64, 512}}},
	{"n4-standard-*", []machineShape{{2, 8}, {4, 16}, {8, 32}, {16, 64}, {32, 128}, {48, 192}, {64, 256}, {80, 320}}},
	{"n4-highcpu-*", []machineShape{{2, 4}, {4, 8}, {8, 16}, {16, 32}, {32, 64}, {48, 96}, {64, 128}, {80, 160}}},
	{"n4-highmem-*", []machineShape{{2, 16}, {4, 32}, {8, 64}, {16, 128}, {32, 256}, {48, 384}, {64, 512}, {80, 640}}},
	{"c3d-standard-*", []machineShape{{4, 16}, {8, 32}, {16, 64}, {30, 120}, {60, 240}, {90, 360}, {180, 720}, {360, 1440}}},
	{"c3d-highcpu-*", []machineShape{{4, 8}, {8, 16}, {16, 32}, {30, 59}, {60, 118}, {90, 177}, {180, 354}, {360, 708}}},
	{"c3d-highmem-*", []machineShape{{4, 32}, {8, 64}, {16, 128}, {30, 240}, {60, 480}, {90, 720}, {180, 1440}, {360, 2880}}},
	{"c3d-standard-*-lssd", []machineShape{{8, 32}, {16, 64}, {30, 120}, {60, 240}, {90, 360}, {180, 720}, {360, 1440}}},
	{"c3d-highmem-*-lssd", []machineShape{{8, 64}, {16, 128}, {30, 240}, {60, 480}, {90, 720}, {180, 1440}, {360, 2880}}},
	{"c3-standard-*", []machineShape{{4, 16}, {8, 32}, {22, 88}, {44, 176}, {88, 352}, {176, 704}}},
	{"c3-standard-*-metal", []machineShape{{192, 768}}},
	{"c3-highcpu-*", []machineShape{{4, 8}, {8, 16}, {22, 44}, {44, 88}, {88, 176}, {176, 352}}},
	{"c3-highcpu-*-metal", []machineShape{{192, 512}}},
	{"c3-highmem-*", []machineShape{{4, 32}, {8, 64}, {22, 176}, {44, 352}, {88, 704}, {176, 1408}}},
	{"c3-highmem-*-metal", []machineShape{{192, 1536}}},
	{"c3-standard-*-lssd", []machineShape{{4, 16}, {8, 32}, {22, 88}, {44, 176}, {88, 352}, {176, 704}}},
	{"n2d-standard-*", []machineShape{
		{2, 8}, {4, 16}, {8, 32}, {16, 64}, {32, 128}, {48, 192}, {64, 256}, {80, 320}, {96, 384}, {128, 512},
		{224, 896},
	}},
	{"n2d-highmem-*", []machineShape{
		{2, 16}, {4, 32}, {8, 64}, {16, 128}, {32, 256}, {48, 384}, {64, 512}, {80, 640}, {96, 768},
	}},
	{"n2d-highcpu-*", []machineShape{
		{2, 2}, {4, 4}, {8, 8}, {16, 16}, {32, 32}, {48, 48}, {64, 64}, {80, 80}, {96, 96}, {128, 128}, {224, 224},
	}},
	{"n2-standard-*", []machineShape{
		{2, 8}, {4, 16}, {8, 32}, {16, 64}, {32, 128}, {48, 192}, {64, 256}, {80, 320}, {96, 384}, {128, 512},
	}},
	{"n2-highmem-*", []machineShape{
		{2, 16}, {4, 32}, {8, 64}, {16, 128}, {32, 256}, {48, 384}, {64, 512}, {80, 640}, {96, 768}, {128, 864},
	}},
	{"n2-highcpu-*", []machineShape{{2, 2}, {4, 4}, {8, 8}, {16, 16}, {32, 32}, {48, 48}, {64, 64}, {80, 80}, {96, 96}}},
	{"e2-standard-*", []machineShape{{2, 8}, {4, 16}, {8, 32}, {16, 64}, {32, 128}}},
	{"e2-highmem-*", []machineShape{{2, 16}, {4, 32}, {8, 64}, {16, 128}}},
	{"e2-highcpu-*", []machineShape{{2, 2}, {4, 4}, {8, 8}, {16, 16}, {32, 32}}},
	{"e2-micro", []machineShape{{2, 1}}},
	{"e2-small", []machineShape{{2, 2}}},
	{"e2-medium", []machineShape{{2, 4}}},
	{"n1-standard-*", []machineShape{{1, 3.75}, {2, 7.5}, {4, 15}, {8, 30}, {16, 60}, {32, 120}, {64, 240}, {96, 360}}},
	{"n1-highmem-*", []machineShape{{2, 13}, {4, 26}, {8, 52}, {16, 104}, {32, 208}, {64, 416}, {96, 624}}},
	{"n1-highcpu-*", []machineShape{{2, 1.8}, {4, 3.6}, {8, 7.2}, {16, 14.4}, {32, 28.8}, {64, 57.6}, {96, 86.4}}},
	{"f1-micro", []machineShape{{1, 0.6}}},
	{"g1-small", []machineShape{{1, 1.7}}},
	{"t2a-standard-*", []machineShape{{1, 4}, {2, 8}, {4, 16}, {8, 32}, {16, 64}, {32, 128}, {48, 192}}},
	{"t2d-standard-*", []machineShape{{1, 4}, {2, 8}, {4, 16}, {8, 32}, {16, 64}, {32, 128}, {48, 192}, {60, 240}}},

	// Network-optimized series: cloud.google.com/compute/docs/network-optimized-machines.
	{"c4n-highcpu-*", []machineShape{{2, 4}, {4, 8}, {8, 16}, {16, 32}, {24, 48}, {48, 96}, {96, 192}, {192, 384}}},
	{"c4n-standard-*", []machineShape{{2, 7}, {4, 15}, {8, 30}, {16, 60}, {24, 90}, {48, 180}, {96, 360}, {192, 720}}},
	{"c4n-highmem-*", []machineShape{{2, 15}, {4, 31}, {8, 62}, {16, 124}, {24, 186}, {48, 372}, {96, 744}, {192, 1488}}},
	{"c4n-standard-*-lssd", []machineShape{{4, 15}, {8, 30}, {16, 60}, {24, 90}, {48, 180}, {96, 360}, {192, 720}}},
	{"c4n-highmem-*-lssd", []machineShape{{4, 31}, {8, 62}, {16, 124}, {24, 186}, {48, 372}, {96, 744}, {192, 1488}}},

	// Compute-optimized series: cloud.google.com/compute/docs/compute-optimized-machines.
	{"h4d-standard-*", []machineShape{{192, 720}}},
	{"h4d-highmem-*", []machineShape{{192, 1488}}},
	{"h4d-highmem-*-lssd", []machineShape{{192, 1488}}},
	{"h4d-megamem-*", []machineShape{{192, 3024}}},
	{"h4d-megamem-*-lssd", []machineShape{{192, 3024}}},
	{"h3-standard-*", []machineShape{{88, 352}}},
	{"c2d-standard-*", []machineShape{{2, 8}, {4, 16}, {8, 32}, {16, 64}, {32, 128}, {56, 224}, {112, 448}}},
	{"c2d-highcpu-*", []machineShape{{2, 4}, {4, 8}, {8, 16}, {16, 32}, {32, 64}, {56, 112}, {112, 224}}},
	{"c2d-highmem-*", []machineShape{{2, 16}, {4, 32}, {8, 64}, {16, 128}, {32, 256}, {56, 448}, {112, 896}}},
	{"c2-standard-*", []machineShape{{4, 16}, {8, 32}, {16, 64}, {30, 120}, {60, 240}}},

	// Memory-optimized series: cloud.google.com/compute/docs/memory-optimized-machines.
	{"x5-688-12t-metal", []machineShape{{688, 12288}}},
	{"x5-688-16t-metal", []machineShape{{688, 16384}}},
	{"x5-1376-24t-metal", []machineShape{{1376, 24576}}},
	{"x5-1376-32t-metal", []machineShape{{1376, 32768}}},
	{"x5-2064-48t-metal", []machineShape{{2064, 49152}}},
	{"x4-480-6t-metal", []machineShape{{480, 6144}}},
	{"x4-480-8t-metal", []machineShape{{480, 8192}}},
	{"x4-960-12t-metal", []machineShape{{960, 12288}}},
	{"x4-960-16t-metal", []machineShape{{960, 16384}}},
	{"x4-1440-24t-metal", []machineShape{{1440, 24576}}},
	{"x4-1920-32t-metal", []machineShape{{1920, 32768}}},
	{"m4n-hypermem-*", []machineShape{{2, 31}, {4, 62}, {8, 124}, {16, 248}, {32, 496}, {64, 992}}},
	{"m4n-megamem-*", []machineShape{{28, 372}, {56, 744}, {112, 1488}, {224, 2976}}},
	{"m4n-ultramem-*", []machineShape{{56, 1488}, {112, 2976}, {224, 5952}}},
	{"m4-hypermem-*", []machineShape{{2, 31}, {4, 62}, {8, 124}, {16, 248}, {32, 496}, {64, 992}}},
	{"m4-megamem-*", []machineShape{{28, 372}, {56, 744}, {112, 1488}, {224, 2976}}},
	{"m4-ultramem-*", []machineShape{{56, 1488}, {112, 2976}, {224, 5952}}},
	{"m3-ultramem-*", []machineShape{{32, 976}, {64, 1952}, {128, 3904}}},
	{"m3-megamem-*", []machineShape{{64, 976}, {128, 1952}}},
	{"m2-ultramem-*", []machineShape{{208, 5888}, {416, 11776}}},
	{"m2-megamem-*", []machineShape{{416, 5888}}},
	{"m2-hypermem-*", []machineShape{{416, 8832}}},
	{"m1-ultramem-*", []machineShape{{40, 961}, {80, 1922}, {160, 3844}}},
	{"m1-megamem-*", []machineShape{{96, 1433.6}}},

	// The former names of the M1 types are still supported as aliases.
	{"n1-megamem-*", []machineShape{{96, 1433.6}}},
	{"n1-ultramem-*", []machineShape{{40, 961}, {80, 1922}, {160, 3844}}},

	// Storage-optimized series: cloud.google.com/compute/docs/storage-optimized-machines.
	{"z4m-highmem-*", []machineShape{{16, 122}, {32, 244}, {48, 366}, {192, 1488}}},
	{"z4m-highmem-*-metal", []machineShape{{192, 1536}}},
	{"z4m-highmem-*-cd", []machineShape{{192, 1488}}},
	{"z4m-highmem-*-metal-cd", []machineShape{{192, 1536}}},
	{"z4d-highmem-*-standardlssd", []machineShape{
		{16, 126}, {32, 252}, {48, 378}, {64, 504}, {96, 756}, {192, 1512}, {384, 3024},
	}},
	{"z4d-highmem-*-standardlssd-metal", []machineShape{{384, 3072}}},
	{"z4d-highmem-*-highlssd", []machineShape{{8, 63}, {16, 126}, {32, 252}, {48, 378}, {64, 504}, {96, 756}, {192, 1512}}},
	{"z3-highmem-*-standardlssd", []machineShape{{14, 112}, {22, 176}, {44, 352}, {88, 704}, {176, 1406}}},
	{"z3-highmem-*-highlssd", []machineShape{{8, 64}, {16, 128}, {22, 176}, {32, 256}, {44, 352}, {88, 704}}},
	{"z3-highmem-*-highlssd-metal", []machineShape{{192, 1536}}},

	// Accelerator-optimized series: cloud.google.com/compute/docs/accelerator-optimized-machines. A size
	// such as 8g counts GPUs, not vCPUs. The g2 memory is the default one.
	{"a5x-highgpu-4g-metal", []machineShape{{176, 1440}}},
	{"a4x-maxgpu-4g-metal", []machineShape{{144, 960}}},
	{"a4x-highgpu-4g", []machineShape{{140, 884}}},
	{"a4-highgpu-8g", []machineShape{{224, 3968}}},
	{"a3-ultragpu-8g", []machineShape{{224, 2952}}},
	{"a3-megagpu-8g", []machineShape{{208, 1872}}},
	{"a3-highgpu-1g", []machineShape{{26, 234}}},
	{"a3-highgpu-2g", []machineShape{{52, 468}}},
	{"a3-highgpu-4g", []machineShape{{104, 936}}},
	{"a3-highgpu-8g", []machineShape{{208, 1872}}},
	{"a3-edgegpu-8g", []machineShape{{208, 1872}}},
	{"a2-ultragpu-1g", []machineShape{{12, 170}}},
	{"a2-ultragpu-2g", []machineShape{{24, 340}}},
	{"a2-ultragpu-4g", []machineShape{{48, 680}}},
	{"a2-ultragpu-8g", []machineShape{{96, 1360}}},
	{"a2-highgpu-1g", []machineShape{{12, 85}}},
	{"a2-highgpu-2g", []machineShape{{24, 170}}},
	{"a2-highgpu-4g", []machineShape{{48, 340}}},
	{"a2-highgpu-8g", []machineShape{{96, 680}}},
	{"a2-megagpu-16g", []machineShape{{96, 1360}}},
	{"g4-standard-*", []machineShape{{6, 22}, {12, 45}, {24, 90}, {48, 180}, {96, 360}, {192, 720}, {384, 1440}}},
	{"g2-standard-*", []machineShape{{4, 16}, {8, 32}, {12, 48}, {16, 64}, {24, 96}, {32, 128}, {48, 192}, {96, 384}}},

	// TPU VMs: cloud.google.com/tpu/docs/{v5e,v5p,v6e,tpu7x}. The size counts TPU chips, not vCPUs.
	{"ct5lp-hightpu-1t", []machineShape{{24, 48}}},
	{"ct5lp-hightpu-4t", []machineShape{{112, 192}}},
	{"ct5lp-hightpu-8t", []machineShape{{224, 384}}},
	{"ct5p-hightpu-4t", []machineShape{{208, 448}}},
	{"ct6e-standard-1t", []machineShape{{44, 176}}},
	{"ct6e-standard-4t", []machineShape{{180, 720}}},
	{"ct6e-standard-8t", []machineShape{{180, 1440}}},
	{"tpu7x-standard-4t", []machineShape{{224, 960}}},

	// Older TPU VMs: cloud.google.com/kubernetes-engine/docs/concepts/plan-tpus, which gives no memory.
	{"ct3-hightpu-4t", []machineShape{{96, 0}}},
	{"ct3p-hightpu-4t", []machineShape{{48, 0}}},
	{"ct4p-hightpu-4t", []machineShape{{240, 0}}},
}

// customMachineTypeRe matches custom types, whose name carries the vCPU count
// (or the shared-core size) and the memory in MB.
var customMachineTypeRe = regexp.MustCompile(
	`^(?:(?:e2|n1|n2|n2d|n4|n4a|n4d|g2)-)?custom-(micro|small|medium|[1-9][0-9]*)-([1-9][0-9]*)(?:-ext)?$`)

// customNameRe matches a name that asks for a custom type, well-formed or not.
var customNameRe = regexp.MustCompile(`^(?:[a-z0-9]+-)?custom-`)

// predefinedMachineTypes is machineFamilies expanded to one entry per type and
// sorted by name.
var predefinedMachineTypes = sync.OnceValue(func() []MachineType { //nolint:gochecknoglobals // derived from a static table
	var out []MachineType

	for i := range machineFamilies {
		for _, shape := range machineFamilies[i].shapes {
			name := strings.Replace(machineFamilies[i].pattern, "*", strconv.FormatInt(shape.vCPUs, decimalBase), 1)

			out = append(out, MachineType{
				Name:        name,
				Description: describeMachineType(name, shape),
				GuestCPUs:   shape.vCPUs,
				MemoryMb:    int64(shape.memoryGB * mbPerGB),
			})
		}
	}

	slices.SortFunc(out, func(a, b MachineType) int { return cmp.Compare(a.Name, b.Name) })

	return out
})

func describeMachineType(name string, shape machineShape) string {
	desc := strconv.FormatInt(shape.vCPUs, decimalBase) + " vCPU"
	if shape.vCPUs > 1 {
		desc += "s"
	}

	switch name {
	case "e2-micro", "e2-small", "e2-medium", "f1-micro", "g1-small":
		desc += " (shared)"
	}

	if shape.memoryGB > 0 {
		desc += ", " + strconv.FormatFloat(shape.memoryGB, 'f', -1, int64BitSize) + " GB RAM"
	}

	if strings.HasPrefix(name, "e2-") {
		desc = "Efficient Instance, " + desc
	}

	return desc
}

// PredefinedMachineTypes returns every predefined machine type, sorted by name.
func PredefinedMachineTypes() []MachineType {
	return slices.Clone(predefinedMachineTypes())
}

// LookupMachineType returns the machine type of the given name: a predefined one
// or any well-formed custom one.
func LookupMachineType(name string) (MachineType, bool) {
	all := predefinedMachineTypes()

	if i, ok := slices.BinarySearchFunc(all, name, func(m MachineType, n string) int { return cmp.Compare(m.Name, n) }); ok {
		return all[i], true
	}

	return parseCustomMachineType(name)
}

// KnownMachineType reports whether name is a Compute Engine machine type.
func KnownMachineType(name string) bool {
	_, ok := LookupMachineType(name)

	return ok
}

// IsCustomMachineTypeName reports whether name asks for a custom machine type,
// even one whose series, vCPU count or memory is invalid.
func IsCustomMachineTypeName(name string) bool {
	return customNameRe.MatchString(name)
}

func parseCustomMachineType(name string) (MachineType, bool) {
	match := customMachineTypeRe.FindStringSubmatch(name)
	if match == nil {
		return MachineType{}, false
	}

	size, memory := match[1], match[2]
	cpus := int64(sharedCoreVCPUs)

	if size != "micro" && size != "small" && size != "medium" {
		n, err := strconv.ParseInt(size, decimalBase, int64BitSize)
		if err != nil {
			return MachineType{}, false
		}

		cpus = n
	}

	mem, err := strconv.ParseInt(memory, decimalBase, int64BitSize)
	if err != nil {
		return MachineType{}, false
	}

	return MachineType{
		Name:        name,
		Description: fmt.Sprintf("Custom (%d vCPUs, %d MiB)", cpus, mem),
		GuestCPUs:   cpus,
		MemoryMb:    mem,
	}, true
}
