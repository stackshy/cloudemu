package postgresflex

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

const locationCapabilitiesPath = "/subscriptions/sub-1/providers/Microsoft.DBforPostgreSQL/locations/eastus/capabilities"

type locationCapabilitiesDriver struct {
	rdsdriver.RelationalDB
	requestedLocation string
	err               error
}

func (d *locationCapabilitiesDriver) GetLocationCapabilities(
	_ context.Context, location string,
) (*rdsdriver.PostgresFlexLocationCapability, error) {
	d.requestedLocation = location
	if d.err != nil {
		return nil, d.err
	}

	return testPostgresFlexLocationCapabilities(), nil
}

type unsupportedLocationCapabilitiesDriver struct {
	rdsdriver.RelationalDB
}

func TestClaimsLocationCapabilities(t *testing.T) {
	handler := &Handler{}

	tests := []struct {
		name   string
		target string
		want   bool
	}{
		{
			name:   "exact capabilities path",
			target: locationCapabilitiesPath,
			want:   true,
		},
		{
			name:   "query parameters",
			target: locationCapabilitiesPath + "?api-version=2021-06-01",
			want:   true,
		},
		{
			name:   "case-insensitive capabilities path",
			target: "/subscriptions/sub-1/providers/microsoft.dbforpostgresql/LOCATIONS/eastus/CAPABILITIES",
			want:   true,
		},
		{
			name:   "existing server route",
			target: "/subscriptions/sub-1/providers/Microsoft.DBforPostgreSQL/flexibleServers/srv1",
			want:   true,
		},
		{
			name:   "resource group scoped",
			target: "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.DBforPostgreSQL/locations/eastus/capabilities",
			want:   false,
		},
		{
			name:   "location collection",
			target: "/subscriptions/sub-1/providers/Microsoft.DBforPostgreSQL/locations",
			want:   false,
		},
		{
			name:   "location without capabilities",
			target: "/subscriptions/sub-1/providers/Microsoft.DBforPostgreSQL/locations/eastus",
			want:   false,
		},
		{
			name:   "operation status",
			target: "/subscriptions/sub-1/providers/Microsoft.DBforPostgreSQL/locations/eastus/operationStatuses/op-1",
			want:   false,
		},
		{
			name:   "trailing capability segment",
			target: locationCapabilitiesPath + "/extra",
			want:   false,
		},
		{
			name:   "other provider",
			target: "/subscriptions/sub-1/providers/Microsoft.Sql/locations/eastus/capabilities",
			want:   false,
		},
		{
			name:   "flexible server named capabilities",
			target: "/subscriptions/sub-1/providers/Microsoft.DBforPostgreSQL/flexibleServers/capabilities",
			want:   true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.target, nil)
			if got := handler.claims(req); got != tc.want {
				t.Fatalf("claims(%q) = %v, want %v", tc.target, got, tc.want)
			}
		})
	}
}

func TestRoutesIncludeLocationCapabilities(t *testing.T) {
	for _, route := range (&Handler{}).Routes() {
		if route.Match.ARM != nil &&
			route.Match.ARM.Namespace == providerName &&
			route.Match.ARM.Type == resourceLocations+"/"+subCapabilities {
			return
		}
	}

	t.Fatal("locations/capabilities ARM route not declared")
}

