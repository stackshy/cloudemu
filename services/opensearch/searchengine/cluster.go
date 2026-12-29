// Package searchengine is an in-memory OpenSearch cluster: indexes, documents
// and queries behind the REST API of an Amazon OpenSearch Service domain. It
// holds no wire format of its own beyond the JSON tags of its results, so the
// AWS provider keeps one Cluster per domain and the server renders it.
//
// It implements a core of the API exactly rather than all of it loosely. A
// query, parameter or mapping feature it does not implement returns an
// Unsupported error; it is never ignored. Known simplifications:
//
//   - A write is searchable at once, as if every request carried refresh=true.
//   - Relevance scores use BM25 with the statistics of the whole index, which
//     is what a one-shard index reports. Real scores on more shards use each
//     shard's own statistics.
//   - Deleted documents leave the index at once, so docs.deleted is 0.
package searchengine

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Clock tells the engine the time.
type Clock interface{ Now() time.Time }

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
	clock Clock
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

// document is one stored document. It is never modified after it is stored.
type document struct {
	id      string
	source  json.RawMessage
	version int64
	seq     int64
	data    map[string]*fieldData
}

// tombstone remembers the version of a deleted document, so a quick re-create
// continues its version count.
type tombstone struct {
	version int64
	at      time.Time
}

type index struct {
	name, uuid string
	created    time.Time
	createdBy  int // internal version id of the engine that created it
	settings   map[string]any
	mapping    map[string]any
	schema     *schema
	docs       map[string]*document
	deleted    map[string]tombstone
	nextSeq    int64
	// remapSeq is the sequence number at the last explicit mapping change.
	// Documents before it are not indexed under the fields it added.
	remapSeq int64
	shards   int
	replicas int
}

const (
	primaryTerm = 1
	uuidBytes   = 16
	autoIDBytes = 15
)

// New returns an empty cluster.
func New(clock Clock) *Cluster {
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

// Version describes the engine version a cluster reports.
type Version struct {
	Number       string
	Major, Minor int
	// Elasticsearch marks a legacy Elasticsearch engine.
	Elasticsearch bool
}

// HasTypes reports whether responses still carry "_type": "_doc", as
// Elasticsearch 7 and OpenSearch 1 do.
func (v Version) HasTypes() bool { return v.Elasticsearch || v.Major == 1 }

// Supported reports whether the engine speaks this version's REST API.
// Elasticsearch before 7 uses mapping types in its paths.
func (v Version) Supported() bool {
	const firstTypeless = 7

	return !v.Elasticsearch || v.Major >= firstTypeless
}

// ParseVersion reads an engine version such as "OpenSearch_2.11".
func ParseVersion(engineVersion string) Version {
	name, num, _ := strings.Cut(engineVersion, "_")
	v := Version{Elasticsearch: name == "Elasticsearch"}
	major, minor, _ := strings.Cut(num, ".")
	v.Major, _ = strconv.Atoi(major)
	v.Minor, _ = strconv.Atoi(minor)
	v.Number = major + "." + minor + ".0"

	if engineVersion == "Elasticsearch_7.10" {
		v.Number = compatVersion
	}

	return v
}

// compatVersion is what a domain reports with override_main_response_version.
const compatVersion = "7.10.2"

// internalID is the numeric version OpenSearch stores in index settings.
func (v Version) internalID() int {
	const (
		majorUnit, minorUnit, revUnit = 1000000, 10000, 100
		releaseBuild                  = 99
		openSearchMask                = 0x08000000
	)

	_, rev, _ := strings.Cut(v.Number, ".")
	_, rev, _ = strings.Cut(rev, ".")
	r, _ := strconv.Atoi(rev)

	id := v.Major*majorUnit + v.Minor*minorUnit + r*revUnit + releaseBuild
	if v.Elasticsearch {
		return id
	}

	return id ^ openSearchMask
}

// Version returns the engine version.
func (c *Cluster) Version() Version {
	return ParseVersion(c.profile.EngineVersion)
}

// Info is the answer to GET /.
func (c *Cluster) Info() map[string]any {
	c.mu.RLock()
	defer c.mu.RUnlock()

	p := c.profile
	v := ParseVersion(p.EngineVersion)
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
		version["number"] = compatVersion
	}

	return map[string]any{
		"name": strings.ReplaceAll(p.ClusterName, ":", "-") + "-0", "cluster_name": p.ClusterName,
		"cluster_uuid": c.uuid, keyVersion: version, "tagline": tagline,
	}
}

// encodeJSON is json.Marshal without the escaping of "<", ">" and "&", which
// OpenSearch does not do.
func encodeJSON(v any) ([]byte, error) {
	var buf bytes.Buffer

	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)

	if err := enc.Encode(v); err != nil {
		return nil, err
	}

	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// decode parses one JSON value, keeping numbers exact.
func decode(raw []byte) (any, error) {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()

	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}

	if _, err := dec.Token(); err != io.EOF {
		return nil, errTrailing
	}

	return v, nil
}

// errTrailing reports data after a JSON value.
var errTrailing = &Error{Type: typeParsing, Reason: "unexpected data after the JSON value"}

// decodeObject parses a JSON object; an empty body is an empty object.
func decodeObject(raw []byte) (map[string]any, error) {
	if strings.TrimSpace(string(raw)) == "" {
		return map[string]any{}, nil
	}

	v, err := decode(raw)
	if err != nil {
		return nil, parsing("Failed to parse the request body: %s", err)
	}

	obj, ok := v.(map[string]any)
	if !ok {
		return nil, parsing("Expected [START_OBJECT] but the request body is not a JSON object")
	}

	return obj, nil
}

