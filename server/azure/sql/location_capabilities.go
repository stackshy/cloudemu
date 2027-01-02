package sql

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

type armLocationCapabilities struct {
	Name                    string                       `json:"name,omitempty"`
	Status                  string                       `json:"status,omitempty"`
	Reason                  string                       `json:"reason,omitempty"`
	SupportedServerVersions []armServerVersionCapability `json:"supportedServerVersions,omitempty"`
}

type armServerVersionCapability struct {
	Name              string                 `json:"name,omitempty"`
	Status            string                 `json:"status,omitempty"`
	Reason            string                 `json:"reason,omitempty"`
	SupportedEditions []armEditionCapability `json:"supportedEditions,omitempty"`
}

type armEditionCapability struct {
	Name                            string                          `json:"name,omitempty"`
	Status                          string                          `json:"status,omitempty"`
	Reason                          string                          `json:"reason,omitempty"`
	ZoneRedundant                   bool                            `json:"zoneRedundant"`
	SupportedServiceLevelObjectives []armServiceObjectiveCapability `json:"supportedServiceLevelObjectives,omitempty"`
}

type armServiceObjectiveCapability struct {
	Name             string                         `json:"name,omitempty"`
	Status           string                         `json:"status,omitempty"`
	Reason           string                         `json:"reason,omitempty"`
	ComputeModel     string                         `json:"computeModel,omitempty"`
	PerformanceLevel *armPerformanceLevelCapability `json:"performanceLevel,omitempty"`
	SKU              *armSKU                        `json:"sku,omitempty"`
	ZoneRedundant    bool                           `json:"zoneRedundant"`
}

type armPerformanceLevelCapability struct {
	Value float64 `json:"value"`
	Unit  string  `json:"unit,omitempty"`
}

func isLocationCapabilitiesPath(rp *azurearm.ResourcePath) bool {
	return rp.Provider == providerName &&
		rp.ResourceGroup == "" &&
		rp.ResourceType == resourceLocations &&
		rp.ResourceName != "" &&
		rp.SubResource == subCapabilities &&
		rp.SubResourceName == "" &&
		rp.SubResourceAction == "" &&
		rp.Rest == ""
}

func (h *Handler) serveLocationCapabilities(
	w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath,
) {
	capabilities, ok := h.db.(rdsdriver.LocationCapabilities)
	if !ok {
		writeUnsupported(w, subCapabilities)
		return
	}

	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	// include=supportedEditions asks for the edition catalog. The mock always
	// returns that catalog, so no query-specific filtering is required.
	out, err := capabilities.GetLocationCapabilities(r.Context(), rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toARMLocationCapabilities(out))
}

func toARMLocationCapabilities(src *rdsdriver.LocationCapability) armLocationCapabilities {
	versions := make([]armServerVersionCapability, 0, len(src.SupportedServerVersions))

	for i := range src.SupportedServerVersions {
		version := src.SupportedServerVersions[i]
		editions := make([]armEditionCapability, 0, len(version.SupportedEditions))

		for j := range version.SupportedEditions {
			edition := version.SupportedEditions[j]
			objectives := make([]armServiceObjectiveCapability, 0,
				len(edition.SupportedServiceLevelObjectives))

			for k := range edition.SupportedServiceLevelObjectives {
				objectives = append(objectives,
					toARMServiceObjectiveCapability(&edition.SupportedServiceLevelObjectives[k]))
			}

			editions = append(editions, armEditionCapability{
				Name:                            edition.Name,
				Status:                          edition.Status,
				Reason:                          edition.Reason,
				ZoneRedundant:                   edition.ZoneRedundant,
				SupportedServiceLevelObjectives: objectives,
			})
		}

		versions = append(versions, armServerVersionCapability{
			Name:              version.Name,
			Status:            version.Status,
			Reason:            version.Reason,
			SupportedEditions: editions,
		})
	}

	return armLocationCapabilities{
		Name:                    src.Name,
		Status:                  src.Status,
		Reason:                  src.Reason,
		SupportedServerVersions: versions,
	}
}

func toARMServiceObjectiveCapability(
	src *rdsdriver.ServiceObjectiveCapability,
) armServiceObjectiveCapability {
	return armServiceObjectiveCapability{
		Name:         src.Name,
		Status:       src.Status,
		Reason:       src.Reason,
		ComputeModel: src.ComputeModel,
		PerformanceLevel: &armPerformanceLevelCapability{
			Value: src.PerformanceLevel.Value,
			Unit:  src.PerformanceLevel.Unit,
		},
		SKU: &armSKU{
			Name:     src.SKU.Name,
			Tier:     src.SKU.Tier,
			Family:   src.SKU.Family,
			Capacity: src.SKU.Capacity,
		},
		ZoneRedundant: src.ZoneRedundant,
	}
}