func TestServeLocationCapabilities(t *testing.T) {
	driver := &locationCapabilitiesDriver{}
	handler := New(driver)

	req := httptest.NewRequest(
		http.MethodGet,
		locationCapabilitiesPath+"?api-version=2021-06-01",
		nil,
	)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	if driver.requestedLocation != "eastus" {
		t.Fatalf("requested location = %q, want eastus", driver.requestedLocation)
	}

	var got locationCapabilitiesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if len(got.Value) != 1 {
		t.Fatalf("got %d capabilities, want 1", len(got.Value))
	}

	capability := got.Value[0]
	if capability.Name != "FlexibleServerCapabilities" || capability.Status != "Available" {
		t.Fatalf("location capability = %+v", capability)
	}
	if !capability.GeoBackupSupported ||
		!capability.ZoneRedundantHaSupported ||
		!capability.ZoneRedundantHaAndGeoBackupSupported {
		t.Fatalf("location flags = %+v", capability)
	}
	if len(capability.SupportedHAMode) != 2 {
		t.Fatalf("supported HA modes = %v", capability.SupportedHAMode)
	}
	if len(capability.SupportedFeatures) != 1 ||
		capability.SupportedFeatures[0].Name != "OfferRestricted" ||
		capability.SupportedFeatures[0].Status != "Disabled" {
		t.Fatalf("supported features = %+v", capability.SupportedFeatures)
	}

	if len(capability.SupportedServerEditions) != 1 ||
		len(capability.SupportedFlexibleServerEditions) != 1 {
		t.Fatalf("modern editions = %+v legacy editions = %+v",
			capability.SupportedServerEditions, capability.SupportedFlexibleServerEditions)
	}

	modern := capability.SupportedServerEditions[0]
	legacy := capability.SupportedFlexibleServerEditions[0]
	if modern.Name != "Burstable" || legacy.Name != "Burstable" {
		t.Fatalf("edition names: modern=%q legacy=%q", modern.Name, legacy.Name)
	}
	if modern.DefaultSKUName != "Standard_B1ms" {
		t.Fatalf("default SKU = %q", modern.DefaultSKUName)
	}
	if len(modern.SupportedServerSKUs) != 1 {
		t.Fatalf("modern SKUs = %+v", modern.SupportedServerSKUs)
	}

	sku := modern.SupportedServerSKUs[0]
	if sku.Name != "Standard_B1ms" ||
		sku.VCores != 1 ||
		sku.SupportedMemoryPerVcoreMB != 2048 ||
		sku.SupportedIOPS != 3750 ||
		len(sku.SupportedZones) != 3 {
		t.Fatalf("modern SKU = %+v", sku)
	}

	if len(modern.SupportedStorageEditions) != 1 {
		t.Fatalf("modern storage editions = %+v", modern.SupportedStorageEditions)
	}

	storageEdition := modern.SupportedStorageEditions[0]
	if storageEdition.Name != "ManagedDisk" ||
		storageEdition.DefaultStorageSizeMB != 32768 ||
		len(storageEdition.SupportedStorageMB) != 1 ||
		len(storageEdition.SupportedStorageMBOld) != 1 {
		t.Fatalf("modern storage edition = %+v", storageEdition)
	}

	storage := storageEdition.SupportedStorageMBOld[0]
	if storage.Name != "32768" ||
		storage.StorageSizeMB != 32768 ||
		storage.StorageSizeMBOld != 32768 ||
		storage.SupportedIOPS != 3750 ||
		storage.DefaultIOPSTier != "P15" ||
		len(storage.SupportedIOPSTiers) != 2 {
		t.Fatalf("legacy storage capability = %+v", storage)
	}

	if len(legacy.SupportedServerVersions) != 1 {
		t.Fatalf("legacy edition versions = %+v", legacy.SupportedServerVersions)
	}

	legacyVersion := legacy.SupportedServerVersions[0]
	if legacyVersion.Name != "16" || len(legacyVersion.SupportedVcores) != 1 {
		t.Fatalf("legacy version = %+v", legacyVersion)
	}

	vcore := legacyVersion.SupportedVcores[0]
	if vcore.Name != "Standard_B1ms" ||
		vcore.VCores != 1 ||
		vcore.SupportedMemoryPerVcoreMBOld != 2048 ||
		vcore.SupportedIOPS != 3750 {
		t.Fatalf("legacy vCore = %+v", vcore)
	}

	if len(capability.SupportedServerVersions) != 1 ||
		capability.SupportedServerVersions[0].Name != "16" ||
		len(capability.SupportedServerVersions[0].SupportedVersionsToUpgrade) != 2 {
		t.Fatalf("modern versions = %+v", capability.SupportedServerVersions)
	}
}

func TestServeLocationCapabilitiesCaseInsensitivePath(t *testing.T) {
	driver := &locationCapabilitiesDriver{}
	handler := New(driver)

	req := httptest.NewRequest(
		http.MethodGet,
		"/subscriptions/sub-1/providers/microsoft.dbforpostgresql/LOCATIONS/eastus/CAPABILITIES",
		nil,
	)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if driver.requestedLocation != "eastus" {
		t.Fatalf("requested location = %q, want eastus", driver.requestedLocation)
	}
}

