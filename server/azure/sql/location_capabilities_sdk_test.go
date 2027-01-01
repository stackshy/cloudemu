package sql_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/sql/armsql"
)

func TestSDKAzureSQLLocationCapabilitiesResolveDatabaseSKU(t *testing.T) {
	ctx := context.Background()
	cf := newFactory(t)
	capabilities := cf.NewCapabilitiesClient()

	resp, err := capabilities.ListByLocation(ctx, "eastus",
		&armsql.CapabilitiesClientListByLocationOptions{
			Include: to.Ptr(armsql.CapabilityGroupSupportedEditions),
		})
	if err != nil {
		t.Fatalf("ListByLocation: %v", err)
	}

	location := resp.LocationCapabilities
	if location.Name == nil || *location.Name != "East US" {
		t.Fatalf("location name = %v, want East US", location.Name)
	}

	if location.Status == nil || *location.Status != armsql.CapabilityStatusAvailable {
		t.Fatalf("location status = %v, want Available", location.Status)
	}

	var selected *armsql.ServiceObjectiveCapability
	var capacity6 *armsql.ServiceObjectiveCapability
	var capacity80 *armsql.ServiceObjectiveCapability
	var defaultHyperscale *armsql.ServiceObjectiveCapability

	for _, version := range location.SupportedServerVersions {
		if version.Name == nil || *version.Name != "12.0" {
			continue
		}

		for _, edition := range version.SupportedEditions {
			for _, objective := range edition.SupportedServiceLevelObjectives {
				if edition.Name != nil && *edition.Name == "GeneralPurpose" {
					if objective.ComputeModel != nil && *objective.ComputeModel == "Provisioned" &&
						objective.SKU != nil &&
						objective.SKU.Family != nil && *objective.SKU.Family == "Gen5" &&
						objective.SKU.Capacity != nil && *objective.SKU.Capacity == 4 {
						selected = objective
					}

					if objective.Name != nil && *objective.Name == "GP_Gen5_6" {
						capacity6 = objective
					}

					if objective.Name != nil && *objective.Name == "GP_Gen5_80" {
						capacity80 = objective
					}
				}

				if objective.Name != nil && *objective.Name == "HS_Gen5_2" {
					defaultHyperscale = objective
				}
			}
		}
	}

	if selected == nil {
		t.Fatal("GeneralPurpose Gen5 capacity 4 service objective not found")
	}

	if capacity6 == nil || capacity6.SKU == nil || capacity6.SKU.Capacity == nil ||
		*capacity6.SKU.Capacity != 6 || capacity6.PerformanceLevel == nil ||
		capacity6.PerformanceLevel.Value == nil || *capacity6.PerformanceLevel.Value != 6 {
		t.Fatalf("GeneralPurpose Gen5 capacity 6 service objective = %+v", capacity6)
	}

	if capacity80 == nil || capacity80.SKU == nil || capacity80.SKU.Capacity == nil ||
		*capacity80.SKU.Capacity != 80 || capacity80.PerformanceLevel == nil ||
		capacity80.PerformanceLevel.Value == nil || *capacity80.PerformanceLevel.Value != 80 {
		t.Fatalf("GeneralPurpose Gen5 capacity 80 service objective = %+v", capacity80)
	}

	if defaultHyperscale == nil ||
		defaultHyperscale.Status == nil ||
		*defaultHyperscale.Status != armsql.CapabilityStatusDefault {
		t.Fatalf("default Hyperscale service objective = %+v", defaultHyperscale)
	}

	if selected.Name == nil || *selected.Name != "GP_Gen5_4" {
		t.Fatalf("service objective name = %v, want GP_Gen5_4", selected.Name)
	}

	if selected.PerformanceLevel == nil ||
		selected.PerformanceLevel.Unit == nil ||
		*selected.PerformanceLevel.Unit != armsql.PerformanceLevelUnitVCores ||
		selected.PerformanceLevel.Value == nil ||
		*selected.PerformanceLevel.Value != 4 {
		t.Fatalf("performance level = %+v", selected.PerformanceLevel)
	}

	if selected.SKU.Name == nil || *selected.SKU.Name != "GP_Gen5" ||
		selected.SKU.Tier == nil || *selected.SKU.Tier != "GeneralPurpose" {
		t.Fatalf("resolved SKU = %+v", selected.SKU)
	}

	servers := cf.NewServersClient()
	createServer(ctx, t, servers, "cap-srv")

	dbs := cf.NewDatabasesClient()
	createDB(ctx, t, dbs, "cap-srv", "cap-db", &armsql.SKU{
		Name:     capacity6.Name,
		Tier:     selected.SKU.Tier,
		Family:   selected.SKU.Family,
		Capacity: capacity6.SKU.Capacity,
	})

	got, err := dbs.Get(ctx, "rg-1", "cap-srv", "cap-db", nil)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	assertSKU(t, got.Database.SKU, "GeneralPurpose", "Gen5", 6)
	if got.Database.Properties == nil ||
		got.Database.Properties.CurrentServiceObjectiveName == nil ||
		*got.Database.Properties.CurrentServiceObjectiveName != "GP_Gen5_6" {
		t.Fatalf("database properties = %+v", got.Database.Properties)
	}
}

func TestSDKAzureSQLLocationCapabilitiesRejectInvalidLocation(t *testing.T) {
	ctx := context.Background()
	capabilities := newFactory(t).NewCapabilitiesClient()

	_, err := capabilities.ListByLocation(ctx, "marswest", nil)

	var responseErr *azcore.ResponseError
	if !errors.As(err, &responseErr) {
		t.Fatalf("ListByLocation: got %T %v, want *azcore.ResponseError", err, err)
	}

	if responseErr.StatusCode != http.StatusBadRequest || responseErr.ErrorCode != "InvalidLocation" {
		t.Fatalf("ListByLocation: got HTTP %d %q, want 400 InvalidLocation",
			responseErr.StatusCode, responseErr.ErrorCode)
	}
}
