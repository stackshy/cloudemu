// Package searchcluster holds the clusters of the OpenSearch Service domains:
// their indexes and documents, behind the operations of the REST API. The search
// engine (internal/searchengine) reads them. The provider keeps one Cluster per
// domain.
//
// A write is searchable at once, as if every request carried refresh=true, and a
// deleted document leaves the index at once, so docs.deleted is 0.
package searchcluster

import (
	"crypto/rand"
	"encoding/base64"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pathfilter"
	"github.com/stackshy/cloudemu/v2/internal/searchengine"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

// Profile is what a cluster takes from its domain's configuration.
type Profile struct {
	// ClusterName is "<account>:<domain>".
	ClusterName string
	// EngineVersion is the domain's version, such as "OpenSearch_2.11".
	EngineVersion string
	DataNodes     int
	MasterNodes   int
	// CompatVersion makes the cluster report version 7.10.2, for the
	// override_main_response_version advanced option.
	CompatVersion bool
}

// Cluster is the data plane of one domain, seen with one configuration of it.
// It is safe for concurrent use.
type Cluster struct {
	*state
	clock config.Clock
	// profile is never modified. It has no part in mu, so a configuration change
	// does not wait for a running search.
	profile *Profile
}

// state is what every view of a cluster shares.
type state struct {
	mu      sync.RWMutex
	uuid    string
	indexes map[string]*index
}

// tombstone remembers the version of a deleted document, so a quick re-create
// continues its version count.
type tombstone struct {
	version int64
	at      time.Time
}

type index struct {
	searchengine.Index
	created   time.Time
	createdBy int // internal version id of the engine that created it
	deleted   map[string]tombstone
	// sweepAt is the number of tombstones that starts the next sweep of the
	// expired ones.
	sweepAt int
	nextSeq int64
	// remapSeq is the sequence number at the last explicit mapping change.
	// Documents before it are not indexed under the fields it added.
	remapSeq int64
}

const (
	allIndexes  = "_all"
	uuidUnknown = "_na_"

	uuidBytes   = 16
	autoIDBytes = 15
)

// New returns an empty cluster.
func New(clock config.Clock) *Cluster {
	return &Cluster{
		clock: clock, profile: &Profile{},
		state: &state{uuid: randomID(uuidBytes), indexes: map[string]*index{}},
	}
}

// WithProfile returns the same cluster reporting the domain configuration p. It
// never waits for a running request.
func (c *Cluster) WithProfile(p *Profile) *Cluster {
	profile := *p

	return &Cluster{state: c.state, clock: c.clock, profile: &profile}
}

func randomID(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b) // crypto/rand.Read never fails

	return base64.RawURLEncoding.EncodeToString(b)
}

// Version returns the engine version.
func (c *Cluster) Version() searchengine.Version {
	return searchengine.ParseVersion(c.profile.EngineVersion)
}

// Info is the answer to GET /.
func (c *Cluster) Info() map[string]any {
	c.mu.RLock()
	defer c.mu.RUnlock()

	p := c.profile
	v := searchengine.ParseVersion(p.EngineVersion)
	version := map[string]any{"number": v.Number, "build_snapshot": false}
	tagline := "The OpenSearch Project: https://opensearch.org/"

	if v.Elasticsearch {
		tagline = "You Know, for Search"
		version["build_flavor"] = "oss"
	} else {
		version["distribution"] = "opensearch"
		version["minimum_wire_compatibility_version"] = "7.10.0"
		version["minimum_index_compatibility_version"] = "7.0.0"
	}

	if p.CompatVersion {
		version["number"] = searchengine.CompatVersion
	}

	return map[string]any{
		"name": strings.ReplaceAll(p.ClusterName, ":", "-") + "-0", "cluster_name": p.ClusterName,
		"cluster_uuid": c.uuid, "version": version, "tagline": tagline,
	}
}

// view is how the cluster's engine version looks at its indexes.
func (c *Cluster) view() searchengine.View {
	return searchengine.View{Version: c.Version(), Clock: c.clock}
}

// Health reports shard allocation for the named indexes, or for all of them. It
// answers at once: a status to wait for that the cluster has not reached reports
// what a real wait ends with, a timeout.
func (c *Cluster) Health(in driver.ClusterHealthInput) (*driver.ClusterHealth, error) {
	// From the best status to the worst.
	ranks := []string{driver.HealthGreen, driver.HealthYellow, driver.HealthRed}
	if in.WaitForStatus != "" && !slices.Contains(ranks, in.WaitForStatus) {
		return nil, driver.Unsupported("the query parameter [wait_for_status=%s]", in.WaitForStatus)
	}

	c.mu.RLock()
	defer c.mu.RUnlock()

	found, red, waits, err := c.healthIndexes(in.IndexSelector)
	if err != nil {
		return nil, err
	}

	p := c.profile

	h := &driver.ClusterHealth{
		ClusterName: p.ClusterName, Status: driver.HealthGreen,
		DataNodes: p.DataNodes, Nodes: p.DataNodes + p.MasterNodes,
	}

	h.DiscoveredMaster, h.DiscoveredManager = p.discovered()

	for _, x := range found {
		assigned := p.assignedReplicas(x)
		h.ActivePrimaryShards += x.Shards()
		h.ActiveShards += x.Shards() * (1 + assigned)
		h.UnassignedShards += x.Shards() * (x.Replicas() - assigned)
	}

	const percent = 100

	h.ActiveShardsPercent = percent
	if total := h.ActiveShards + h.UnassignedShards; total > 0 {
		h.ActiveShardsPercent = percent * float64(h.ActiveShards) / float64(total)
	}

	if h.UnassignedShards > 0 {
		h.Status = driver.HealthYellow
	}

	if red {
		h.Status = driver.HealthRed
	}

	h.TimedOut = waits || in.WaitForStatus != "" && slices.Index(ranks, h.Status) > slices.Index(ranks, in.WaitForStatus)

	return h, nil
}

