package sql

import (
	"context"
	"fmt"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

const (
	capabilityStatusAvailable = "Available"
	capabilityStatusDefault   = "Default"

	computeModelProvisioned = "Provisioned"
	computeModelServerless  = "Serverless"

	capabilityFamilyGen5 = "Gen5"

	performanceUnitDTU    = "DTU"
	performanceUnitVCores = "VCores"
)

// GetLocationCapabilities returns the Microsoft.Sql editions and service
// objectives the mock offers in location. The mock does not region-gate the
// catalog: every non-empty location receives the same deterministic catalog
// with the requested location echoed in Name. Each call returns a fresh value
// so callers can safely mutate their result.
func (*Mock) GetLocationCapabilities(
	_ context.Context, location string,
) (*rdsdriver.LocationCapability, error) {
	if location == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "location is required")
	}

	return &rdsdriver.LocationCapability{
		Name:   location,
		Status: capabilityStatusAvailable,
		SupportedServerVersions: []rdsdriver.ServerVersionCapability{{
			Name:   "12.0",
			Status: capabilityStatusDefault,
			SupportedEditions: []rdsdriver.EditionCapability{
				newEditionCapability("Basic", false, dtuObjectives("Basic",
					dtuCapacity{name: "Basic", value: 5},
				)),
				newEditionCapability("Standard", false, dtuObjectives("Standard",
					dtuCapacity{name: "S0", value: 10},
					dtuCapacity{name: "S1", value: 20},
					dtuCapacity{name: "S2", value: 50},
					dtuCapacity{name: "S3", value: 100},
					dtuCapacity{name: "S4", value: 200},
					dtuCapacity{name: "S6", value: 400},
					dtuCapacity{name: "S7", value: 800},
					dtuCapacity{name: "S12", value: 1600},
				)),
				newEditionCapability("Premium", false, dtuObjectives("Premium",
					dtuCapacity{name: "P1", value: 125},
					dtuCapacity{name: "P2", value: 250},
					dtuCapacity{name: "P4", value: 500},
					dtuCapacity{name: "P6", value: 1000},
					dtuCapacity{name: "P8", value: 2000},
					dtuCapacity{name: "P15", value: 4000},
				)),
				newEditionCapability("GeneralPurpose", true, append(
					vCoreObjectives("GP_Gen5", "GeneralPurpose",
						[]int{2, 4, 8, 16, 32}, computeModelProvisioned, true),
					vCoreObjectives("GP_S_Gen5", "GeneralPurpose",
						[]int{1, 2, 4, 8, 16, 32}, computeModelServerless, false)...,
				)),
				newEditionCapability("BusinessCritical", true,
					vCoreObjectives("BC_Gen5", "BusinessCritical",
						[]int{2, 4, 8, 16, 32}, computeModelProvisioned, true),
				),
				newEditionCapability("Hyperscale", true,
					vCoreObjectives("HS_Gen5", "Hyperscale",
						[]int{2, 4, 8, 16, 32}, computeModelProvisioned, true),
				),
			},
		}},
	}, nil
}

type dtuCapacity struct {
	name  string
	value int
}

func newEditionCapability(
	name string, zoneRedundant bool, objectives []rdsdriver.ServiceObjectiveCapability,
) rdsdriver.EditionCapability {
	return rdsdriver.EditionCapability{
		Name:                            name,
		Status:                          capabilityStatusAvailable,
		ZoneRedundant:                   zoneRedundant,
		SupportedServiceLevelObjectives: objectives,
	}
}

func dtuObjectives(tier string, capacities ...dtuCapacity) []rdsdriver.ServiceObjectiveCapability {
	objectives := make([]rdsdriver.ServiceObjectiveCapability, 0, len(capacities))

	for _, capacity := range capacities {
		objectives = append(objectives, rdsdriver.ServiceObjectiveCapability{
			Name:   capacity.name,
			Status: capabilityStatusAvailable,
			PerformanceLevel: rdsdriver.PerformanceLevelCapability{
				Value: float64(capacity.value),
				Unit:  performanceUnitDTU,
			},
			SKU: rdsdriver.SKUCapability{
				Name:     capacity.name,
				Tier:     tier,
				Capacity: capacity.value,
			},
		})
	}

	return objectives
}

func vCoreObjectives(
	prefix, tier string,
	capacities []int,
	computeModel string,
	zoneRedundant bool,
) []rdsdriver.ServiceObjectiveCapability {
	objectives := make([]rdsdriver.ServiceObjectiveCapability, 0, len(capacities))

	for _, capacity := range capacities {
		objectives = append(objectives, rdsdriver.ServiceObjectiveCapability{
			Name:         fmt.Sprintf("%s_%d", prefix, capacity),
			Status:       capabilityStatusAvailable,
			ComputeModel: computeModel,
			PerformanceLevel: rdsdriver.PerformanceLevelCapability{
				Value: float64(capacity),
				Unit:  performanceUnitVCores,
			},
			SKU: rdsdriver.SKUCapability{
				Name:     prefix,
				Tier:     tier,
				Family:   capabilityFamilyGen5,
				Capacity: capacity,
			},
			ZoneRedundant: zoneRedundant,
		})
	}

	return objectives
}