func TestServeLocationCapabilitiesFlagTypes(t *testing.T) {
	tests := []struct {
		apiVersion string
		wantString bool
	}{
		{apiVersion: "2021-06-01"},
		{apiVersion: "2022-12-01"},
		{apiVersion: "2023-03-01-preview", wantString: true},
		{apiVersion: "2023-12-01-preview", wantString: true},
		{apiVersion: "2024-08-01", wantString: true},
		{apiVersion: "2025-08-01", wantString: true},
	}

	fields := []string{
		"geoBackupSupported",
		"zoneRedundantHaSupported",
		"zoneRedundantHaAndGeoBackupSupported",
	}

	for _, tc := range tests {
		t.Run(tc.apiVersion, func(t *testing.T) {
			handler := New(&locationCapabilitiesDriver{})
			req := httptest.NewRequest(
				http.MethodGet,
				locationCapabilitiesPath+"?api-version="+tc.apiVersion,
				nil,
			)
			rec := httptest.NewRecorder()

			handler.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
			}

			var got struct {
				Value []map[string]json.RawMessage `json:"value"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if len(got.Value) != 1 {
				t.Fatalf("got %d capabilities, want 1", len(got.Value))
			}

			for _, field := range fields {
				raw := got.Value[0][field]
				if tc.wantString {
					var value string
					if err := json.Unmarshal(raw, &value); err != nil {
						t.Fatalf("%s = %s, want string: %v", field, raw, err)
					}
					if value != "Enabled" {
						t.Fatalf("%s = %q, want Enabled", field, value)
					}

					continue
				}

				var value bool
				if err := json.Unmarshal(raw, &value); err != nil {
					t.Fatalf("%s = %s, want boolean: %v", field, raw, err)
				}
				if !value {
					t.Fatalf("%s = %v, want true", field, value)
				}
			}
		})
	}
}

func TestARMPostgresFlexStorageMBPreservesProviderName(t *testing.T) {
	got := toARMPostgresFlexStorageMB(&rdsdriver.PostgresFlexStorageMBCapability{
		StorageSizeMB: 32768,
	})

	if got.Name != "" {
		t.Fatalf("storage name = %q, want empty provider-supplied name", got.Name)
	}
}

func TestServeLocationCapabilitiesMethodNotAllowed(t *testing.T) {
	handler := New(&locationCapabilitiesDriver{})
	req := httptest.NewRequest(http.MethodPost, locationCapabilitiesPath, strings.NewReader("{}"))
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "MethodNotAllowed") {
		t.Fatalf("body = %s, want MethodNotAllowed", rec.Body.String())
	}
}

func TestServeLocationCapabilitiesInvalidLocation(t *testing.T) {
	driver := &locationCapabilitiesDriver{err: cerrors.NewReason(cerrors.InvalidArgument,
		azurearm.ReasonInvalidLocation, "An invalid location was specified.")}
	handler := New(driver)
	req := httptest.NewRequest(
		http.MethodGet,
		"/subscriptions/sub-1/providers/Microsoft.DBforPostgreSQL/locations/marswest/capabilities",
		nil,
	)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"code":"InvalidLocation"`) {
		t.Fatalf("body = %s, want InvalidLocation", rec.Body.String())
	}
}

func TestServeLocationCapabilitiesUnsupportedDriver(t *testing.T) {
	handler := New(&unsupportedLocationCapabilitiesDriver{})
	req := httptest.NewRequest(http.MethodGet, locationCapabilitiesPath, nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "OperationNotSupported") {
		t.Fatalf("body = %s, want OperationNotSupported", rec.Body.String())
	}
}

type locationCapabilitiesResponse struct {
	Value []locationCapabilityWire `json:"value"`
}

type locationCapabilityWire struct {
	Name                                 string                    `json:"name"`
	Status                               string                    `json:"status"`
	GeoBackupSupported                   bool                      `json:"geoBackupSupported"`
	ZoneRedundantHaSupported             bool                      `json:"zoneRedundantHaSupported"`
	ZoneRedundantHaAndGeoBackupSupported bool                      `json:"zoneRedundantHaAndGeoBackupSupported"`
	SupportedHAMode                      []string                  `json:"supportedHAMode"`
	SupportedFeatures                    []featureCapabilityWire   `json:"supportedFeatures"`
	SupportedServerEditions              []editionCapabilityWire   `json:"supportedServerEditions"`
	SupportedFlexibleServerEditions      []editionCapabilityWire   `json:"supportedFlexibleServerEditions"`
	SupportedServerVersions              []serverVersionCapability `json:"supportedServerVersions"`
}

type featureCapabilityWire struct {
	Name   string `json:"name"`
	Status string `json:"status"`
}

type editionCapabilityWire struct {
	Name                     string                     `json:"name"`
	Status                   string                     `json:"status"`
	DefaultSKUName           string                     `json:"defaultSkuName"`
	SupportedServerSKUs      []skuCapabilityWire        `json:"supportedServerSkus"`
	SupportedStorageEditions []storageEditionWire       `json:"supportedStorageEditions"`
	SupportedServerVersions  []editionServerVersionWire `json:"supportedServerVersions"`
}

type skuCapabilityWire struct {
	Name                      string   `json:"name"`
	Status                    string   `json:"status"`
	VCores                    int      `json:"vCores"`
	SupportedIOPS             int      `json:"supportedIops"`
	SupportedMemoryPerVcoreMB int      `json:"supportedMemoryPerVcoreMb"`
	SupportedZones            []string `json:"supportedZones"`
}

type storageEditionWire struct {
	Name                  string                  `json:"name"`
	Status                string                  `json:"status"`
	DefaultStorageSizeMB  int                     `json:"defaultStorageSizeMb"`
	SupportedStorageMB    []storageCapabilityWire `json:"supportedStorageMb"`
	SupportedStorageMBOld []storageCapabilityWire `json:"supportedStorageMB"`
}

type storageCapabilityWire struct {
	Name               string         `json:"name"`
	Status             string         `json:"status"`
	StorageSizeMB      int            `json:"storageSizeMb"`
	StorageSizeMBOld   int            `json:"storageSizeMB"`
	SupportedIOPS      int            `json:"supportedIops"`
	DefaultIOPSTier    string         `json:"defaultIopsTier"`
	SupportedIOPSTiers []iopsTierWire `json:"supportedIopsTiers"`
}

type iopsTierWire struct {
	Name string `json:"name"`
	IOPS int    `json:"iops"`
}

type editionServerVersionWire struct {
	Name            string            `json:"name"`
	Status          string            `json:"status"`
	SupportedVcores []vcoreCapability `json:"supportedVcores"`
}

type vcoreCapability struct {
	Name                         string `json:"name"`
	Status                       string `json:"status"`
	VCores                       int    `json:"vCores"`
	SupportedIOPS                int    `json:"supportedIops"`
	SupportedMemoryPerVcoreMBOld int    `json:"supportedMemoryPerVcoreMB"`
}

type serverVersionCapability struct {
	Name                       string                  `json:"name"`
	Status                     string                  `json:"status"`
	SupportedFeatures          []featureCapabilityWire `json:"supportedFeatures"`
	SupportedVersionsToUpgrade []string                `json:"supportedVersionsToUpgrade"`
}

func testPostgresFlexLocationCapabilities() *rdsdriver.PostgresFlexLocationCapability {
	return &rdsdriver.PostgresFlexLocationCapability{
		Name:                                 "FlexibleServerCapabilities",
		Status:                               "Available",
		GeoBackupSupported:                   true,
		ZoneRedundantHaSupported:             true,
		ZoneRedundantHaAndGeoBackupSupported: true,
		SupportedHAMode: []string{
			rdsdriver.HAModeSameZone,
			rdsdriver.HAModeZoneRedundant,
		},
		SupportedFeatures: []rdsdriver.PostgresFlexFeatureCapability{{
			Name:   "OfferRestricted",
			Status: "Disabled",
		}},
		SupportedServerEditions: []rdsdriver.PostgresFlexEditionCapability{{
			Name:           "Burstable",
			Status:         "Available",
			DefaultSKUName: "Standard_B1ms",
			SupportedServerSKUs: []rdsdriver.PostgresFlexSKUCapability{{
				Name:                      "Standard_B1ms",
				Status:                    "Available",
				VCores:                    1,
				SupportedIOPS:             3750,
				SupportedMemoryPerVcoreMB: 2048,
				SupportedZones:            []string{"1", "2", "3"},
				SupportedHAMode: []string{
					rdsdriver.HAModeSameZone,
					rdsdriver.HAModeZoneRedundant,
				},
			}},
			SupportedStorageEditions: []rdsdriver.PostgresFlexStorageEditionCapability{{
				Name:                 "ManagedDisk",
				Status:               "Available",
				DefaultStorageSizeMB: 32768,
				SupportedStorageMB: []rdsdriver.PostgresFlexStorageMBCapability{{
					Name:            "32768",
					Status:          "Available",
					StorageSizeMB:   32768,
					SupportedIOPS:   3750,
					DefaultIOPSTier: "P15",
					SupportedIOPSTiers: []rdsdriver.PostgresFlexIOPSTierCapability{
						{Name: "P10", IOPS: 2000},
						{Name: "P15", IOPS: 3750},
					},
				}},
			}},
		}},
		SupportedServerVersions: []rdsdriver.PostgresFlexServerVersionCapability{{
			Name:   "16",
			Status: "Default",
			SupportedFeatures: []rdsdriver.PostgresFlexFeatureCapability{{
				Name:   "OfferRestricted",
				Status: "Disabled",
			}},
			SupportedVersionsToUpgrade: []string{"17", "18"},
		}},
	}
}
