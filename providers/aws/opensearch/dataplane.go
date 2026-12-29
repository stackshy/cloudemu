package opensearch

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
	"github.com/stackshy/cloudemu/v2/services/opensearch/searchengine"
)

// optionOverrideVersion makes a domain report version 7.10.2 to clients that
// only accept Elasticsearch.
const optionOverrideVersion = "override_main_response_version"

// profileOf describes the domain's cluster to the search engine.
func (m *Mock) profileOf(dd *domainData) *searchengine.Profile {
	cfg := &dd.status.ClusterConfig

	masters := 0
	if cfg.DedicatedMasterEnabled {
		masters = int(cfg.DedicatedMasterCount)
	}

	return &searchengine.Profile{
		ClusterName:   m.opts.AccountID + ":" + dd.status.DomainName,
		EngineVersion: dd.status.EngineVersion,
		// UpdateDomainConfig takes a node count of 0.
		DataNodes:     max(int(cfg.InstanceCount), 1),
		MasterNodes:   masters,
		CompatVersion: dd.status.AdvancedOptions[optionOverrideVersion] == "true",
	}
}

// clusterOf returns the cluster of a stored domain, with the configuration the
// domain has in dd.
func (m *Mock) clusterOf(dd *domainData) (*searchengine.Cluster, error) {
	m.lifeMu.RLock()
	defer m.lifeMu.RUnlock()

	c, ok := m.clusters[dd.status.DomainName]
	if !ok {
		return nil, notFound("Domain not found: %s", dd.status.DomainName)
	}

	return c.WithProfile(m.profileOf(dd)), nil
}

func masterEligible(p *searchengine.Profile) int {
	if p.MasterNodes > 0 {
		return p.MasterNodes
	}

	return p.DataNodes
}

func warmNodes(cfg *driver.ClusterConfig) int {
	if cfg.WarmEnabled {
		return int(cfg.WarmCount)
	}

	return 0
}

// Region is the region of the domains this mock holds.
func (m *Mock) Region() string { return m.opts.Region }

// DomainForHost returns the domain whose endpoint is host.
func (m *Mock) DomainForHost(host string) (name string, ok bool) {
	// An endpoint is "search-<name>-<id>.<region>..." or "vpc-<name>-<id>...".
	label, _, _ := strings.Cut(host, ".")
	_, label, _ = strings.Cut(label, "-")

	i := strings.LastIndexByte(label, '-')
	if i < 0 {
		return "", false
	}

	dd, ok := m.lookup(label[:i])
	if !ok {
		return "", false
	}

	return label[:i], host == dd.status.Endpoint || host == dd.status.Endpoints["vpc"]
}

// Cluster opens the data plane of a domain. It fails with a
// ResourceNotFoundException for an unknown domain and a
// DependencyFailureException for one whose cluster is not serving, or with a
// searchengine.Error when the engine version has no emulated data plane.
func (m *Mock) Cluster(_ context.Context, domainName string) (*searchengine.Cluster, error) {
	dd, err := m.getDomain(domainName)
	if err != nil {
		return nil, err
	}

	if state := domainStateAt(dd, m.now()); state != driver.ProcessingActive {
		return nil, dependencyFailure("The domain %s is in the %s state and does not serve requests", domainName, state)
	}

	if !searchengine.ParseVersion(dd.status.EngineVersion).Supported() {
		return nil, searchengine.Unsupported("the data plane of %s (use Elasticsearch 7 or OpenSearch)", dd.status.EngineVersion)
	}

	return m.clusterOf(dd)
}

// indexCluster validates the common input of the index operations and opens
// the domain's cluster.
func (m *Mock) indexCluster(ctx context.Context, domainName, indexName string) (*searchengine.Cluster, error) {
	if _, err := m.getDomain(domainName); err != nil {
		return nil, err
	}

	if indexName == "" {
		return nil, validation("IndexName is required")
	}

	if err := searchengine.ValidateIndexName(indexName); err != nil {
		return nil, indexError(err)
	}

	c, err := m.Cluster(ctx, domainName)

	return c, indexError(err)
}

// indexError maps a search engine error to the exception of the index
// operations.
func indexError(err error) error {
	var e *searchengine.Error

	switch {
	case err == nil:
		return nil
	case !stderrors.As(err, &e):
		return err
	case e.Status == http.StatusNotFound:
		return notFound("%s", e.Reason)
	case e.Type == searchengine.TypeIndexExists:
		return alreadyExists("%s", e.Reason)
	default:
		return validation("%s", e.Reason)
	}
}

func indexStatus(status string) map[string]json.RawMessage {
	const statusField = "Status"

	return map[string]json.RawMessage{statusField: rawString(status)}
}

// CreateIndex creates an index in the domain's cluster from an IndexSchema.
func (m *Mock) CreateIndex(ctx context.Context, domainName, indexName string,
	schema map[string]json.RawMessage,
) (map[string]json.RawMessage, error) {
	c, err := m.indexCluster(ctx, domainName, indexName)
	if err != nil {
		return nil, err
	}

	if schema == nil {
		return nil, validation("IndexSchema is required")
	}

	if err := c.CreateIndex(indexName, marshalJSON(schema)); err != nil {
		return nil, indexError(err)
	}

	return indexStatus("CREATED"), nil
}

// GetIndex returns the mappings and settings of an index as an IndexSchema.
func (m *Mock) GetIndex(ctx context.Context, domainName, indexName string) (map[string]json.RawMessage, error) {
	c, err := m.indexCluster(ctx, domainName, indexName)
	if err != nil {
		return nil, err
	}

	desc, err := c.GetIndex(indexName, searchengine.IndexParts{Settings: true, Mappings: true}, searchengine.ResolveOptions{})
	if err != nil {
		return nil, indexError(err)
	}

	return map[string]json.RawMessage{"IndexSchema": marshalJSON(desc[indexName])}, nil
}

// UpdateIndex adds the mappings of an IndexSchema to an index. As in AWS the
// settings of an index cannot be updated this way.
func (m *Mock) UpdateIndex(ctx context.Context, domainName, indexName string,
	schema map[string]json.RawMessage,
) (map[string]json.RawMessage, error) {
	c, err := m.indexCluster(ctx, domainName, indexName)
	if err != nil {
		return nil, err
	}

	for k := range schema {
		if k != "mappings" {
			return nil, validation("IndexSchema can only update [mappings], found [%s]", k)
		}
	}

	if schema["mappings"] == nil {
		return nil, validation("IndexSchema with [mappings] is required")
	}

	if err := c.PutMapping(indexName, schema["mappings"], searchengine.ResolveOptions{}); err != nil {
		return nil, indexError(err)
	}

	return indexStatus("UPDATED"), nil
}

// DeleteIndex deletes an index with its documents.
func (m *Mock) DeleteIndex(ctx context.Context, domainName, indexName string) (map[string]json.RawMessage, error) {
	c, err := m.indexCluster(ctx, domainName, indexName)
	if err != nil {
		return nil, err
	}

	if err := c.DeleteIndex(indexName, searchengine.ResolveOptions{}); err != nil {
		return nil, indexError(err)
	}

	return indexStatus("DELETED"), nil
}
