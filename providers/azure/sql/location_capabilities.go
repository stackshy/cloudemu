package sql

import (
	"context"
	"fmt"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	subdriver "github.com/stackshy/cloudemu/v2/services/subscriptions/driver"
)

const (
	capabilityStatusAvailable = "Available"
	capabilityStatusDefault   = "Default"

	computeModelProvisioned = "Provisioned"
	computeModelServerless  = "Serverless"

	capabilityFamilyGen5 = "Gen5"

	performanceUnitDTU    = "DTU"
	performanceUnitVCores = "VCores"

	reasonInvalidLocation = "InvalidLocation"
)

// GetLocationCapabilities returns the Microsoft.Sql editions and service
// objectives the mock offers in a recognized Azure location. Region support
// for zone redundancy follows Azure's public availability-zone region list.
// Each call returns a fresh value so callers can safely mutate their result.
func (*Mock) GetLocationCapabilities(
	_ context.Context, location string,
) (*rdsdriver.LocationCapability, error) {
	if strings.TrimSpace(location) == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "location is required")
	}

	if !subdriver.IsRegion(location) {
		return nil, cerrors.NewReason(cerrors.InvalidArgument, reasonInvalidLocation,
			"An invalid location was specified.")
	}

	location = subdriver.CanonicalLocation(location)
	zoneRedundant := supportsZoneRedundancy(location)
	generalPurposeProvisionedCapacities := []int{
		2, 4, 6, 8, 10, 12, 14, 16, 18, 20, 24, 32, 40, 80, 128,
	}
	serverlessCapacities := []int{
		1, 2, 4, 6, 8, 10, 12, 14, 16, 18, 20, 24, 32, 40, 80,
	}
	hyperscaleProvisionedCapacities := []int{
		2, 4, 6, 8, 10, 12, 14, 16, 18, 20, 24, 32, 40, 80,
	}

	return &rdsdriver.LocationCapability{
		Name:   locationDisplayName(location),
		Status: capabilityStatusAvailable,
		SupportedServerVersions: []rdsdriver.ServerVersionCapability{{
			Name:   "12.0",
			Status: capabilityStatusDefault,
			SupportedEditions: []rdsdriver.EditionCapability{
				newEditionCapability("Basic", false, dtuObjectives("Basic", false,
					dtuCapacity{name: "Basic", value: 5},
				)),
				newEditionCapability("Standard", false, dtuObjectives("Standard", false,
					dtuCapacity{name: "S0", value: 10},
					dtuCapacity{name: "S1", value: 20},
					dtuCapacity{name: "S2", value: 50},
					dtuCapacity{name: "S3", value: 100},
					dtuCapacity{name: "S4", value: 200},
					dtuCapacity{name: "S6", value: 400},
					dtuCapacity{name: "S7", value: 800},
					dtuCapacity{name: "S9", value: 1600},
					dtuCapacity{name: "S12", value: 3000},
				)),
				newEditionCapability("Premium", zoneRedundant, dtuObjectives("Premium", zoneRedundant,
					dtuCapacity{name: "P1", value: 125},
					dtuCapacity{name: "P2", value: 250},
					dtuCapacity{name: "P4", value: 500},
					dtuCapacity{name: "P6", value: 1000},
					dtuCapacity{name: "P11", value: 1750},
					dtuCapacity{name: "P15", value: 4000},
				)),
				newEditionCapability("GeneralPurpose", zoneRedundant, append(
					vCoreObjectives("GP_Gen5", "GeneralPurpose",
						generalPurposeProvisionedCapacities, computeModelProvisioned, zoneRedundant),
					vCoreObjectives("GP_S_Gen5", "GeneralPurpose",
						serverlessCapacities, computeModelServerless, zoneRedundant)...,
				)),
				newEditionCapability("BusinessCritical", zoneRedundant,
					vCoreObjectives("BC_Gen5", "BusinessCritical",
						generalPurposeProvisionedCapacities, computeModelProvisioned, zoneRedundant),
				),
				newEditionCapability("Hyperscale", zoneRedundant,
					append(
						markDefaultServiceObjective(
							vCoreObjectives("HS_Gen5", "Hyperscale",
								hyperscaleProvisionedCapacities, computeModelProvisioned, zoneRedundant),
							"HS_Gen5_2",
						),
						vCoreObjectives("HS_S_Gen5", "Hyperscale",
							hyperscaleProvisionedCapacities, computeModelServerless, zoneRedundant)...,
					),
				),
			},
		}},
	}, nil
}

func locationDisplayName(location string) string {
	regions := subdriver.Regions()
	for i := range regions {
		if regions[i].Name == location {
			return regions[i].DisplayName
		}
	}

	return location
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

func dtuObjectives(
	tier string, zoneRedundant bool, capacities ...dtuCapacity,
) []rdsdriver.ServiceObjectiveCapability {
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
			ZoneRedundant: zoneRedundant,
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

func markDefaultServiceObjective(
	objectives []rdsdriver.ServiceObjectiveCapability, name string,
) []rdsdriver.ServiceObjectiveCapability {
	for i := range objectives {
		if objectives[i].Name == name {
			objectives[i].Status = capabilityStatusDefault

			break
		}
	}

	return objectives
}

// Azure SQL supports zone redundancy for Premium, Business Critical, General
// Purpose (provisioned and serverless), and Hyperscale in public regions with
// availability zones:
// https://learn.microsoft.com/en-us/azure/azure-sql/database/high-availability-sla-local-zone-redundancy?view=azuresql
// https://learn.microsoft.com/en-us/azure/reliability/regions-list
//
//nolint:gochecknoglobals // immutable static catalog of public Azure regions
var zoneRedundantRegions = map[string]struct{}{
	"australiaeast":      {},
	"austriaeast":        {},
	"belgiumcentral":     {},
	"brazilsouth":        {},
	"canadacentral":      {},
	"centralindia":       {},
	"centralus":          {},
	"chilecentral":       {},
	"denmarkeast":        {},
	"eastasia":           {},
	"eastus":             {},
	"eastus2":            {},
	"francecentral":      {},
	"germanywestcentral": {},
	"indiasouthcentral":  {},
	"indonesiacentral":   {},
	"israelcentral":      {},
	"italynorth":         {},
	"japaneast":          {},
	"japanwest":          {},
	"koreacentral":       {},
	"malaysiawest":       {},
	"mexicocentral":      {},
	"newzealandnorth":    {},
	"northcentralus":     {},
	"northeurope":        {},
	"norwayeast":         {},
	"polandcentral":      {},
	"qatarcentral":       {},
	"saudiarabiaeast":    {},
	"southafricanorth":   {},
	"southcentralus":     {},
	"southeastasia":      {},
	"southeastasia3":     {},
	"spaincentral":       {},
	"swedencentral":      {},
	"switzerlandnorth":   {},
	"taiwannorth":        {},
	"uaenorth":           {},
	"uksouth":            {},
	"westeurope":         {},
	"westus2":            {},
	"westus3":            {},
}

func supportsZoneRedundancy(location string) bool {
	_, ok := zoneRedundantRegions[location]

	return ok
}
