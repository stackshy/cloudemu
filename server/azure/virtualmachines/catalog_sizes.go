package virtualmachines

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// vmSizeSpec is one entry of the static VM size catalog. Values follow the
// public Azure size documentation for the common general-purpose, compute and
// memory families.
type vmSizeSpec struct {
	name        string
	family      string
	cores       int
	memoryMB    int
	resourceMB  int
	maxDisks    int
	tier        string
	premiumDisk bool
}

const (
	famBS   = "standardBSFamily"
	famAv2  = "standardAv2Family"
	famDSv3 = "standardDSv3Family"
	famDSv5 = "standardDSv5Family"
	famDv3  = "standardDv3Family"
	famDSv2 = "standardDSv2Family"
	famESv3 = "standardESv3Family"
	famFSv2 = "standardFSv2Family"

	osDiskSizeMB = 1047552
	mbPerGB      = 1024
	skuNameParts = 2
	tierStandard = "Standard"
	tierBasic    = "Basic"
	resTypeVM    = "virtualMachines"
	resTypeDisks = "disks"
)

// vmSizeCatalog is the set of sizes served by the vmSizes and skus APIs.
//
//nolint:gochecknoglobals // static lookup table
var vmSizeCatalog = []vmSizeSpec{
	{"Standard_B1s", famBS, 1, 1024, 4096, 2, tierStandard, true},
	{"Standard_B1ms", famBS, 1, 2048, 4096, 2, tierStandard, true},
	{"Standard_B2s", famBS, 2, 4096, 8192, 4, tierStandard, true},
	{"Standard_B2ms", famBS, 2, 8192, 16384, 4, tierStandard, true},
	{"Standard_B4ms", famBS, 4, 16384, 32768, 8, tierStandard, true},
	{"Standard_A1_v2", famAv2, 1, 2048, 10240, 2, tierStandard, false},
	{"Standard_A2_v2", famAv2, 2, 4096, 20480, 4, tierStandard, false},
	{"Basic_A0", "basicAFamily", 1, 768, 20480, 1, tierBasic, false},
	{"Standard_D2s_v3", famDSv3, 2, 8192, 16384, 4, tierStandard, true},
	{"Standard_D4s_v3", famDSv3, 4, 16384, 32768, 8, tierStandard, true},
	{"Standard_D8s_v3", famDSv3, 8, 32768, 65536, 16, tierStandard, true},
	{"Standard_D2s_v5", famDSv5, 2, 8192, 0, 4, tierStandard, true},
	{"Standard_D4s_v5", famDSv5, 4, 16384, 0, 8, tierStandard, true},
	{"Standard_D8s_v5", famDSv5, 8, 32768, 0, 16, tierStandard, true},
	{"Standard_D2_v3", famDv3, 2, 8192, 51200, 4, tierStandard, false},
	{"Standard_D4_v3", famDv3, 4, 16384, 102400, 8, tierStandard, false},
	{"Standard_DS1_v2", famDSv2, 1, 3584, 7168, 4, tierStandard, true},
	{"Standard_DS2_v2", famDSv2, 2, 7168, 14336, 8, tierStandard, true},
	{"Standard_E2s_v3", famESv3, 2, 16384, 32768, 4, tierStandard, true},
	{"Standard_E4s_v3", famESv3, 4, 32768, 65536, 8, tierStandard, true},
	{"Standard_E8s_v3", famESv3, 8, 65536, 131072, 16, tierStandard, true},
	{"Standard_F2s_v2", famFSv2, 2, 4096, 16384, 4, tierStandard, true},
	{"Standard_F4s_v2", famFSv2, 4, 8192, 32768, 8, tierStandard, true},
	{"Standard_F8s_v2", famFSv2, 8, 16384, 65536, 16, tierStandard, true},
	{"Standard_L8s_v2", "standardLSv2Family", 8, 65536, 80000, 16, tierStandard, true},
	{"Standard_NC6s_v3", "standardNCSv3Family", 6, 114688, 737280, 12, tierStandard, true},
}

// vmSizeJSON is the ARM VirtualMachineSize shape.
type vmSizeJSON struct {
	Name                 string `json:"name"`
	NumberOfCores        int    `json:"numberOfCores"`
	OSDiskSizeInMB       int    `json:"osDiskSizeInMB"`
	ResourceDiskSizeInMB int    `json:"resourceDiskSizeInMB"`
	MemoryInMB           int    `json:"memoryInMB"`
	MaxDataDiskCount     int    `json:"maxDataDiskCount"`
}

type vmSizeListResponse struct {
	Value []vmSizeJSON `json:"value"`
}

