package searchengine

import (
	"bytes"
	"cmp"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
)

const (
	defaultSize         = 10
	defaultResultWindow = 10000
	defaultTrackTotal   = 10000
	trackAll            = -1
	trackNone           = 0
)

// SearchResult is the answer to a search.
type SearchResult struct {
	Took     int          `json:"took"`
	TimedOut bool         `json:"timed_out"`
	Shards   SearchShards `json:"_shards"`
	Hits     Hits         `json:"hits"`
}

// SearchShards is the "_shards" object of a search.
type SearchShards struct {
	Total      int `json:"total"`
	Successful int `json:"successful"`
	Skipped    int `json:"skipped"`
	Failed     int `json:"failed"`
}

// Hits is the page of matching documents.
type Hits struct {
	Total    *Total       `json:"total,omitempty"`
	MaxScore *json.Number `json:"max_score"`
	Hits     []Hit        `json:"hits"`
}

// Total is the number of matches; Relation is "gte" when counting stopped.
type Total struct {
	Value    int    `json:"value"`
	Relation string `json:"relation"`
}

// Hit is one matching document.
type Hit struct {
	Index       string          `json:"_index"`
	Type        string          `json:"_type,omitempty"`
	ID          string          `json:"_id"`
	Version     *int64          `json:"_version,omitempty"`
	SeqNo       *int64          `json:"_seq_no,omitempty"`
	PrimaryTerm *int64          `json:"_primary_term,omitempty"`
	Score       *json.Number    `json:"_score"`
	Source      json.RawMessage `json:"_source,omitempty"`
	Sort        []any           `json:"sort,omitempty"`
}

// searchRequest is a parsed search body.
type searchRequest struct {
	query        any
	from, size   int
	trackTotal   int
	minScore     float64
	sort         []sortKey
	after        []any
	source       SourceFilter
	version      bool
	seqNo        bool
	trackScores  bool
	hasMinScore  bool
	explicitSort bool
}

// Search runs a search body over the matching indexes.
func (c *Cluster) Search(names string, body []byte, o ResolveOptions) (*SearchResult, error) {
	raw, err := decodeObject(body)
	if err != nil {
		return nil, err
	}

	req, err := parseSearch(raw)
	if err != nil {
		return nil, err
	}

	c.mu.RLock()
	defer c.mu.RUnlock()

	found, err := c.resolve(names, o)
	if err != nil {
		return nil, err
	}

	hits, shards, err := c.collect(found, req)
	if err != nil {
		return nil, err
	}

	return c.page(hits, shards, req)
}

// Count returns how many documents match a count body, which holds only a
// query.
func (c *Cluster) Count(names string, body []byte, o ResolveOptions) (count int, shards SearchShards, err error) {
	raw, err := decodeObject(body)
	if err != nil {
		return 0, shards, err
	}

	for k := range raw {
		if k != keyQuery {
			return 0, shards, parsing("request does not support [%s]", k)
		}
	}

	c.mu.RLock()
	defer c.mu.RUnlock()

	found, err := c.resolve(names, o)
	if err != nil {
		return 0, shards, err
	}

	hits, shards, err := c.collect(found, &searchRequest{query: raw[keyQuery]})

	return len(hits), shards, err
}

// DeleteByQueryResult is the answer to a delete by query.
type DeleteByQueryResult struct {
	Took             int            `json:"took"`
	TimedOut         bool           `json:"timed_out"`
	Total            int            `json:"total"`
	Deleted          int            `json:"deleted"`
	Batches          int            `json:"batches"`
	VersionConflicts int            `json:"version_conflicts"`
	Noops            int            `json:"noops"`
	Retries          map[string]int `json:"retries"`
	ThrottledMillis  int            `json:"throttled_millis"`
	RequestsPerSec   float64        `json:"requests_per_second"`
	ThrottledUntil   int            `json:"throttled_until_millis"`
	Failures         []any          `json:"failures"`
}

// deleteBatch is the scroll size a delete by query works in.
const deleteBatch = 1000

