package opensearch

import (
	"context"
	"encoding/json"
	"sort"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/searchengine"
	"github.com/stackshy/cloudemu/v2/providers/aws/opensearch/searchcluster"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

// optionOverrideVersion makes a domain report version 7.10.2 to clients that
// only accept Elasticsearch.
const optionOverrideVersion = "override_main_response_version"

// profileOf describes the domain's cluster to the search engine.
func (m *Mock) profileOf(dd *domainData) *searchcluster.Profile {
	cfg := &dd.status.ClusterConfig

	masters := 0
	if cfg.DedicatedMasterEnabled {
		masters = int(cfg.DedicatedMasterCount)
	}

	return &searchcluster.Profile{
		ClusterName:   m.opts.AccountID + ":" + dd.status.DomainName,
		EngineVersion: dd.status.EngineVersion,
		// UpdateDomainConfig takes a node count of 0.
		DataNodes:     max(int(cfg.InstanceCount), 1),
		MasterNodes:   masters,
		CompatVersion: dd.status.AdvancedOptions[optionOverrideVersion] == "true",
	}
}

// clusterOf returns the cluster of a stored domain, with the configuration the
// domain has in dd. A domain that was deleted since dd was read has none, also
// when a new one took its name.
func (m *Mock) clusterOf(dd *domainData) (*searchcluster.Cluster, error) {
	m.lifeMu.RLock()
	defer m.lifeMu.RUnlock()

	cur, stored := m.domains.Get(dd.status.DomainName)

	c, ok := m.clusters[dd.status.DomainName]
	if !ok || !stored || !sameDomain(cur, dd) {
		return nil, notFound("Domain not found: %s", dd.status.DomainName)
	}

	return c.WithProfile(m.profileOf(dd)), nil
}

// sameDomain reports whether a and b are states of one domain, not of two that
// had the name one after the other. The endpoint holds a random ID.
func sameDomain(a, b *domainData) bool {
	return a.status.Endpoint == b.status.Endpoint && a.status.Endpoints["vpc"] == b.status.Endpoints["vpc"]
}

func masterEligible(p *searchcluster.Profile) int {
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

// openCluster returns the cluster that serves the requests to a domain. The
// domain must exist, be Active and have an engine version with an emulated data
// plane.
func (m *Mock) openCluster(domainName string) (*searchcluster.Cluster, error) {
	dd, err := m.getDomain(domainName)
	if err != nil {
		return nil, err
	}

	if state := domainStateAt(dd, m.now()); state != driver.ProcessingActive {
		return nil, dependencyFailure("The domain %s is in the %s state and does not serve requests", domainName, state)
	}

	if !searchengine.ParseVersion(dd.status.EngineVersion).Supported() {
		return nil, cerrors.Newf(cerrors.Unimplemented, "cloudemu does not support the data plane of %s (use Elasticsearch 7 or OpenSearch)",
			dd.status.EngineVersion)
	}

	return m.clusterOf(dd)
}

// indexCluster validates the common input of the index operations and opens
// the domain's cluster.
func (m *Mock) indexCluster(domainName, indexName string) (*searchcluster.Cluster, error) {
	if _, err := m.getDomain(domainName); err != nil {
		return nil, err
	}

	if indexName == "" {
		return nil, validation("IndexName is required")
	}

	if err := searchengine.ValidateIndexName(indexName); err != nil {
		return nil, indexError(err)
	}

	c, err := m.openCluster(domainName)

	return c, indexError(err)
}

// indexError maps an error of the cluster to the exception of the index
// operations.
func indexError(err error) error {
	_, fromCluster := cerrors.DetailOf[driver.SearchFailure](err)

	switch code := cerrors.GetCode(err); {
	case err == nil:
		return nil
	case !fromCluster && code != cerrors.Unimplemented:
		return err
	case code == cerrors.NotFound:
		return notFound("%s", cerrors.Message(err))
	case code == cerrors.AlreadyExists:
		return alreadyExists("%s", cerrors.Message(err))
	default:
		return validation("%s", cerrors.Message(err))
	}
}

func indexStatus(status string) map[string]json.RawMessage {
	const statusField = "Status"

	return map[string]json.RawMessage{statusField: rawString(status)}
}

// CreateIndex creates an index in the domain's cluster from an IndexSchema.
func (m *Mock) CreateIndex(_ context.Context, domainName, indexName string,
	schema map[string]json.RawMessage,
) (map[string]json.RawMessage, error) {
	c, err := m.indexCluster(domainName, indexName)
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
func (m *Mock) GetIndex(_ context.Context, domainName, indexName string) (map[string]json.RawMessage, error) {
	c, err := m.indexCluster(domainName, indexName)
	if err != nil {
		return nil, err
	}

	desc, err := c.GetIndex(indexName, searchcluster.IndexParts{Settings: true, Mappings: true}, searchcluster.ResolveOptions{})
	if err != nil {
		return nil, indexError(err)
	}

	return map[string]json.RawMessage{"IndexSchema": marshalJSON(desc[indexName])}, nil
}

// UpdateIndex adds the mappings of an IndexSchema to an index. As in AWS the
// settings of an index cannot be updated this way.
func (m *Mock) UpdateIndex(_ context.Context, domainName, indexName string,
	schema map[string]json.RawMessage,
) (map[string]json.RawMessage, error) {
	c, err := m.indexCluster(domainName, indexName)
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

	if err := c.PutMapping(indexName, schema["mappings"], searchcluster.ResolveOptions{}); err != nil {
		return nil, indexError(err)
	}

	return indexStatus("UPDATED"), nil
}

// DeleteIndex deletes an index with its documents.
func (m *Mock) DeleteIndex(_ context.Context, domainName, indexName string) (map[string]json.RawMessage, error) {
	c, err := m.indexCluster(domainName, indexName)
	if err != nil {
		return nil, err
	}

	if err := c.DeleteIndex(indexName, searchcluster.ResolveOptions{}); err != nil {
		return nil, indexError(err)
	}

	return indexStatus("DELETED"), nil
}

// AWS/ES CloudWatch metrics
// (https://docs.aws.amazon.com/opensearch-service/latest/developerguide/managedomains-cloudwatchmetrics.html).
// Every metric has the DomainName and ClientId (account ID) dimensions.
//
// Tick publishes the cluster metrics whose values the emulator knows, for each
// Active domain, at the 60 second interval of the real service. The request
// metrics are published by the operations of the data plane (serve). CPU, memory,
// storage, latency and thread-pool metrics describe hosts that do not run here
// and are not published.
const (
	metricsNamespace = "AWS/ES"
	metricsInterval  = time.Minute

	dimDomainName = "DomainName"
	dimClientID   = "ClientId"
	unitCount     = "Count"
)

// SetMonitoring wires the CloudWatch backend that receives the AWS/ES metrics.
// Without one nothing is published.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.monitoring = mon
}

func (m *Mock) datum(domain, metric string, value float64, at time.Time) mondriver.MetricDatum {
	return mondriver.MetricDatum{
		Namespace: metricsNamespace, MetricName: metric, Value: value, Unit: unitCount, Timestamp: at,
		Dimensions: map[string]string{dimDomainName: domain, dimClientID: m.opts.AccountID},
	}
}

// Tick is the OpenSearch work of the shared serve scheduler (config.Tickable):
// it removes the domains whose Deleting window has ended at now and publishes
// the cluster metrics that are due. It reports whether it did either.
func (m *Mock) Tick(ctx context.Context, now time.Time) bool {
	ctx, done := lifecycle.Boundary(ctx)
	defer done()

	names := m.domains.Keys()
	sort.Strings(names)

	reaped := false

	var data []mondriver.MetricDatum

	for _, name := range names {
		if m.reapIfGone(name, now) {
			reaped = true

			continue
		}

		if dd, ok := m.domains.Get(name); ok && m.monitoring != nil {
			data = append(data, m.dueMetrics(dd, now)...)
		}
	}

	if len(data) > 0 {
		_ = m.monitoring.PutMetricData(ctx, data)
	}

	return reaped || len(data) > 0
}

// sampleDue reports whether the metrics of a domain are due at now. Only an
// Active domain has any.
func sampleDue(dd *domainData, now time.Time) bool {
	return domainStateAt(dd, now) == driver.ProcessingActive &&
		(dd.metricsSampleAt.IsZero() || now.Sub(dd.metricsSampleAt) >= metricsInterval)
}

// dueMetrics samples a domain's cluster metrics when they are due, and records
// the sample time. It reads the cluster after the edit, because that waits for
// a running write.
func (m *Mock) dueMetrics(dd *domainData, now time.Time) []mondriver.MetricDatum {
	if !sampleDue(dd, now) {
		return nil
	}

	err := m.editDomain(dd, func(cur *domainData) error {
		cur.metricsSampleAt = now
		dd = cur

		return nil
	})
	if err != nil {
		return nil
	}

	c, err := m.clusterOf(dd)
	if err != nil {
		return nil
	}

	h, err := c.Health(driver.ClusterHealthInput{})
	if err != nil {
		return nil
	}

	name, warm := dd.status.DomainName, warmNodes(&dd.status.ClusterConfig)

	is := func(status string) float64 {
		if h.Status == status {
			return 1
		}

		return 0
	}

	values := []struct {
		metric string
		value  float64
	}{
		{"ClusterStatus.green", is(driver.HealthGreen)},
		{"ClusterStatus.yellow", is(driver.HealthYellow)},
		{"ClusterStatus.red", is(driver.HealthRed)},
		{"Shards.active", float64(h.ActiveShards)},
		{"Shards.activePrimary", float64(h.ActivePrimaryShards)},
		{"Shards.unassigned", float64(h.UnassignedShards)},
		{"Shards.delayedUnassigned", float64(h.DelayedUnassigned)},
		{"Shards.initializing", float64(h.InitializingShards)},
		{"Shards.relocating", float64(h.RelocatingShards)},
		{"Nodes", float64(h.Nodes + warm)},
		{"SearchableDocuments", float64(c.Stats().Documents)},
		{"ClusterIndexWritesBlocked", 0},
	}

	out := make([]mondriver.MetricDatum, 0, len(values))
	for _, v := range values {
		out = append(out, m.datum(name, v.metric, v.value, now))
	}

	return out
}

// countRequest publishes the request metrics of one data-plane operation. missed
// is an answer that reports something missing without an error. A feature that
// the emulator lacks is its own failure (5xx); any other refusal is the
// caller's.
func (m *Mock) countRequest(ctx context.Context, domainName string, missed bool, err error) {
	if m.monitoring == nil {
		return
	}

	class := "2xx"

	switch code := cerrors.GetCode(err); {
	case code == cerrors.Internal, code == cerrors.Unavailable, cerrors.ReasonOf(err) == driver.TypeUnsupported:
		class = "5xx"
	case err != nil || missed:
		class = "4xx"
	}

	now := m.now()

	_ = m.monitoring.PutMetricData(ctx, []mondriver.MetricDatum{
		m.datum(domainName, "OpenSearchRequests", 1, now),
		m.datum(domainName, class, 1, now),
	})
}
