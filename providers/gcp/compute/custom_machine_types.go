package compute

import (
	"fmt"
	"regexp"
	"strconv"
)

const (
	defaultCustomSeries    = "n1"
	sharedCoreCustomSeries = "e2"

	customMemoryStepMB   = 256
	customG2MemoryStepMB = 1024
	sharedCoreMinMB      = 1024

	customFormatProblem = "A custom machine type is [SERIES-]custom-VCPUS-MEMORY_MB."
)

// vCPURange is the vCPU counts from first to last, step apart.
type vCPURange struct{ first, last, step int64 }

// customSeries is the limits of one series' custom machine types. A series
// without extended memory has an extendedMB of 0.
type customSeries struct {
	vCPUs        []vCPURange
	minMBPerVCPU float64
	maxMBPerVCPU int64
	extendedMB   int64
}

// memoryRange is an inclusive range of memory sizes in MB, all multiples of step.
type memoryRange struct{ minMB, maxMB, step int64 }

// customSeriesLimits is copied from the table of
// cloud.google.com/compute/docs/instances/creating-instance-with-custom-machine-type.
// That table stops n2 at 80 vCPUs, but the code samples of the page go on to 128.
var customSeriesLimits = map[string]customSeries{ //nolint:gochecknoglobals // static lookup table
	"n4":  {[]vCPURange{{2, 80, 2}}, 2048, 8192, 655360},
	"n4d": {[]vCPURange{{2, 4, 2}, {8, 16, 8}, {32, 96, 16}}, 512, 8192, 786432},
	"n4a": {[]vCPURange{{1, 64, 1}}, 2048, 8192, 524288},
	"n2":  {[]vCPURange{{2, 32, 2}, {36, 128, 4}}, 512, 8192, 884736},
	"n2d": {[]vCPURange{{2, 4, 2}, {8, 16, 8}, {32, 96, 16}}, 512, 8192, 786432},
	"n1":  {[]vCPURange{{1, 1, 1}, {2, 96, 2}}, 921.6, 6656, 638976},
	"e2":  {[]vCPURange{{2, 32, 2}}, 512, 8192, 0},
}

// customG2Memory is the memory range of each G2 vCPU count, from
// cloud.google.com/compute/docs/accelerator-optimized-machines.
var customG2Memory = map[int64]memoryRange{ //nolint:gochecknoglobals // static lookup table
	4:  {16384, 32768, customG2MemoryStepMB},
	8:  {32768, 55296, customG2MemoryStepMB},
	12: {49152, 55296, customG2MemoryStepMB},
	16: {55296, 65536, customG2MemoryStepMB},
	24: {98304, 110592, customG2MemoryStepMB},
	32: {98304, 131072, customG2MemoryStepMB},
	48: {196608, 221184, customG2MemoryStepMB},
	96: {393216, 442368, customG2MemoryStepMB},
}

// sharedCoreMaxMB is the most memory of each e2 shared-core size.
var sharedCoreMaxMB = map[string]int64{ //nolint:gochecknoglobals // static lookup table
	"micro":  2048,
	"small":  4096,
	"medium": 8192,
}

// customMachineTypeRe captures the series, the vCPU count or shared-core size,
// the memory in MB and the extended memory suffix of a custom type.
var customMachineTypeRe = regexp.MustCompile(
	`^(?:([a-z0-9]+)-)?custom-(micro|small|medium|0|[1-9][0-9]*)-(0|[1-9][0-9]*)(-ext)?$`)

// customNameRe matches a name that asks for a custom type, well-formed or not.
var customNameRe = regexp.MustCompile(`^(?:[a-z0-9]+-)?custom-`)

// CustomMachineTypeProblem says why name, which asks for a custom machine type,
// is not a valid one. It is empty for a valid name and for a name that does not
// ask for a custom type.
func CustomMachineTypeProblem(name string) string {
	if !customNameRe.MatchString(name) {
		return ""
	}

	_, problem := parseCustomMachineType(name)

	return problem
}

// parseCustomMachineType returns the custom machine type of the given name, or
// the reason why it is not a valid one.
func parseCustomMachineType(name string) (mt MachineType, problem string) {
	match := customMachineTypeRe.FindStringSubmatch(name)
	if match == nil {
		return MachineType{}, customFormatProblem
	}

	series, size, memory, extended := match[1], match[2], match[3], match[4] != ""
	if series == "" {
		series = defaultCustomSeries
	}

	vCPUs, limits, problem := customLimits(series, size, extended)
	if problem != "" {
		return MachineType{}, problem
	}

	mem := parseSize(memory)
	if mem < limits.minMB || mem > limits.maxMB || mem%limits.step != 0 {
		return MachineType{}, fmt.Sprintf("Memory of %s MB is not supported: with this series and vCPU count it must be "+
			"a multiple of %d MB between %d and %d MB.", memory, limits.step, limits.minMB, limits.maxMB)
	}

	return MachineType{
		Name:        name,
		Description: fmt.Sprintf("Custom (%d vCPUs, %d MiB)", vCPUs, mem),
		GuestCPUs:   vCPUs,
		MemoryMb:    mem,
	}, ""
}

// parseSize parses a string of digits. One too large for an int64 becomes the
// largest int64, which is above every limit.
func parseSize(digits string) int64 {
	n, _ := strconv.ParseInt(digits, decimalBase, int64BitSize)

	return n
}

// customLimits returns the vCPUs and the memory range of a custom type of the
// given series and size, or the reason why there is none.
func customLimits(series, size string, extended bool) (vCPUs int64, limits memoryRange, problem string) {
	limit, supported := customSeriesLimits[series]
	if !supported && series != "g2" {
		return 0, memoryRange{}, "The " + series + " series does not support custom machine types."
	}

	if extended && limit.extendedMB == 0 {
		return 0, memoryRange{}, "The " + series + " series does not support extended memory."
	}

	if maxMB, shared := sharedCoreMaxMB[size]; shared {
		if series != sharedCoreCustomSeries {
			return 0, memoryRange{}, customFormatProblem
		}

		return sharedCoreVCPUs, memoryRange{sharedCoreMinMB, maxMB, customMemoryStepMB}, ""
	}

	vCPUs = parseSize(size)

	limits, ok := customG2Memory[vCPUs]
	if supported {
		limits, ok = limit.memory(vCPUs, extended)
	}

	if !ok {
		return 0, memoryRange{}, "The " + series + " series does not support custom machine types with " + size + " vCPUs."
	}

	return vCPUs, limits, ""
}

// memory returns the memory range of a custom type with the given vCPU count, or
// false when the series has no such count.
func (s *customSeries) memory(vCPUs int64, extended bool) (memoryRange, bool) {
	for _, r := range s.vCPUs {
		if vCPUs < r.first || vCPUs > r.last || (vCPUs-r.first)%r.step != 0 {
			continue
		}

		minMB := int64(s.minMBPerVCPU * float64(vCPUs))
		minSteps := (minMB + customMemoryStepMB - 1) / customMemoryStepMB

		maxMB := s.maxMBPerVCPU * vCPUs
		if s.extendedMB > 0 && (extended || maxMB > s.extendedMB) {
			maxMB = s.extendedMB
		}

		return memoryRange{minSteps * customMemoryStepMB, maxMB, customMemoryStepMB}, true
	}

	return memoryRange{}, false
}