// Health statuses.
const (
	healthGreen  = "green"
	healthYellow = "yellow"
)

// Health is the answer to GET /_cluster/health.
type Health struct {
	ClusterName         string  `json:"cluster_name"`
	Status              string  `json:"status"`
	TimedOut            bool    `json:"timed_out"`
	Nodes               int     `json:"number_of_nodes"`
	DataNodes           int     `json:"number_of_data_nodes"`
	DiscoveredMaster    *bool   `json:"discovered_master,omitempty"`
	DiscoveredManager   *bool   `json:"discovered_cluster_manager,omitempty"`
	ActivePrimaryShards int     `json:"active_primary_shards"`
	ActiveShards        int     `json:"active_shards"`
	RelocatingShards    int     `json:"relocating_shards"`
	InitializingShards  int     `json:"initializing_shards"`
	UnassignedShards    int     `json:"unassigned_shards"`
	DelayedUnassigned   int     `json:"delayed_unassigned_shards"`
	PendingTasks        int     `json:"number_of_pending_tasks"`
	InFlightFetch       int     `json:"number_of_in_flight_fetch"`
	TaskMaxWaitMillis   int     `json:"task_max_waiting_in_queue_millis"`
	ActiveShardsPercent float64 `json:"active_shards_percent_as_number"`
}

// Health reports shard allocation for the named indexes, or for all of them.
func (c *Cluster) Health(names string) (*Health, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	found, err := c.resolve(names, ResolveOptions{})
	if err != nil {
		return nil, err
	}

	p := c.profile

	h := &Health{
		ClusterName: p.ClusterName, Status: healthGreen,
		DataNodes: p.DataNodes, Nodes: p.DataNodes + p.MasterNodes,
	}

	if v := ParseVersion(p.EngineVersion); !v.Elasticsearch {
		yes := true
		h.DiscoveredMaster = &yes

		if v.Major > 1 {
			h.DiscoveredManager = &yes
		}
	}

	for _, x := range found {
		assigned := p.assignedReplicas(x)
		h.ActivePrimaryShards += x.shards
		h.ActiveShards += x.shards * (1 + assigned)
		h.UnassignedShards += x.shards * (x.replicas - assigned)
	}

	const percent = 100

	h.ActiveShardsPercent = percent
	if total := h.ActiveShards + h.UnassignedShards; total > 0 {
		h.ActiveShardsPercent = percent * float64(h.ActiveShards) / float64(total)
	}

	if h.UnassignedShards > 0 {
		h.Status = healthYellow
	}

	return h, nil
}

// assignedReplicas is how many copies of each shard fit besides the primary:
// a node never holds two copies of the same shard.
func (p *Profile) assignedReplicas(x *index) int {
	return min(x.replicas, max(p.DataNodes-1, 0))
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
		s.Documents += len(x.docs)
	}

	return s
}

// CatIndex is one row of GET /_cat/indices.
type CatIndex struct {
	Health, Index, UUID string
	Shards, Replicas    int
	Documents           int
	// StoreBytes is the size of the stored document sources over all assigned
	// copies, and PrimaryBytes over the primaries.
	StoreBytes, PrimaryBytes int64
}

// CatIndices lists the matching indexes by name.
func (c *Cluster) CatIndices(names string) ([]CatIndex, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	found, err := c.resolve(names, ResolveOptions{})
	if err != nil {
		return nil, err
	}

	out := make([]CatIndex, 0, len(found))

	p := c.profile

	for _, x := range found {
		row := CatIndex{
			Health: healthGreen, Index: x.name, UUID: x.uuid, Shards: x.shards, Replicas: x.replicas, Documents: len(x.docs),
		}

		for _, d := range x.docs {
			row.PrimaryBytes += int64(len(d.source))
		}

		assigned := p.assignedReplicas(x)
		row.StoreBytes = row.PrimaryBytes * int64(1+assigned)

		if assigned < x.replicas {
			row.Health = healthYellow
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
		return Unsupported("the index expression [%s]", name)
	case name == allIndexes || strings.Contains(name, "*"):
		c.addMatching(set, name)

		if len(set) == 0 && o.ForbidNoIndices {
			return indexNotFound(name)
		}
	case c.indexes[name] != nil:
		set[name] = c.indexes[name]
	case !o.IgnoreUnavailable:
		return indexNotFound(name)
	}

	return nil
}

func (c *Cluster) addMatching(set map[string]*index, pattern string) {
	for name, x := range c.indexes {
		if pattern == allIndexes || globMatch(pattern, name, false) {
			set[name] = x
		}
	}
}

// globMatch matches s against a pattern of "*" and, with single, "?"
// wildcards. "\" escapes the next character when single is set.
func globMatch(pattern, s string, single bool) bool {
	p, t := []rune(pattern), []rune(s)
	pi, ti, star, mark := 0, 0, -1, 0

	for ti < len(t) {
		step, ok := globStep(p, pi, t[ti], single)

		switch {
		case pi < len(p) && p[pi] == '*':
			star, mark = pi, ti
			pi++
		case ok:
			pi += step
			ti++
		case star >= 0:
			mark++
			pi, ti = star+1, mark
		default:
			return false
		}
	}

	for pi < len(p) && p[pi] == '*' {
		pi++
	}

	return pi == len(p)
}

// globStep matches one character against the pattern at pi and returns how far
// the pattern advances.
func globStep(p []rune, pi int, r rune, single bool) (step int, ok bool) {
	const escaped = 2

	switch {
	case pi >= len(p):
		return 0, false
	case single && p[pi] == '?':
		return 1, true
	case single && p[pi] == '\\' && pi+1 < len(p):
		return escaped, p[pi+1] == r
	default:
		return 1, p[pi] == r
	}
}
