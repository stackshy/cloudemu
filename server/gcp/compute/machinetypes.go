package compute

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	gcecompute "github.com/stackshy/cloudemu/v2/providers/gcp/compute"
	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

const (
	defaultMachineCPUs     int64 = 1
	sharedCoreVCPUs        int64 = 2
	memMbPerStandardVCPU   int64 = 4096
	memMbPerHighMemVCPU    int64 = 8192
	memMbPerHighCPUVCPU    int64 = 2048
	memMbPerN2HighCPUVCPU  int64 = 1024
	memMbPerMegaMemVCPU    int64 = 14976
	memMbPerUltraMemVCPU   int64 = 24576
	memMbPerHyperMemVCPU   int64 = 14976
	memMbPerN1StandardVCPU int64 = 3840
	memMbPerN1HighMemVCPU  int64 = 6656
	memMbPerN1HighCPUVCPU  int64 = 922
	customMinParts               = 2
	predefinedMinParts           = 3
	decimalBase                  = 10
	int64BitSize                 = 64
	seriesN1                     = "n1"
	classHighMem                 = "highmem"
	classHighCPU                 = "highcpu"
)

// machineTypeSpec is one entry in the static machine-type catalog. gcloud and
// Terraform sometimes validate a machine type exists (machineTypes.get) or
// enumerate the catalog (machineTypes.list) before creating an instance; a
// fixed common set satisfies that without a live provider lookup.
type machineTypeSpec struct {
	name        string
	guestCPUs   int64
	memoryMb    int64
	description string
}

