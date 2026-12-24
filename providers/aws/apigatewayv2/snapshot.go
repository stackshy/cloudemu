package apigatewayv2

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// apigatewayV2Snapshot is the full serialized state of the mock. The apis store
// holds an unexported *apiData whose tree lives in unexported fields (invisible
// to json.Marshal), so each API is promoted to an exported form keyed by API id.
// The per-API lock, wired opts and region are not serialized.
type apigatewayV2Snapshot struct {
	APIs     map[string]*apiSnapshot   `json:"apis,omitempty"`
	VpcLinks map[string]*vpcLinkRecord `json:"vpcLinks,omitempty"`
	Domains  map[string]*domainRecord  `json:"domains,omitempty"`
}

// apiSnapshot is the exported form of apiData: the API plus its routes,
// integrations, authorizers, stages and deployments (with their frozen route and
// integration snapshots), all under their original identities.
type apiSnapshot struct {
	API          driver.API                     `json:"api"`
	Routes       map[string]*driver.Route       `json:"routes,omitempty"`
	Integrations map[string]*driver.Integration `json:"integrations,omitempty"`
	Authorizers  map[string]*driver.Authorizer  `json:"authorizers,omitempty"`
	Stages       map[string]*driver.Stage       `json:"stages,omitempty"`
	Deployments  map[string]*deploymentRecord   `json:"deployments,omitempty"`
	Models       map[string]*driver.Model       `json:"models,omitempty"`

	RouteResponses       map[string]map[string]*driver.RouteResponse       `json:"routeResponses,omitempty"`
	IntegrationResponses map[string]map[string]*driver.IntegrationResponse `json:"integrationResponses,omitempty"`
}

// Snapshot captures the mock's entire state as JSON. includeAssets is unused. API Gateway v2 holds
// only control-plane definitions, no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ bool) (json.RawMessage, error) {
	snap := apigatewayV2Snapshot{}

	if m.apis.Len() > 0 {
		snap.APIs = make(map[string]*apiSnapshot, m.apis.Len())

		for id, ad := range m.apis.All() {
			snap.APIs[id] = snapshotAPI(ad)
		}
	}

	snap.VpcLinks, snap.Domains = m.snapshotAccount()

	return json.Marshal(snap)
}

// snapshotAPI deep-copies one API's tree under its lock so the marshal that
// follows never races a concurrent mutation.
func snapshotAPI(ad *apiData) *apiSnapshot {
	ad.mu.RLock()
	defer ad.mu.RUnlock()

	as := &apiSnapshot{
		API:          copyAPI(&ad.api),
		Routes:       make(map[string]*driver.Route, len(ad.routes)),
		Integrations: make(map[string]*driver.Integration, len(ad.integrations)),
		Authorizers:  make(map[string]*driver.Authorizer, len(ad.authorizers)),
		Stages:       make(map[string]*driver.Stage, len(ad.stages)),
		Deployments:  make(map[string]*deploymentRecord, len(ad.deployments)),
		Models:       make(map[string]*driver.Model, len(ad.models)),

		RouteResponses:       copyRouteResps(ad.routeResps),
		IntegrationResponses: copyIntegrationResps(ad.integrationResps),
	}

	for id, md := range ad.models {
		cp := *md
		as.Models[id] = &cp
	}

	for id, a := range ad.authorizers {
		cp := copyAuthorizer(a)
		as.Authorizers[id] = &cp
	}

	for id, rec := range ad.deployments {
		as.Deployments[id] = copyDeploymentRecord(rec)
	}

	for id, r := range ad.routes {
		cp := copyRoute(r)
		as.Routes[id] = &cp
	}

	for id, ig := range ad.integrations {
		cp := copyIntegration(ig)
		as.Integrations[id] = &cp
	}

	for name, s := range ad.stages {
		cp := copyStage(s)
		as.Stages[name] = &cp
	}

	return as
}

// Restore replaces the mock's state with the snapshot's, under the original
// identities: every API id, route id, integration id and stage name is
// preserved.
func (m *Mock) Restore(_ context.Context, data json.RawMessage) error {
	var snap apigatewayV2Snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("apigatewayv2: parse snapshot: %w", err)
	}

	m.apis.Clear()

	for id, as := range snap.APIs {
		m.apis.Set(id, restoreAPI(as))
	}

	m.restoreAccount(snap.VpcLinks, snap.Domains)

	return nil
}

// restoreAPI rebuilds an apiData from its exported snapshot form.
func restoreAPI(as *apiSnapshot) *apiData {
	ad := newAPIData(&as.API)

	for id, md := range as.Models {
		ad.models[id] = md
	}

	for id, rr := range as.RouteResponses {
		ad.routeResps[id] = rr
	}

	for id, ir := range as.IntegrationResponses {
		ad.integrationResps[id] = ir
	}

	for id, rec := range as.Deployments {
		ad.deployments[id] = rec
	}

	for id, r := range as.Routes {
		ad.routes[id] = r
	}

	for id, ig := range as.Integrations {
		ad.integrations[id] = ig
	}

	for id, a := range as.Authorizers {
		ad.authorizers[id] = a
	}

	for name, s := range as.Stages {
		ad.stages[name] = s
	}

	return ad
}