// DeleteByQuery deletes every document that matches the query in body.
func (c *Cluster) DeleteByQuery(names string, body []byte, o ResolveOptions) (*DeleteByQueryResult, error) {
	raw, err := decodeObject(body)
	if err != nil {
		return nil, err
	}

	for k := range raw {
		if k != keyQuery {
			return nil, Unsupported("[%s] in a delete by query", k)
		}
	}

	if raw[keyQuery] == nil {
		return nil, badRequest(typeValidation, "Validation Failed: 1: query is missing;")
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	found, err := c.resolve(names, o)
	if err != nil {
		return nil, err
	}

	hits, _, err := c.collect(found, &searchRequest{query: raw[keyQuery]})
	if err != nil {
		return nil, err
	}

	now := c.clock.Now()
	for _, h := range hits {
		h.x.remove(h.doc.id, now)
	}

	return &DeleteByQueryResult{
		Total: len(hits), Deleted: len(hits), Batches: (len(hits) + deleteBatch - 1) / deleteBatch,
		Retries: map[string]int{"bulk": 0, "search": 0}, RequestsPerSec: -1, Failures: []any{},
	}, nil
}

func parseSearch(raw map[string]any) (*searchRequest, error) {
	req := &searchRequest{size: defaultSize, trackTotal: defaultTrackTotal}

	for _, k := range slices.Sorted(maps.Keys(raw)) {
		if err := req.option(k, raw[k]); err != nil {
			return nil, err
		}
	}

	if len(req.after) > 0 {
		if req.from > 0 {
			return nil, badRequest(typeValidation, "Validation Failed: 1: `from` parameter must be set to 0 when `search_after` is used.;")
		}

		if len(req.after) != len(req.sort) {
			return nil, illegal("search_after has %d value(s) but sort has %d.", len(req.after), len(req.sort))
		}
	}

	return req, nil
}

func (r *searchRequest) option(k string, v any) error {
	var err error

	switch k {
	case keyQuery:
		r.query = v
	case "from":
		r.from, err = nonNegative(k, v)
	case "size":
		r.size, err = nonNegative(k, v)
	case "track_total_hits":
		r.trackTotal, err = trackTotal(v)
	case "sort":
		r.explicitSort = true
		r.sort, err = parseSort(v)
	case "search_after":
		list, ok := v.([]any)
		if !ok || len(list) == 0 {
			return illegal("Values must contains at least one value.")
		}

		r.after = list
	case keySource:
		r.source, err = parseSourceFilter(v)
	default:
		return r.flag(k, v)
	}

	return err
}

func (r *searchRequest) flag(k string, v any) error {
	switch k {
	case keyVersion:
		r.version = scalarString(v) == dynamicTrue
	case "seq_no_primary_term":
		r.seqNo = scalarString(v) == dynamicTrue
	case "track_scores":
		r.trackScores = scalarString(v) == dynamicTrue
	case "min_score":
		f, err := strconv.ParseFloat(scalarString(v), 64)
		if err != nil {
			return parsing("failed to parse [min_score] value [%s]", scalarString(v))
		}

		r.minScore, r.hasMinScore = f, true
	case "timeout":
	case "aggs", "aggregations", "highlight", "post_filter", "rescore", "collapse", "suggest", "script_fields", "fields",
		"docvalue_fields", "stored_fields", "explain", "profile", "indices_boost", "pit", "slice", "terminate_after",
		"ext", "stats", nameDerived, "runtime_mappings", "search_pipeline", queryKNN, "include_named_queries_score", "verbose_pipeline":
		return Unsupported("[%s] in a search request", k)
	default:
		return parsing("Unknown key for a value in [%s].", k)
	}

	return nil
}

func nonNegative(k string, v any) (int, error) {
	n, err := strconv.ParseInt(scalarString(v), 10, 32)
	if err != nil {
		return 0, parsing("failed to parse [%s] value [%s]", k, scalarString(v))
	}

	if n < 0 {
		return 0, illegal("[%s] parameter cannot be negative, found [%d]", k, n)
	}

	return int(n), nil
}

func trackTotal(v any) (int, error) {
	switch s := scalarString(v); s {
	case dynamicTrue:
		return trackAll, nil
	case dynamicFalse:
		return trackNone, nil
	default:
		n, err := strconv.ParseInt(s, 10, 32)
		if err != nil || n < trackAll {
			return 0, illegal("[track_total_hits] parameter must be positive or equals to -1, got %s", s)
		}

		return int(n), nil
	}
}

// scored is one matching document.
type scored struct {
	x     *index
	doc   *document
	score float64
	keys  []sortValue
}

// collect runs the query over every document of the indexes.
func (c *Cluster) collect(found []*index, req *searchRequest) (hits []scored, shards SearchShards, err error) {
	query := req.query
	if query == nil {
		query = map[string]any{queryMatchAll: map[string]any{}}
	}

	if len(found) == 0 {
		// Still reject a malformed query.
		empty := &index{schema: &schema{fields: map[string]*field{}, objects: map[string]*object{}}}
		q := c.newQuery(empty)
		_, err = q.compileQuery(query)

		return nil, shards, err
	}

	for _, x := range found {
		shards.Total += x.shards

		if limit := x.intSetting(settingResultWindow, defaultResultWindow); req.from+req.size > limit {
			e := x.shardError("Result window is too large, from + size must be less than or equal to: [%d] but was [%d]. "+
				"See the scroll api for a more efficient way to request large data sets. This limit can be set by changing the "+
				"[index.max_result_window] index level setting.", limit, req.from+req.size)
			e.Type = typeIllegalArgument

			return nil, shards, e
		}

		q := c.newQuery(x)

		m, err := q.compileQuery(query)
		if err != nil {
			return nil, shards, err
		}

		if hits, err = x.match(hits, m, req); err != nil {
			return nil, shards, err
		}
	}

	shards.Successful = shards.Total

	return hits, shards, nil
}

func (x *index) match(hits []scored, m matcher, req *searchRequest) ([]scored, error) {
	sorts, err := x.bindSort(req.sort)
	if err != nil {
		return nil, err
	}

	for _, d := range x.docs {
		score, ok := m(d)
		// Scores are compared and reported as 32-bit floats.
		score = float64(float32(score))

		if !ok || (req.hasMinScore && score < req.minScore) {
			continue
		}

		h := scored{x: x, doc: d, score: score}
		for i := range sorts {
			h.keys = append(h.keys, sorts[i].value(&h))
		}

		hits = append(hits, h)
	}

	return hits, nil
}

// page sorts the hits and cuts the requested page.
func (c *Cluster) page(hits []scored, shards SearchShards, req *searchRequest) (*SearchResult, error) {
	slices.SortFunc(hits, func(a, b scored) int { return req.compare(&a, &b) })

	out := &SearchResult{Shards: shards, Hits: Hits{Total: totalOf(len(hits), req.trackTotal), Hits: []Hit{}}}

	withScores := !req.explicitSort || req.trackScores || slices.ContainsFunc(req.sort, func(k sortKey) bool { return k.field == sortScore })

	if withScores && len(hits) > 0 && req.size > 0 {
		best := slices.MaxFunc(hits, func(a, b scored) int { return cmp.Compare(a.score, b.score) })
		n := jsonFloat(best.score)
		out.Hits.MaxScore = &n
	}

	if len(req.after) > 0 {
		var err error
		if hits, err = c.afterCursor(hits, req); err != nil {
			return nil, err
		}
	}

	start := min(req.from, len(hits))
	hits = hits[start:min(start+req.size, len(hits))]

	for i := range hits {
		h, err := c.hit(&hits[i], req, withScores)
		if err != nil {
			return nil, err
		}

		out.Hits.Hits = append(out.Hits.Hits, *h)
	}

	return out, nil
}

func totalOf(n, track int) *Total {
	switch {
	case track == trackNone:
		return nil
	case track != trackAll && n > track:
		return &Total{Value: track, Relation: boundGTE}
	default:
		return &Total{Value: n, Relation: "eq"}
	}
}

func (c *Cluster) hit(s *scored, req *searchRequest, withScore bool) (*Hit, error) {
	h := &Hit{Index: s.x.name, Type: c.docType(), ID: s.doc.id}

	if withScore {
		n := jsonFloat(s.score)
		h.Score = &n
	}

	if req.version {
		v := s.doc.version
		h.Version = &v
	}

	if req.seqNo {
		seq, term := s.doc.seq, int64(primaryTerm)
		h.SeqNo, h.PrimaryTerm = &seq, &term
	}

	for _, k := range s.keys {
		h.Sort = append(h.Sort, k.json())
	}

	src, err := req.source.Apply(s.doc.source)
	h.Source = src

	return h, err
}

// SourceFilter selects the parts of keySource to return. The zero value
// returns all of it.
type SourceFilter struct {
	Disabled           bool
	Includes, Excludes []string
}

func parseSourceFilter(v any) (SourceFilter, error) {
	obj, ok := v.(map[string]any)
	if !ok {
		if b, isBool := v.(bool); isBool {
			return SourceFilter{Disabled: !b}, nil
		}

		return SourceFilter{Includes: stringList(v)}, nil
	}

	var f SourceFilter

	for k, list := range obj {
		switch k {
		case "includes", "include":
			f.Includes = stringList(list)
		case "excludes", "exclude":
			f.Excludes = stringList(list)
		default:
			return f, parsing("Unknown key for a value in [_source.%s].", k)
		}
	}

	return f, nil
}

// Apply returns the selected parts of a document source, as a copy.
func (f SourceFilter) Apply(source json.RawMessage) (json.RawMessage, error) {
	if f.Disabled {
		return nil, nil
	}

	if len(f.Includes)+len(f.Excludes) == 0 {
		return bytes.Clone(source), nil
	}

	obj, err := decodeObject(source)
	if err != nil {
		return nil, err
	}

	return encodeJSON(FilterPaths(obj, f.Includes, f.Excludes))
}

// FilterPaths keeps the members of a JSON object whose dotted path matches an
// include pattern (all of them when there is none) and no exclude pattern. A
// "*" matches within or across path elements, as in a source filter.
func FilterPaths(obj map[string]any, includes, excludes []string) map[string]any {
	return pathFilter(func(pattern, path string) bool { return globMatch(pattern, path, false) }).apply(obj, includes, excludes)
}

// FilterResponse applies the filter_path parameter: like FilterPaths, but "*"
// stays within one path element and "**" crosses them.
func FilterResponse(obj map[string]any, includes, excludes []string) map[string]any {
	return pathFilter(func(pattern, path string) bool {
		return segmentsMatch(strings.Split(pattern, "."), strings.Split(path, "."))
	}).apply(obj, includes, excludes)
}

// anySegments is the filter_path element that crosses path elements.
const anySegments = "**"

// segmentsMatch matches path elements against a pattern in which "**" stands
// for any number of them. As in globMatch only the last "**" is ever retried,
// so the cost is at most len(pattern) * len(path).
func segmentsMatch(pattern, path []string) bool {
	pi, ti, star, mark := 0, 0, -1, 0

	for ti < len(path) {
		switch {
		case pi < len(pattern) && pattern[pi] == anySegments:
			star, mark = pi, ti
			pi++
		case pi < len(pattern) && globMatch(pattern[pi], path[ti], false):
			pi++
			ti++
		case star >= 0:
			mark++
			pi, ti = star+1, mark
		default:
			return false
		}
	}

	for pi < len(pattern) && pattern[pi] == anySegments {
		pi++
	}

	return pi == len(pattern)
}

// pathFilter filters a JSON value by dotted paths with its own meaning of a
// wildcard.
type pathFilter func(pattern, path string) bool

func (f pathFilter) apply(obj map[string]any, includes, excludes []string) map[string]any {
	out, _ := f.value(obj, "", includes, excludes).(map[string]any)
	if out == nil {
		out = map[string]any{}
	}

	return out
}

// value returns nil when nothing under the value is selected.
func (f pathFilter) value(v any, path string, includes, excludes []string) any {
	switch t := v.(type) {
	case map[string]any:
		return f.object(t, path, includes, excludes)
	case []any:
		out := make([]any, 0, len(t))

		for _, el := range t {
			if kept := f.value(el, path, includes, excludes); kept != nil || (el == nil && len(includes) == 0) {
				out = append(out, kept)
			}
		}

		if len(out) == 0 && len(includes) > 0 {
			return nil
		}

		return out
	default:
		if len(includes) > 0 {
			return nil
		}

		return v
	}
}

func (f pathFilter) object(obj map[string]any, path string, includes, excludes []string) any {
	out := map[string]any{}

	for k, member := range obj {
		sub := k
		if path != "" {
			sub = path + "." + k
		}

		if f.matches(sub, excludes) {
			continue
		}

		next := includes
		if f.matches(sub, includes) {
			next = nil // everything below is included
		}

		if kept := f.value(member, sub, next, excludes); kept != nil || (member == nil && len(next) == 0) {
			out[k] = kept
		}
	}

	if len(out) == 0 && len(includes) > 0 {
		return nil
	}

	return out
}

func (f pathFilter) matches(path string, patterns []string) bool {
	return slices.ContainsFunc(patterns, func(p string) bool {
		return f(strings.TrimSuffix(p, ".*"), path) || f(p, path)
	})
}

// ParseSourceFilter reads a keySource value: a boolean, a pattern, a list of
// patterns or an object with includes and excludes.
func ParseSourceFilter(raw json.RawMessage) (SourceFilter, error) {
	v, err := decode(raw)
	if err != nil {
		return SourceFilter{}, parsing("failed to parse [_source]: %s", err)
	}

	return parseSourceFilter(v)
}