func vmSizeList() vmSizeListResponse {
	out := make([]vmSizeJSON, 0, len(vmSizeCatalog))

	for i := range vmSizeCatalog {
		s := &vmSizeCatalog[i]
		out = append(out, vmSizeJSON{
			Name: s.name, NumberOfCores: s.cores, OSDiskSizeInMB: osDiskSizeMB,
			ResourceDiskSizeInMB: s.resourceMB, MemoryInMB: s.memoryMB, MaxDataDiskCount: s.maxDisks,
		})
	}

	return vmSizeListResponse{Value: out}
}

// serveLocationVMSizes answers GET locations/{l}/vmSizes.
func serveLocationVMSizes(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, vmSizeList())
}

// resourceSKU is the ARM ResourceSku shape served by Microsoft.Compute/skus.
type resourceSKU struct {
	ResourceType string            `json:"resourceType"`
	Name         string            `json:"name"`
	Tier         string            `json:"tier,omitempty"`
	Size         string            `json:"size,omitempty"`
	Family       string            `json:"family,omitempty"`
	Locations    []string          `json:"locations"`
	LocationInfo []skuLocationInfo `json:"locationInfo"`
	Capabilities []skuCapability   `json:"capabilities"`
	Restrictions []any             `json:"restrictions"`
}

type skuLocationInfo struct {
	Location string   `json:"location"`
	Zones    []string `json:"zones"`
}

type skuCapability struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type resourceSKUListResponse struct {
	Value []resourceSKU `json:"value"`
}

// diskSKUNames are the managed-disk skus listed under resourceType "disks".
//
//nolint:gochecknoglobals // static lookup table
var diskSKUNames = []string{
	"Standard_LRS", "Premium_LRS", "StandardSSD_LRS", "UltraSSD_LRS",
	"Premium_ZRS", "StandardSSD_ZRS", "PremiumV2_LRS",
}

// skuZones are the availability zones every catalog sku reports per location.
//
//nolint:gochecknoglobals // static lookup table
var skuZones = []string{"1", "2", "3"}

// serveSKUs answers GET /subscriptions/{s}/providers/Microsoft.Compute/skus.
// An optional $filter=location eq '<region>' narrows the listing to one region
// (the only filter real Azure documents for this API).
func (h *Handler) serveSKUs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	loc := filterLocation(r.URL.Query().Get("$filter"))
	if regions, ok := h.compute.(computedriver.AzureLocations); ok {
		loc = regions.ResourceLocation(loc)
	}

	out := make([]resourceSKU, 0, len(vmSizeCatalog)+len(diskSKUNames))

	for i := range vmSizeCatalog {
		s := &vmSizeCatalog[i]
		out = append(out, resourceSKU{
			ResourceType: resTypeVM, Name: s.name, Tier: s.tier,
			Size: strings.TrimPrefix(strings.TrimPrefix(s.name, "Standard_"), "Basic_"), Family: s.family,
			Locations:    []string{loc},
			LocationInfo: []skuLocationInfo{{Location: loc, Zones: skuZones}},
			Capabilities: vmSKUCapabilities(s),
			Restrictions: []any{},
		})
	}

	for _, n := range diskSKUNames {
		out = append(out, resourceSKU{
			ResourceType: resTypeDisks, Name: n, Tier: strings.SplitN(n, "_", skuNameParts)[0],
			Locations:    []string{loc},
			LocationInfo: []skuLocationInfo{{Location: loc, Zones: skuZones}},
			Capabilities: []skuCapability{},
			Restrictions: []any{},
		})
	}

	azurearm.WriteJSON(w, http.StatusOK, resourceSKUListResponse{Value: out})
}

func vmSKUCapabilities(s *vmSizeSpec) []skuCapability {
	return []skuCapability{
		{Name: "vCPUs", Value: strconv.Itoa(s.cores)},
		{Name: "MemoryGB", Value: strconv.FormatFloat(float64(s.memoryMB)/mbPerGB, 'f', -1, 64)},
		{Name: "MaxDataDiskCount", Value: strconv.Itoa(s.maxDisks)},
		{Name: "PremiumIO", Value: strconv.FormatBool(s.premiumDisk)},
	}
}

// filterLocation extracts <region> from an OData "location eq '<region>'"
// filter, returning "" when the filter is absent or another expression.
func filterLocation(filter string) string {
	f := strings.TrimSpace(filter)

	const prefix = "location eq "

	if !strings.HasPrefix(strings.ToLower(f), prefix) {
		return ""
	}

	return strings.ToLower(strings.Trim(strings.TrimSpace(f[len(prefix):]), "'\""))
}