// machineTypeCatalog is the representative machine-type set the handler reports.
// Memory follows GCP's published specs (n1/n2 standard = ~3.75 GB/vCPU; e2
// standard = 4 GB/vCPU).
var machineTypeCatalog = []machineTypeSpec{ //nolint:gochecknoglobals // static lookup table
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

// gpuMachineShape is what one GPU of an accelerator-optimized family brings. The
// size of such a type ("8g") counts GPUs, not vCPUs.
type gpuMachineShape struct {
	family       string
	cpusPerGPU   int64
	memoryMbEach int64
}

var gpuMachineShapes = []gpuMachineShape{ //nolint:gochecknoglobals // static lookup table
	{"a2-highgpu", 12, 87040},
	{"a2-megagpu", 6, 87040},
	{"a2-ultragpu", 12, 174080},
	{"a3-highgpu", 26, 239616},
	{"a3-megagpu", 26, 239616},
	{"a3-ultragpu", 28, 377856},
	{"a4-highgpu", 28, 507904},
	{"a4x-highgpu", 35, 226304},
}

type machineTypeResponse struct {
	Kind        string `json:"kind"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	GuestCpus   int64  `json:"guestCpus"`
	MemoryMb    int64  `json:"memoryMb"`
	Zone        string `json:"zone"`
	SelfLink    string `json:"selfLink"`
}

type machineTypeListResponse struct {
	Kind          string                `json:"kind"`
	ID            string                `json:"id"`
	Items         []machineTypeResponse `json:"items"`
	NextPageToken string                `json:"nextPageToken,omitempty"`
	SelfLink      string                `json:"selfLink"`
}

//nolint:gocritic // rp is a request-scoped value
func serveMachineTypesRoute(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if r.Method != http.MethodGet {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	if rp.Scope != gcprest.ScopeZones {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "machineTypes are zonal resources")
		return
	}

	if rp.ResourceName == "" {
		listMachineTypes(w, r, rp)
		return
	}

	getMachineType(w, r, rp)
}

//nolint:gocritic // rp is a request-scoped value
func getMachineType(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	for i := range machineTypeCatalog {
		if machineTypeCatalog[i].name == rp.ResourceName {
			gcprest.WriteJSON(w, http.StatusOK, toMachineTypeResponse(&machineTypeCatalog[i], rp, hostFromRequest(r)))
			return
		}
	}

	if spec, ok := synthesizeMachineType(rp.ResourceName); ok {
		gcprest.WriteJSON(w, http.StatusOK, toMachineTypeResponse(&spec, rp, hostFromRequest(r)))
		return
	}

	gcprest.WriteError(w, http.StatusNotFound, "notFound", "unknown machine type: "+rp.ResourceName)
}

// synthesizeMachineType builds a machineType response for any shape accepted by
// KnownMachineType (matching instances.insert/setMachineType) that is not in
// the curated list catalog. Memory is the family's usual ratio per vCPU, so it is
// approximate for families whose ratio varies with size.
func synthesizeMachineType(name string) (machineTypeSpec, bool) {
	if !gcecompute.KnownMachineType(name) {
		return machineTypeSpec{}, false
	}

	if spec, ok := parseCustomMachineType(name); ok {
		return spec, true
	}

	return parsePredefinedMachineType(name), true
}

func parseCustomMachineType(name string) (machineTypeSpec, bool) {
	parts := strings.Split(name, "-")
	customIdx := -1

	for i, p := range parts {
		if p == "custom" {
			customIdx = i
			break
		}
	}

	if customIdx < 0 || len(parts)-customIdx-1 < customMinParts {
		return machineTypeSpec{}, false
	}

	rest := parts[customIdx+1:]

	var (
		cpus int64
		mem  int64
		err  error
	)

	if rest[0] == "micro" || rest[0] == "small" || rest[0] == "medium" {
		cpus = sharedCoreVCPUs
	} else {
		cpus, err = strconv.ParseInt(rest[0], decimalBase, int64BitSize)
		if err != nil {
			return machineTypeSpec{}, false
		}
	}

	mem, err = strconv.ParseInt(rest[1], decimalBase, int64BitSize)
	if err != nil {
		return machineTypeSpec{}, false
	}

	return machineTypeSpec{
		name:        name,
		guestCPUs:   cpus,
		memoryMb:    mem,
		description: fmt.Sprintf("Custom (%d vCPUs, %d MiB)", cpus, mem),
	}, true
}

func parsePredefinedMachineType(name string) machineTypeSpec {
	parts := strings.Split(name, "-")
	cpus := defaultMachineCPUs
	memPerVCPU := memMbPerStandardVCPU

	if len(parts) >= predefinedMinParts {
		size := parseLeadingInt(parts[2])

		for _, shape := range gpuMachineShapes {
			if shape.family == parts[0]+"-"+parts[1] {
				return machineTypeSpec{
					name:        name,
					guestCPUs:   size * shape.cpusPerGPU,
					memoryMb:    size * shape.memoryMbEach,
					description: name + " machine type",
				}
			}
		}

		if size > 0 {
			cpus = size
		}

		memPerVCPU = memMbPerVCPUFor(parts[0], parts[1])
	}

	return machineTypeSpec{
		name:        name,
		guestCPUs:   cpus,
		memoryMb:    cpus * memPerVCPU,
		description: name + " machine type",
	}
}

func parseLeadingInt(s string) int64 {
	end := 0
	for end < len(s) && s[end] >= '0' && s[end] <= '9' {
		end++
	}

	if end == 0 {
		return 0
	}

	v, err := strconv.ParseInt(s[:end], decimalBase, int64BitSize)
	if err != nil {
		return 0
	}

	return v
}

func memMbPerVCPUFor(series, class string) int64 {
	if series == seriesN1 {
		return n1MemMbPerVCPU(class)
	}

	switch class {
	case classHighMem:
		return memMbPerHighMemVCPU
	case classHighCPU:
		if series == "e2" || series == "n2" || series == "n2d" {
			return memMbPerN2HighCPUVCPU
		}

		return memMbPerHighCPUVCPU
	case "megamem":
		return memMbPerMegaMemVCPU
	case "ultramem":
		return memMbPerUltraMemVCPU
	case "hypermem":
		return memMbPerHyperMemVCPU
	default:
		return memMbPerStandardVCPU
	}
}

func n1MemMbPerVCPU(class string) int64 {
	switch class {
	case classHighMem:
		return memMbPerN1HighMemVCPU
	case classHighCPU:
		return memMbPerN1HighCPUVCPU
	default:
		return memMbPerN1StandardVCPU
	}
}

//nolint:gocritic // rp is a request-scoped value
func listMachineTypes(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	host := hostFromRequest(r)
	items := make([]machineTypeResponse, 0, len(machineTypeCatalog))

	for i := range machineTypeCatalog {
		items = append(items, toMachineTypeResponse(&machineTypeCatalog[i], rp, host))
	}

	page, next, ok := gcplist.FilterPage(w, r, items, func(m machineTypeResponse) string { return m.Name })
	if !ok {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, machineTypeListResponse{
		Kind:          "compute#machineTypeList",
		ID:            "projects/" + rp.Project + "/zones/" + rp.ScopeName + "/machineTypes",
		Items:         page,
		NextPageToken: next,
		SelfLink:      gcprest.SelfLink(host, rp.Project, gcprest.ScopeZones, rp.ScopeName, "machineTypes", ""),
	})
}

//nolint:gocritic // rp is a request-scoped value
func toMachineTypeResponse(spec *machineTypeSpec, rp gcprest.ResourcePath, host string) machineTypeResponse {
	return machineTypeResponse{
		Kind:        "compute#machineType",
		ID:          numericID(rp.ScopeName + "/" + spec.name),
		Name:        spec.name,
		Description: spec.description,
		GuestCpus:   spec.guestCPUs,
		MemoryMb:    spec.memoryMb,
		Zone:        host + "/compute/v1/projects/" + rp.Project + "/zones/" + rp.ScopeName,
		SelfLink:    gcprest.SelfLink(host, rp.Project, gcprest.ScopeZones, rp.ScopeName, "machineTypes", spec.name),
	}
}
