package postgresflex

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

const (
	locationCapabilityFlagEnabled  = "Enabled"
	locationCapabilityFlagDisabled = "Disabled"
	// 2022-12-01 and earlier use booleans. The previews starting with
	// 2023-03-01-preview and all later releases use Enabled/Disabled strings.
	firstStringLocationFlagsAPIVersion = "2023-03-01-preview"
)

// The ARM wire shape is a hybrid of the current location capabilities schema
// and the 2021-06-01 shape consumed by older Go SDKs. Both clients ignore
// unknown properties.
type armPostgresFlexLocationCapability struct {
	Name                                 string                         `json:"name,omitempty"`
	Status                               string                         `json:"status,omitempty"`
	GeoBackupSupported                   any                            `json:"geoBackupSupported"`
	ZoneRedundantHaSupported             any                            `json:"zoneRedundantHaSupported"`
	ZoneRedundantHaAndGeoBackupSupported any                            `json:"zoneRedundantHaAndGeoBackupSupported"`
	SupportedHAMode                      []string                       `json:"supportedHAMode,omitempty"`
	SupportedFeatures                    []armPostgresFlexFeature       `json:"supportedFeatures,omitempty"`
	SupportedServerEditions              []armPostgresFlexEdition       `json:"supportedServerEditions,omitempty"`
	SupportedFlexibleServerEditions      []armPostgresFlexEdition       `json:"supportedFlexibleServerEditions,omitempty"`
	SupportedServerVersions              []armPostgresFlexServerVersion `json:"supportedServerVersions,omitempty"`
}

type armPostgresFlexFeature struct {
	Name   string `json:"name,omitempty"`
	Status string `json:"status,omitempty"`
}

type armPostgresFlexEdition struct {
	Name                     string                                `json:"name,omitempty"`
	Status                   string                                `json:"status,omitempty"`
	DefaultSKUName           string                                `json:"defaultSkuName,omitempty"`
	SupportedServerSKUs      []armPostgresFlexSKU                  `json:"supportedServerSkus,omitempty"`
	SupportedStorageEditions []armPostgresFlexStorageEdition       `json:"supportedStorageEditions,omitempty"`
	SupportedServerVersions  []armPostgresFlexEditionServerVersion `json:"supportedServerVersions,omitempty"`
}

type armPostgresFlexSKU struct {
	Name                      string   `json:"name,omitempty"`
	Status                    string   `json:"status,omitempty"`
	VCores                    int      `json:"vCores,omitempty"`
	SupportedIOPS             int      `json:"supportedIops,omitempty"`
	SupportedMemoryPerVcoreMB int      `json:"supportedMemoryPerVcoreMb,omitempty"`
	SupportedZones            []string `json:"supportedZones,omitempty"`
	SupportedHAMode           []string `json:"supportedHaMode,omitempty"`
}

type armPostgresFlexStorageEdition struct {
	Name                  string                     `json:"name,omitempty"`
	Status                string                     `json:"status,omitempty"`
	DefaultStorageSizeMB  int                        `json:"defaultStorageSizeMb,omitempty"`
	SupportedStorageMB    []armPostgresFlexStorageMB `json:"supportedStorageMb,omitempty"`
	SupportedStorageMBOld []armPostgresFlexStorageMB `json:"supportedStorageMB,omitempty"`
}

type armPostgresFlexStorageMB struct {
	Name                       string                    `json:"name,omitempty"`
	Status                     string                    `json:"status,omitempty"`
	SupportedIOPS              int                       `json:"supportedIops,omitempty"`
	StorageSizeMB              int                       `json:"storageSizeMb,omitempty"`
	StorageSizeMBOld           int                       `json:"storageSizeMB,omitempty"`
	SupportedMaximumIOPS       int                       `json:"supportedMaximumIops,omitempty"`
	MaximumStorageSizeMB       int                       `json:"maximumStorageSizeMb,omitempty"`
	SupportedThroughput        int                       `json:"supportedThroughput,omitempty"`
	SupportedMaximumThroughput int                       `json:"supportedMaximumThroughput,omitempty"`
	DefaultIOPSTier            string                    `json:"defaultIopsTier,omitempty"`
	SupportedIOPSTiers         []armPostgresFlexIOPSTier `json:"supportedIopsTiers,omitempty"`
}

type armPostgresFlexIOPSTier struct {
	Name string `json:"name,omitempty"`
	IOPS int    `json:"iops,omitempty"`
}

type armPostgresFlexServerVersion struct {
	Name                       string                   `json:"name,omitempty"`
	Status                     string                   `json:"status,omitempty"`
	SupportedFeatures          []armPostgresFlexFeature `json:"supportedFeatures,omitempty"`
	SupportedVersionsToUpgrade []string                 `json:"supportedVersionsToUpgrade,omitempty"`
}

