package appinsights

import (
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/insightscomponents/driver"
)

const (
	providerName  = "Microsoft.Insights"
	typeComponent = "components"
	armType       = "Microsoft.Insights/components"

	provisioningSucceeded = "Succeeded"

	// computedKeyCount is how many computed properties toResponse injects
	// (ApplicationId, AppId, InstrumentationKey, ConnectionString,
	// provisioningState, CreationDate, TenantId), used only to size the response
	// map so it does not grow while they are added.
	computedKeyCount = 7
)

// componentRequest is the inbound CreateOrUpdate / Update body. kind and tags are
// top-level (the property-echo overlay cannot reach top-level fields, so kind is
// modeled explicitly here); the writable properties are captured as a generic
// map so any field beyond the defaulted ones still round-trips.
type componentRequest struct {
	Location   string            `json:"location"`
	Kind       string            `json:"kind"`
	Tags       map[string]string `json:"tags,omitempty"`
	Properties map[string]any    `json:"properties"`
}

// componentResponse is the ARM component envelope. kind is a top-level field, as
// in the real Microsoft.Insights/components resource.
type componentResponse struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Type       string            `json:"type"`
	Location   string            `json:"location"`
	Kind       string            `json:"kind"`
	Tags       map[string]string `json:"tags,omitempty"`
	Properties map[string]any    `json:"properties"`
}

// componentListResponse is the ARM list envelope; Value is always non-nil so an
// empty list serializes as {"value":[]}.
type componentListResponse struct {
	Value []componentResponse `json:"value"`
}

func (r *componentRequest) input() *driver.ComponentInput {
	return &driver.ComponentInput{Location: r.Location, Kind: r.Kind, Tags: r.Tags, Properties: r.Properties}
}

// toResponse renders a stored component, injecting the computed keys from state
// so InstrumentationKey/AppId/ConnectionString/ApplicationId are stable across
// every read.
func toResponse(cs *driver.Component) componentResponse {
	props := make(map[string]any, len(cs.Props)+computedKeyCount)
	for k, v := range cs.Props {
		props[k] = v
	}

	props["ApplicationId"] = cs.Name
	props["AppId"] = cs.AppID
	props["InstrumentationKey"] = cs.InstrumentationKey
	props["ConnectionString"] = cs.ConnectionString()
	props["provisioningState"] = provisioningSucceeded
	props["CreationDate"] = cs.CreationDate
	props["TenantId"] = cs.TenantID

	return componentResponse{
		ID:         azurearm.BuildResourceID(cs.Subscription, cs.ResourceGroup, providerName, typeComponent, cs.Name),
		Name:       cs.Name,
		Type:       armType,
		Location:   cs.Location,
		Kind:       cs.Kind,
		Tags:       cs.Tags,
		Properties: props,
	}
}
