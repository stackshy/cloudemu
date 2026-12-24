package clouddns

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

const kindProject = "dns#project"

// quotaJSON is the Cloud DNS project Quota resource.
type quotaJSON struct {
	Kind                                 string `json:"kind"`
	ManagedZones                         int    `json:"managedZones"`
	RrsetsPerManagedZone                 int    `json:"rrsetsPerManagedZone"`
	RrsetAdditionsPerChange              int    `json:"rrsetAdditionsPerChange"`
	RrsetDeletionsPerChange              int    `json:"rrsetDeletionsPerChange"`
	TotalRrdataSizePerChange             int    `json:"totalRrdataSizePerChange"`
	ResourceRecordsPerRrset              int    `json:"resourceRecordsPerRrset"`
	DNSKeysPerManagedZone                int    `json:"dnsKeysPerManagedZone"`
	NetworksPerManagedZone               int    `json:"networksPerManagedZone"`
	ManagedZonesPerNetwork               int    `json:"managedZonesPerNetwork"`
	Policies                             int    `json:"policies"`
	NetworksPerPolicy                    int    `json:"networksPerPolicy"`
	TargetNameServersPerPolicy           int    `json:"targetNameServersPerPolicy"`
	TargetNameServersPerManagedZone      int    `json:"targetNameServersPerManagedZone"`
	PeeringZonesPerTargetNetwork         int    `json:"peeringZonesPerTargetNetwork"`
	ResponsePolicies                     int    `json:"responsePolicies"`
	NetworksPerResponsePolicy            int    `json:"networksPerResponsePolicy"`
	ResponsePolicyRulesPerResponsePolicy int    `json:"responsePolicyRulesPerResponsePolicy"`
}

type projectJSON struct {
	Kind   string    `json:"kind"`
	ID     string    `json:"id"`
	Number string    `json:"number"`
	Quota  quotaJSON `json:"quota"`
}

// Default Cloud DNS project quotas.
const (
	quotaManagedZones        = 10000
	quotaRrsetsPerZone       = 10000
	quotaChangeItems         = 1000
	quotaRrdataSizePerChange = 100000
	quotaRecordsPerRrset     = 100
	quotaDNSKeysPerZone      = 4
	quotaNetworksPerZone     = 100
	quotaZonesPerNetwork     = 100
	quotaPolicies            = 100
	quotaNetworksPerPolicy   = 100
	quotaTargetsPerPolicy    = 50
	quotaTargetsPerZone      = 50
	quotaPeeringPerNetwork   = 1
	quotaResponsePolicies    = 100
	quotaNetworksPerRespPol  = 100
	quotaRulesPerResponsePol = 100
)

// serveProject serves projects.get.
func (*Handler) serveProject(w http.ResponseWriter, r *http.Request, rt *route) {
	if r.Method != http.MethodGet {
		writeUnsupported(w)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, projectJSON{
		Kind:   kindProject,
		ID:     rt.project,
		Number: numericID(rt.project),
		Quota: quotaJSON{
			Kind:                                 "dns#quota",
			ManagedZones:                         quotaManagedZones,
			RrsetsPerManagedZone:                 quotaRrsetsPerZone,
			RrsetAdditionsPerChange:              quotaChangeItems,
			RrsetDeletionsPerChange:              quotaChangeItems,
			TotalRrdataSizePerChange:             quotaRrdataSizePerChange,
			ResourceRecordsPerRrset:              quotaRecordsPerRrset,
			DNSKeysPerManagedZone:                quotaDNSKeysPerZone,
			NetworksPerManagedZone:               quotaNetworksPerZone,
			ManagedZonesPerNetwork:               quotaZonesPerNetwork,
			Policies:                             quotaPolicies,
			NetworksPerPolicy:                    quotaNetworksPerPolicy,
			TargetNameServersPerPolicy:           quotaTargetsPerPolicy,
			TargetNameServersPerManagedZone:      quotaTargetsPerZone,
			PeeringZonesPerTargetNetwork:         quotaPeeringPerNetwork,
			ResponsePolicies:                     quotaResponsePolicies,
			NetworksPerResponsePolicy:            quotaNetworksPerRespPol,
			ResponsePolicyRulesPerResponsePolicy: quotaRulesPerResponsePol,
		},
	})
}