type armPostgresFlexEditionServerVersion struct {
	Name            string                 `json:"name,omitempty"`
	Status          string                 `json:"status,omitempty"`
	SupportedVcores []armPostgresFlexVcore `json:"supportedVcores,omitempty"`
}

type armPostgresFlexVcore struct {
	Name                         string `json:"name,omitempty"`
	Status                       string `json:"status,omitempty"`
	SupportedIOPS                int    `json:"supportedIops,omitempty"`
	SupportedMemoryPerVcoreMBOld int    `json:"supportedMemoryPerVcoreMB,omitempty"`
	VCores                       int    `json:"vCores,omitempty"`
}

func isLocationCapabilitiesPath(rp *azurearm.ResourcePath) bool {
	return strings.EqualFold(rp.Provider, providerName) &&
		rp.ResourceGroup == "" &&
		strings.EqualFold(rp.ResourceType, resourceLocations) &&
		rp.ResourceName != "" &&
		strings.EqualFold(rp.SubResource, subCapabilities) &&
		rp.SubResourceName == "" &&
		rp.SubResourceAction == "" &&
		rp.Rest == ""
}

func (h *Handler) serveLocationCapabilities(
	w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath,
) {
	capabilities, ok := h.db.(rdsdriver.PostgresFlexLocationCapabilities)
	if !ok {
		writeUnsupported(w, subCapabilities)
		return
	}

	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	out, err := capabilities.GetLocationCapabilities(r.Context(), rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, armList[armPostgresFlexLocationCapability]{
		Value: []armPostgresFlexLocationCapability{
			toARMPostgresFlexLocationCapability(out, r.URL.Query().Get("api-version")),
		},
	})
}

func toARMPostgresFlexLocationCapability(
	src *rdsdriver.PostgresFlexLocationCapability, apiVersion string,
) armPostgresFlexLocationCapability {
	editions := toARMPostgresFlexEditions(
		src.SupportedServerEditions, src.SupportedServerVersions)
	stringFlags := apiVersion >= firstStringLocationFlagsAPIVersion

	return armPostgresFlexLocationCapability{
		Name:                                 src.Name,
		Status:                               src.Status,
		GeoBackupSupported:                   toARMPostgresFlexLocationFlag(src.GeoBackupSupported, stringFlags),
		ZoneRedundantHaSupported:             toARMPostgresFlexLocationFlag(src.ZoneRedundantHaSupported, stringFlags),
		ZoneRedundantHaAndGeoBackupSupported: toARMPostgresFlexLocationFlag(src.ZoneRedundantHaAndGeoBackupSupported, stringFlags),
		SupportedHAMode:                      append([]string(nil), src.SupportedHAMode...),
		SupportedFeatures:                    toARMPostgresFlexFeatures(src.SupportedFeatures),
		SupportedServerEditions:              editions,
		SupportedFlexibleServerEditions:      editions,
		SupportedServerVersions:              toARMPostgresFlexServerVersions(src.SupportedServerVersions),
	}
}

func toARMPostgresFlexLocationFlag(enabled, asString bool) any {
	if !asString {
		return enabled
	}

	if enabled {
		return locationCapabilityFlagEnabled
	}

	return locationCapabilityFlagDisabled
}

func toARMPostgresFlexFeatures(
	src []rdsdriver.PostgresFlexFeatureCapability,
) []armPostgresFlexFeature {
	features := make([]armPostgresFlexFeature, 0, len(src))
	for i := range src {
		features = append(features, armPostgresFlexFeature{
			Name:   src[i].Name,
			Status: src[i].Status,
		})
	}

	return features
}

func toARMPostgresFlexEditions(
	srcEditions []rdsdriver.PostgresFlexEditionCapability,
	srcVersions []rdsdriver.PostgresFlexServerVersionCapability,
) []armPostgresFlexEdition {
	editions := make([]armPostgresFlexEdition, 0, len(srcEditions))
	for i := range srcEditions {
		editions = append(editions, toARMPostgresFlexEdition(&srcEditions[i], srcVersions))
	}

	return editions
}

