package sql

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

const locationCapabilitiesPath = "/subscriptions/sub-1/providers/Microsoft.Sql/locations/eastus/capabilities"

type locationCapabilitiesDriver struct {
	rdsdriver.RelationalDB
	requestedLocation string
	err               error
}

func (d *locationCapabilitiesDriver) GetLocationCapabilities(
	_ context.Context, location string,
) (*rdsdriver.LocationCapability, error) {
	d.requestedLocation = location
	if d.err != nil {
		return nil, d.err
	}

	return testLocationCapabilities(), nil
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
			target: locationCapabilitiesPath + "?api-version=2020-11-01-preview&include=supportedEditions",
			want:   true,
		},
		{
			name:   "existing server route",
			target: "/subscriptions/sub-1/providers/Microsoft.Sql/servers/srv1",
			want:   true,
		},
		{
			name:   "resource group scoped",
			target: "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Sql/locations/eastus/capabilities",
			want:   false,
		},
		{
			name:   "location collection",
			target: "/subscriptions/sub-1/providers/Microsoft.Sql/locations",
			want:   false,
		},
		{
			name:   "location without capabilities",
			target: "/subscriptions/sub-1/providers/Microsoft.Sql/locations/eastus",
			want:   false,
		},
		{
			name:   "operation status",
			target: "/subscriptions/sub-1/providers/Microsoft.Sql/locations/eastus/operationStatuses/op-1",
			want:   false,
		},
		{
			name:   "trailing capability segment",
			target: locationCapabilitiesPath + "/extra",
			want:   false,
		},
		{
			name:   "other provider",
			target: "/subscriptions/sub-1/providers/Microsoft.Compute/locations/eastus/capabilities",
			want:   false,
		},
		{
			name:   "other resource type",
			target: "/subscriptions/sub-1/providers/Microsoft.Sql/databases/capabilities",
			want:   false,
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
		var arm *server.ARMType

		if route.Match.ARM != nil {
			arm = route.Match.ARM
		}

		if arm != nil && arm.Namespace == providerName && arm.Type == resourceLocations+"/"+subCapabilities {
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
		locationCapabilitiesPath+"?api-version=2020-11-01-preview&include=supportedEditions",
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

	var got armLocationCapabilities
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if got.Name != "East US" || got.Status != "Available" {
		t.Fatalf("location capability = %+v", got)
	}

	if len(got.SupportedServerVersions) != 1 ||
		len(got.SupportedServerVersions[0].SupportedEditions) != 1 {
		t.Fatalf("capability nesting not rendered: %+v", got)
	}

	edition := got.SupportedServerVersions[0].SupportedEditions[0]
	if !edition.ZoneRedundant || len(edition.SupportedServiceLevelObjectives) != 1 {
		t.Fatalf("edition capability = %+v", edition)
	}

	objective := edition.SupportedServiceLevelObjectives[0]
	if objective.Name != "GP_Gen5_4" ||
		objective.ComputeModel != "Provisioned" ||
		objective.PerformanceLevel == nil ||
		objective.PerformanceLevel.Value != 4 ||
		objective.PerformanceLevel.Unit != "VCores" ||
		objective.SKU == nil ||
		objective.SKU.Name != "GP_Gen5" ||
		objective.SKU.Tier != "GeneralPurpose" ||
		objective.SKU.Family != "Gen5" ||
		objective.SKU.Capacity != 4 ||
		!objective.ZoneRedundant {
		t.Fatalf("service objective capability = %+v", objective)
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
		"/subscriptions/sub-1/providers/Microsoft.Sql/locations/marswest/capabilities",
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

func testLocationCapabilities() *rdsdriver.LocationCapability {
	return &rdsdriver.LocationCapability{
		Name:   "East US",
		Status: "Available",
		SupportedServerVersions: []rdsdriver.ServerVersionCapability{{
			Name:   "12.0",
			Status: "Default",
			SupportedEditions: []rdsdriver.EditionCapability{{
				Name:          "GeneralPurpose",
				Status:        "Available",
				ZoneRedundant: true,
				SupportedServiceLevelObjectives: []rdsdriver.ServiceObjectiveCapability{{
					Name:         "GP_Gen5_4",
					Status:       "Available",
					ComputeModel: "Provisioned",
					PerformanceLevel: rdsdriver.PerformanceLevelCapability{
						Value: 4,
						Unit:  "VCores",
					},
					SKU: rdsdriver.SKUCapability{
						Name:     "GP_Gen5",
						Tier:     "GeneralPurpose",
						Family:   "Gen5",
						Capacity: 4,
					},
					ZoneRedundant: true,
				}},
			}},
		}},
	}
}
