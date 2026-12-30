package appsync

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/appsync/driver"
)

var _ snapshot.Versioned = (*Mock)(nil)

// appsyncSnapshot is the full serialized state of the AppSync mock. The apis
// store holds an unexported *apiData (whose fields are unexported and invisible
// to json.Marshal), so it is promoted to an exported apiSnapshot keyed by
// apiId. The per-API mutex and the wired opts are intentionally not serialized.
type appsyncSnapshot struct {
	APIs    map[string]*apiSnapshot    `json:"apis,omitempty"`
	Domains map[string]*domainSnapshot `json:"domains,omitempty"`
}

// domainSnapshot is the exported form of domainData.
type domainSnapshot struct {
	Config      driver.DomainName      `json:"config"`
	Association *driver.APIAssociation `json:"association,omitempty"`
}

// apiSnapshot is the exported form of apiData.
type apiSnapshot struct {
	API      driver.GraphqlAPI            `json:"api"`
	DataSrcs map[string]driver.DataSource `json:"dataSources,omitempty"`
	APIKeys  map[string]driver.APIKey     `json:"apiKeys,omitempty"`

	SchemaSDL    string                     `json:"schemaSdl,omitempty"`
	SchemaSet    bool                       `json:"schemaSet,omitempty"`
	SchemaStatus driver.SchemaStatus        `json:"schemaStatus,omitempty"`
	Resolvers    map[string]driver.Resolver `json:"resolvers,omitempty"`
	Functions    map[string]driver.Function `json:"functions,omitempty"`
	Cache        *driver.APICache           `json:"cache,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused. AppSync is
// control-plane only and holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	domains := make(map[string]*domainSnapshot, m.domains.Len())

	for name, dd := range m.domains.All() {
		domains[name] = &domainSnapshot{Config: dd.cfg, Association: dd.assoc}
	}

	out := make(map[string]*apiSnapshot, m.apis.Len())

	for apiID, ad := range m.apis.All() {
		out[apiID] = &apiSnapshot{
			API:      ad.api,
			DataSrcs: ad.dataSrcs,
			APIKeys:  ad.apiKeys,

			SchemaSDL:    ad.schemaSDL,
			SchemaSet:    ad.schemaSet,
			SchemaStatus: ad.schemaStatus,
			Resolvers:    ad.resolvers,
			Functions:    ad.functions,
			Cache:        ad.cache,
		}
	}

	b, err := snapshot.Encoded(appsyncSnapshot{APIs: out, Domains: domains})
	if err != nil {
		return nil, fmt.Errorf("appsync: snapshot: %w", err)
	}

	return b, nil
}

// Restore rebuilds the mock's state under the original identities: every apiId,
// data-source name, and API-key id (and the ARNs/URIs derived from them) is
// preserved, so a restore is transparent to clients.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap appsyncSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("appsync: parse snapshot: %w", err)
	}

	for apiID, as := range snap.APIs {
		ad := &apiData{
			api:      as.API,
			dataSrcs: as.DataSrcs,
			apiKeys:  as.APIKeys,

			schemaSDL:    as.SchemaSDL,
			schemaSet:    as.SchemaSet,
			schemaStatus: as.SchemaStatus,
			resolvers:    as.Resolvers,
			functions:    as.Functions,
			cache:        as.Cache,
		}

		if ad.resolvers == nil {
			ad.resolvers = map[string]driver.Resolver{}
		}

		if ad.functions == nil {
			ad.functions = map[string]driver.Function{}
		}

		if ad.dataSrcs == nil {
			ad.dataSrcs = map[string]driver.DataSource{}
		}

		if ad.apiKeys == nil {
			ad.apiKeys = map[string]driver.APIKey{}
		}

		m.apis.Set(apiID, ad)
	}

	for name, ds := range snap.Domains {
		m.domains.Set(name, &domainData{cfg: ds.Config, assoc: ds.Association})
	}

	return nil
}