func toARMPostgresFlexEdition(
	src *rdsdriver.PostgresFlexEditionCapability,
	srcVersions []rdsdriver.PostgresFlexServerVersionCapability,
) armPostgresFlexEdition {
	skus := toARMPostgresFlexSKUs(src.SupportedServerSKUs)
	versions := make([]armPostgresFlexEditionServerVersion, 0, len(srcVersions))

	for i := range srcVersions {
		versions = append(versions, armPostgresFlexEditionServerVersion{
			Name:            srcVersions[i].Name,
			Status:          srcVersions[i].Status,
			SupportedVcores: toARMPostgresFlexVcores(skus),
		})
	}

	return armPostgresFlexEdition{
		Name:                     src.Name,
		Status:                   src.Status,
		DefaultSKUName:           src.DefaultSKUName,
		SupportedServerSKUs:      skus,
		SupportedStorageEditions: toARMPostgresFlexStorageEditions(src.SupportedStorageEditions),
		SupportedServerVersions:  versions,
	}
}

func toARMPostgresFlexSKUs(src []rdsdriver.PostgresFlexSKUCapability) []armPostgresFlexSKU {
	skus := make([]armPostgresFlexSKU, 0, len(src))
	for i := range src {
		skus = append(skus, armPostgresFlexSKU{
			Name:                      src[i].Name,
			Status:                    src[i].Status,
			VCores:                    src[i].VCores,
			SupportedIOPS:             src[i].SupportedIOPS,
			SupportedMemoryPerVcoreMB: src[i].SupportedMemoryPerVcoreMB,
			SupportedZones:            append([]string(nil), src[i].SupportedZones...),
			SupportedHAMode:           append([]string(nil), src[i].SupportedHAMode...),
		})
	}

	return skus
}

func toARMPostgresFlexStorageEditions(
	src []rdsdriver.PostgresFlexStorageEditionCapability,
) []armPostgresFlexStorageEdition {
	editions := make([]armPostgresFlexStorageEdition, 0, len(src))

	for i := range src {
		storage := make([]armPostgresFlexStorageMB, 0, len(src[i].SupportedStorageMB))

		for j := range src[i].SupportedStorageMB {
			storage = append(storage, toARMPostgresFlexStorageMB(&src[i].SupportedStorageMB[j]))
		}

		editions = append(editions, armPostgresFlexStorageEdition{
			Name:                  src[i].Name,
			Status:                src[i].Status,
			DefaultStorageSizeMB:  src[i].DefaultStorageSizeMB,
			SupportedStorageMB:    storage,
			SupportedStorageMBOld: storage,
		})
	}

	return editions
}

func toARMPostgresFlexServerVersions(
	src []rdsdriver.PostgresFlexServerVersionCapability,
) []armPostgresFlexServerVersion {
	versions := make([]armPostgresFlexServerVersion, 0, len(src))
	for i := range src {
		versions = append(versions, armPostgresFlexServerVersion{
			Name:                       src[i].Name,
			Status:                     src[i].Status,
			SupportedFeatures:          toARMPostgresFlexFeatures(src[i].SupportedFeatures),
			SupportedVersionsToUpgrade: append([]string(nil), src[i].SupportedVersionsToUpgrade...),
		})
	}

	return versions
}

func toARMPostgresFlexStorageMB(
	src *rdsdriver.PostgresFlexStorageMBCapability,
) armPostgresFlexStorageMB {
	tiers := make([]armPostgresFlexIOPSTier, 0, len(src.SupportedIOPSTiers))
	for i := range src.SupportedIOPSTiers {
		tiers = append(tiers, armPostgresFlexIOPSTier{
			Name: src.SupportedIOPSTiers[i].Name,
			IOPS: src.SupportedIOPSTiers[i].IOPS,
		})
	}

	return armPostgresFlexStorageMB{
		Name:                       src.Name,
		Status:                     src.Status,
		SupportedIOPS:              src.SupportedIOPS,
		StorageSizeMB:              src.StorageSizeMB,
		StorageSizeMBOld:           src.StorageSizeMB,
		SupportedMaximumIOPS:       src.SupportedMaximumIOPS,
		MaximumStorageSizeMB:       src.MaximumStorageSizeMB,
		SupportedThroughput:        src.SupportedThroughput,
		SupportedMaximumThroughput: src.SupportedMaximumThroughput,
		DefaultIOPSTier:            src.DefaultIOPSTier,
		SupportedIOPSTiers:         tiers,
	}
}

func toARMPostgresFlexVcores(skus []armPostgresFlexSKU) []armPostgresFlexVcore {
	vcores := make([]armPostgresFlexVcore, 0, len(skus))
	for i := range skus {
		vcores = append(vcores, armPostgresFlexVcore{
			Name:                         skus[i].Name,
			Status:                       skus[i].Status,
			SupportedIOPS:                skus[i].SupportedIOPS,
			SupportedMemoryPerVcoreMBOld: skus[i].SupportedMemoryPerVcoreMB,
			VCores:                       skus[i].VCores,
		})
	}

	return vcores
}