// discovered returns the flags that say a manager node was found, each nil in an
// engine version that does not report it.
func (p *Profile) discovered() (master, manager *bool) {
	v, yes := searchengine.ParseVersion(p.EngineVersion), true

	if !v.Elasticsearch {
		master = &yes
	}

	if !v.Elasticsearch && v.Major > 1 {
		manager = &yes
	}

	return master, manager
}

// healthIndexes resolves the indexes of a health call as OpenSearch does
// (TransportClusterHealthAction): the call waits for a named index that does not
// exist, also when sel skips it, and the status is red until then. It is red too
// when sel does not allow what the expression resolves to.
func (c *Cluster) healthIndexes(sel driver.IndexSelector) (found []*index, red, waits bool, err error) {
	_, err = c.resolve(sel.Names, ResolveOptions{})
	if waits = cerrors.GetCode(err) == cerrors.NotFound; err != nil && !waits {
		return nil, false, false, err
	}

	found, err = c.resolve(sel.Names, ResolveOptions{IgnoreUnavailable: sel.IgnoreUnavailable, ForbidNoIndices: sel.ForbidNoIndices})

	return found, waits || err != nil, waits, nil
}

// assignedReplicas is how many copies of each shard fit besides the primary:
// a node never holds two copies of the same shard.
func (p *Profile) assignedReplicas(x *index) int {
	return min(x.Replicas(), max(p.DataNodes-1, 0))
}

// Stats is the size of the cluster's data.
type Stats struct {
	Documents int
}

// Stats returns the number of searchable documents.
func (c *Cluster) Stats() Stats {
	c.mu.RLock()
	defer c.mu.RUnlock()

	var s Stats
	for _, x := range c.indexes {
		s.Documents += len(x.Docs)
	}

	return s
}

// CatIndices lists the matching indexes by name.
func (c *Cluster) CatIndices(names string, o ResolveOptions) ([]driver.IndexStats, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	found, err := c.resolve(names, o)
	if err != nil {
		return nil, err
	}

	out := make([]driver.IndexStats, 0, len(found))

	p := c.profile

	for _, x := range found {
		row := driver.IndexStats{
			Health: driver.HealthGreen, Index: x.Name, UUID: x.UUID, Shards: x.Shards(), Replicas: x.Replicas(), Documents: len(x.Docs),
		}

		for _, d := range x.Docs {
			row.PrimaryBytes += int64(len(d.Source))
		}

		assigned := p.assignedReplicas(x)
		row.StoreBytes = row.PrimaryBytes * int64(1+assigned)

		if assigned < x.Replicas() {
			row.Health = driver.HealthYellow
		}

		out = append(out, row)
	}

	return out, nil
}

// ResolveOptions controls how an index expression that matches nothing is
// treated.
type ResolveOptions struct {
	IgnoreUnavailable bool
	// ForbidNoIndices fails a wildcard that matches no index
	// (allow_no_indices=false).
	ForbidNoIndices bool
}

// resolve expands an index expression ("a,b*", allIndexes or "") to indexes in
// name order. The caller holds c.mu.
func (c *Cluster) resolve(names string, o ResolveOptions) ([]*index, error) {
	set := map[string]*index{}

	if names == "" {
		names = "_all"
	}

	for name := range strings.SplitSeq(names, ",") {
		if err := c.addNamed(set, name, o); err != nil {
			return nil, err
		}
	}

	out := make([]*index, 0, len(set))
	for _, name := range slices.Sorted(maps.Keys(set)) {
		out = append(out, set[name])
	}

	return out, nil
}

// addNamed adds what one element of an index expression names.
func (c *Cluster) addNamed(set map[string]*index, name string, o ResolveOptions) error {
	switch {
	case strings.HasPrefix(name, "-") || strings.HasPrefix(name, "<"):
		return driver.Unsupported("the index expression [%s]", name)
	case name == allIndexes || strings.Contains(name, "*"):
		if !c.addMatching(set, name) && o.ForbidNoIndices {
			return indexNotFound(name)
		}
	case c.indexes[name] != nil:
		set[name] = c.indexes[name]
	case !o.IgnoreUnavailable:
		return indexNotFound(name)
	}

	return nil
}

// addMatching adds the indexes that match a pattern and reports whether there
// are any.
func (c *Cluster) addMatching(set map[string]*index, pattern string) bool {
	found := false

	for name, x := range c.indexes {
		if pattern == allIndexes || pathfilter.Glob(pattern, name, false) {
			set[name] = x
			found = true
		}
	}

	return found
}
