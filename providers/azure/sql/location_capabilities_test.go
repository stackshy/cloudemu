package sql

import (
	"context"
	"fmt"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

func TestGetLocationCapabilitiesCatalog(t *testing.T) {
	var capabilities rdsdriver.LocationCapabilities = newTestMock()

	got, err := capabilities.GetLocationCapabilities(context.Background(), "eastus")
	requireNoError(t, err)

	assertEqual(t, "East US", got.Name)
	assertEqual(t, "Available", got.Status)
	if len(got.SupportedServerVersions) == 0 {
		t.Fatal("expected at least one server version capability")
	}

	version := got.SupportedServerVersions[0]
	assertEqual(t, "12.0", version.Name)
	assertEqual(t, "Default", version.Status)

	generalPurpose := requireEdition(t, got, "GeneralPurpose")
	assertEqual(t, true, generalPurpose.ZoneRedundant)

	premium := requireEdition(t, got, "Premium")
	assertEqual(t, true, premium.ZoneRedundant)

	objective := requireObjective(t, got, "GeneralPurpose", "GP_Gen5_4")
	assertEqual(t, "Available", objective.Status)
	assertEqual(t, "Provisioned", objective.ComputeModel)
	assertEqual(t, float64(4), objective.PerformanceLevel.Value)
	assertEqual(t, "VCores", objective.PerformanceLevel.Unit)
	assertEqual(t, "GP_Gen5", objective.SKU.Name)
	assertEqual(t, "GeneralPurpose", objective.SKU.Tier)
	assertEqual(t, "Gen5", objective.SKU.Family)
	assertEqual(t, 4, objective.SKU.Capacity)
	assertEqual(t, true, objective.ZoneRedundant)

	for _, capacity := range []int{
		2, 4, 6, 8, 10, 12, 14, 16, 18, 20, 24, 32, 40, 80, 128,
	} {
		objective := requireObjective(t, got, "GeneralPurpose", fmt.Sprintf("GP_Gen5_%d", capacity))
		assertEqual(t, capacity, objective.SKU.Capacity)
		assertEqual(t, float64(capacity), objective.PerformanceLevel.Value)
		assertEqual(t, "Provisioned", objective.ComputeModel)
		assertEqual(t, "Available", objective.Status)
	}

	for _, capacity := range []int{
		1, 2, 4, 6, 8, 10, 12, 14, 16, 18, 20, 24, 32, 40, 80,
	} {
		objective := requireObjective(t, got, "GeneralPurpose", fmt.Sprintf("GP_S_Gen5_%d", capacity))
		assertEqual(t, capacity, objective.SKU.Capacity)
		assertEqual(t, "GP_S_Gen5", objective.SKU.Name)
		assertEqual(t, "Serverless", objective.ComputeModel)
		assertEqual(t, "Available", objective.Status)
		assertEqual(t, true, objective.ZoneRedundant)
	}

	for _, capacity := range []int{
		2, 4, 6, 8, 10, 12, 14, 16, 18, 20, 24, 32, 40, 80, 128,
	} {
		bc := requireObjective(t, got, "BusinessCritical", fmt.Sprintf("BC_Gen5_%d", capacity))
		assertEqual(t, "BusinessCritical", bc.SKU.Tier)
		assertEqual(t, capacity, bc.SKU.Capacity)
		assertEqual(t, true, bc.ZoneRedundant)
	}

	for _, capacity := range []int{
		2, 4, 6, 8, 10, 12, 14, 16, 18, 20, 24, 32, 40, 80,
	} {
		hs := requireObjective(t, got, "Hyperscale", fmt.Sprintf("HS_Gen5_%d", capacity))
		assertEqual(t, "Hyperscale", hs.SKU.Tier)
		assertEqual(t, capacity, hs.SKU.Capacity)
		assertEqual(t, "Provisioned", hs.ComputeModel)
		assertEqual(t, true, hs.ZoneRedundant)

		hsServerless := requireObjective(t, got, "Hyperscale", fmt.Sprintf("HS_S_Gen5_%d", capacity))
		assertEqual(t, "Hyperscale", hsServerless.SKU.Tier)
		assertEqual(t, capacity, hsServerless.SKU.Capacity)
		assertEqual(t, "HS_S_Gen5", hsServerless.SKU.Name)
		assertEqual(t, "Serverless", hsServerless.ComputeModel)
		assertEqual(t, "Available", hsServerless.Status)
		assertEqual(t, true, hsServerless.ZoneRedundant)
	}

	defaultHyperscale := requireObjective(t, got, "Hyperscale", "HS_Gen5_2")
	assertEqual(t, "Default", defaultHyperscale.Status)
	assertEqual(t, "Available", requireObjective(t, got, "Hyperscale", "HS_Gen5_4").Status)
	assertEqual(t, "Available", requireObjective(t, got, "Hyperscale", "HS_S_Gen5_2").Status)

	for _, capacity := range []int{1, 2, 4, 6, 11, 15} {
		premium := requireObjective(t, got, "Premium", fmt.Sprintf("P%d", capacity))
		assertEqual(t, true, premium.ZoneRedundant)
	}
}

func TestGetLocationCapabilitiesDTUEditions(t *testing.T) {
	capabilities := newTestMock()
	got, err := capabilities.GetLocationCapabilities(context.Background(), "westus2")
	requireNoError(t, err)

	tests := []struct {
		edition       string
		objective     string
		dtu           int
		zoneRedundant bool
	}{
		{edition: "Basic", objective: "Basic", dtu: 5, zoneRedundant: false},
		{edition: "Standard", objective: "S0", dtu: 10, zoneRedundant: false},
		{edition: "Standard", objective: "S9", dtu: 1600, zoneRedundant: false},
		{edition: "Standard", objective: "S12", dtu: 3000, zoneRedundant: false},
		{edition: "Premium", objective: "P1", dtu: 125, zoneRedundant: true},
		{edition: "Premium", objective: "P11", dtu: 1750, zoneRedundant: true},
		{edition: "Premium", objective: "P15", dtu: 4000, zoneRedundant: true},
	}

	for _, tc := range tests {
		edition := requireEdition(t, got, tc.edition)
		assertEqual(t, tc.zoneRedundant, edition.ZoneRedundant)

		objective := requireObjective(t, got, tc.edition, tc.objective)
		assertEqual(t, float64(tc.dtu), objective.PerformanceLevel.Value)
		assertEqual(t, "DTU", objective.PerformanceLevel.Unit)
		assertEqual(t, tc.objective, objective.SKU.Name)
		assertEqual(t, tc.dtu, objective.SKU.Capacity)
		assertEqual(t, "", objective.SKU.Family)
		assertEqual(t, tc.zoneRedundant, objective.ZoneRedundant)
	}
}

func TestGetLocationCapabilitiesZoneRedundancyByRegion(t *testing.T) {
	capabilities := newTestMock()
	ctx := context.Background()

	withoutZones, err := capabilities.GetLocationCapabilities(ctx, "westus")
	requireNoError(t, err)

	for _, editionName := range []string{
		"Basic", "Standard", "Premium", "GeneralPurpose", "BusinessCritical", "Hyperscale",
	} {
		edition := requireEdition(t, withoutZones, editionName)
		assertEqual(t, false, edition.ZoneRedundant)

		for i := range edition.SupportedServiceLevelObjectives {
			assertEqual(t, false, edition.SupportedServiceLevelObjectives[i].ZoneRedundant)
		}
	}
}

func TestGetLocationCapabilitiesReturnsFreshCatalog(t *testing.T) {
	capabilities := newTestMock()
	ctx := context.Background()

	first, err := capabilities.GetLocationCapabilities(ctx, "eastus")
	requireNoError(t, err)

	first.Name = "tampered"
	first.Status = "Unavailable"
	first.SupportedServerVersions[0].Status = "tampered"
	first.SupportedServerVersions[0].SupportedEditions[0].Name = "tampered"
	first.SupportedServerVersions[0].SupportedEditions[0].
		SupportedServiceLevelObjectives[0].Name = "tampered"

	second, err := capabilities.GetLocationCapabilities(ctx, "eastus")
	requireNoError(t, err)

	assertEqual(t, "East US", second.Name)
	assertEqual(t, "Available", second.Status)
	assertEqual(t, "Default", second.SupportedServerVersions[0].Status)
	assertEqual(t, "Basic", second.SupportedServerVersions[0].SupportedEditions[0].Name)
	requireObjective(t, second, "Basic", "Basic")
}

func TestGetLocationCapabilitiesLocationHandling(t *testing.T) {
	capabilities := newTestMock()
	ctx := context.Background()

	if _, err := capabilities.GetLocationCapabilities(ctx, ""); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("empty location: got %v, want InvalidArgument", err)
	}

	if _, err := capabilities.GetLocationCapabilities(ctx, "marswest"); !cerrors.IsInvalidArgument(err) ||
		cerrors.ReasonOf(err) != reasonInvalidLocation {
		t.Fatalf("invalid location: got %v, want InvalidArgument with reason InvalidLocation", err)
	}

	got, err := capabilities.GetLocationCapabilities(ctx, "East US")
	requireNoError(t, err)
	assertEqual(t, "East US", got.Name)
	requireObjective(t, got, "GeneralPurpose", "GP_Gen5_4")
}

