package driver

import (
	"crypto/sha256"
	"fmt"
	"strings"
)

const (
	// workflowIPCount and connectorIPCount are how many addresses each list in
	// endpointsConfiguration carries.
	workflowIPCount  = 4
	connectorIPCount = 2
)

// FlowEndpoints is one half (workflow or connector) of a workflow's
// endpointsConfiguration.
type FlowEndpoints struct {
	OutgoingIPAddresses       []string
	AccessEndpointIPAddresses []string
}

// EndpointsConfiguration is the service-owned properties.endpointsConfiguration
// block: the IP addresses the workflow and its managed connectors call out from
// and are reached on.
type EndpointsConfiguration struct {
	Workflow  FlowEndpoints
	Connector FlowEndpoints
}

// Endpoints returns the workflow's endpointsConfiguration. Real Azure assigns
// the addresses per region, so every workflow in a region reports the same
// set; the emulator derives them deterministically from the region so they are
// stable across gets and a restart and need no persistence.
func (wf *Workflow) Endpoints() EndpointsConfiguration {
	region := RegionSegment(wf.Location)

	return EndpointsConfiguration{
		Workflow: FlowEndpoints{
			OutgoingIPAddresses:       regionIPs(region, "workflow/outgoing", workflowIPCount),
			AccessEndpointIPAddresses: regionIPs(region, "workflow/access", workflowIPCount),
		},
		Connector: FlowEndpoints{
			OutgoingIPAddresses:       regionIPs(region, "connector/outgoing", connectorIPCount),
			AccessEndpointIPAddresses: regionIPs(region, "connector/access", connectorIPCount),
		},
	}
}

// regionIPs derives n stable public-looking IPv4 addresses for region and kind.
func regionIPs(region, kind string, n int) []string {
	out := make([]string, n)

	for i := range n {
		sum := sha256.Sum256(fmt.Appendf(nil, "cloudemu/logic/%s/%s/%d", region, kind, i))
		out[i] = fmt.Sprintf("20.%d.%d.%d", sum[0], sum[1], 1+sum[2]%254)
	}

	return out
}

// RegionSegment is the location lowercased with spaces removed ("West Europe"
// -> "westeurope"), falling back to defaultRegion when empty.
func RegionSegment(location string) string {
	region := strings.ToLower(strings.ReplaceAll(location, " ", ""))
	if region == "" {
		return defaultRegion
	}

	return region
}

// CallbackURLQueries are the query parameters of a trigger callback URL.
type CallbackURLQueries struct {
	APIVersion string
	Sp         string
	Sv         string
	Sig        string
}

// CallbackURL is the result of POST .../triggers/{t}/listCallbackUrl.
type CallbackURL struct {
	Value        string
	Method       string
	BasePath     string
	RelativePath string
	Queries      CallbackURLQueries
}