func requireEdition(
	t *testing.T, capabilities *rdsdriver.LocationCapability, name string,
) rdsdriver.EditionCapability {
	t.Helper()

	for i := range capabilities.SupportedServerVersions {
		version := &capabilities.SupportedServerVersions[i]
		for j := range version.SupportedEditions {
			if version.SupportedEditions[j].Name == name {
				return version.SupportedEditions[j]
			}
		}
	}

	t.Fatalf("edition %q not found", name)

	return rdsdriver.EditionCapability{}
}

func requireObjective(
	t *testing.T, capabilities *rdsdriver.LocationCapability, editionName, objectiveName string,
) rdsdriver.ServiceObjectiveCapability {
	t.Helper()

	for i := range capabilities.SupportedServerVersions {
		version := &capabilities.SupportedServerVersions[i]
		for j := range version.SupportedEditions {
			edition := &version.SupportedEditions[j]
			if edition.Name != editionName {
				continue
			}

			for k := range edition.SupportedServiceLevelObjectives {
				objective := &edition.SupportedServiceLevelObjectives[k]
				if objective.Name == objectiveName {
					return *objective
				}
			}
		}
	}

	t.Fatalf("service objective %q not found in edition %q", objectiveName, editionName)

	return rdsdriver.ServiceObjectiveCapability{}
}
