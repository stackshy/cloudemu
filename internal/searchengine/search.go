package searchengine

import (
	"bytes"
	"cmp"
	"encoding/json"
	"maps"
	"math"
	"slices"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pathfilter"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

const (
	defaultSize         = 10
	defaultResultWindow = 10000
	defaultTrackTotal   = 10000
	trackAll            = -1
	trackNone           = 0
)

// SearchRequest is a parsed search body.
type SearchRequest struct {
	query       any
	from, size  int
	trackTotal  int
	minScore    float64
	sort        []sortKey
	after       []any
	source      driver.SourceFilter
	version     bool
	seqNo       bool
	trackScores bool
	hasMinScore bool
	// scroll is set when the hits are read in batches of size.
	scroll bool
}

// keySort is the member of a search body that holds the sort.
const keySort = "sort"

// ParseSearch reads a search body.
func ParseSearch(body []byte) (*SearchRequest, error) {
	raw, err := DecodeObject(body)
	if err != nil {
		return nil, err
	}

	if raw[keySort] != nil {
		// A sort can be an object, whose order a map does not keep.
		var members map[string]json.RawMessage
		if err := json.Unmarshal(body, &members); err != nil {
			return nil, parsing("Failed to parse the request body: %s", err)
		}

		raw[keySort] = members[keySort]
	}

	return parseSearch(raw)
}

// ParseCount reads a count body, which holds only a query.
func ParseCount(body []byte) (*SearchRequest, error) {
	raw, err := DecodeObject(body)
	if err != nil {
		return nil, err
	}

	for _, k := range slices.Sorted(maps.Keys(raw)) {
		if k != keyQuery {
			return nil, parsing("request does not support [%s]", k)
		}
	}

	return &SearchRequest{query: raw[keyQuery]}, nil
}

// defaultScrollSize is the batch a delete by query works in.
const defaultScrollSize = 1000

// ParseDeleteByQuery reads the body of a delete by query, which needs a query.
// It works in batches of scrollSize documents, or of the default for nil.
func ParseDeleteByQuery(body []byte, scrollSize *int) (*SearchRequest, error) {
	raw, err := DecodeObject(body)
	if err != nil {
		return nil, err
	}

	for _, k := range slices.Sorted(maps.Keys(raw)) {
		if k != keyQuery {
			return nil, driver.Unsupported("[%s] in a delete by query", k)
		}
	}

	if raw[keyQuery] == nil {
		return nil, badRequest(typeValidation, "Validation Failed: 1: query is missing;")
	}

	req := &SearchRequest{query: raw[keyQuery], scroll: true, size: defaultScrollSize}
	if scrollSize != nil {
		req.size = *scrollSize
	}

	switch {
	case req.size < 0:
		return nil, negative("size", int64(req.size))
	case req.size == 0:
		return nil, badRequest(typeValidation, "Validation Failed: 1: [size] cannot be [0] in a scroll context;")
	}

	return req, nil
}

// Batches is how many batches of a delete by query n documents are.
func (r *SearchRequest) Batches(n int) int { return (n + r.size - 1) / r.size }

func negative(k string, n int64) error {
	return illegal("[%s] parameter cannot be negative, found [%d]", k, n)
}

// Search runs a search over indexes. With partial, the shards of one index that
// fail only leave out its documents.
func (v View) Search(indexes []*Index, req *SearchRequest, partial bool) (*driver.SearchResult, error) {
	hits, shards, err := v.collect(indexes, req, partial)
	if err != nil {
		return nil, err
	}

	return v.page(hits, shards, req)
}

// Match is a document a query matches.
type Match struct {
	Index *Index
	Doc   *Document
}

// Matches returns every document of indexes that a query matches, and the shards
// it ran on. partial is as in Search.
func (v View) Matches(indexes []*Index, req *SearchRequest, partial bool) ([]Match, driver.SearchShards, error) {
	hits, shards, err := v.collect(indexes, req, partial)
	out := make([]Match, 0, len(hits))

	for i := range hits {
		out = append(out, Match{Index: hits[i].x, Doc: hits[i].doc})
	}

	return out, shards, err
}

func parseSearch(raw map[string]any) (*SearchRequest, error) {
	req := &SearchRequest{size: defaultSize, trackTotal: defaultTrackTotal}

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

func (r *SearchRequest) option(k string, v any) error {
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
	case keySort:
		written, _ := v.(json.RawMessage)
		r.sort, err = parseSort(written)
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

func (r *SearchRequest) flag(k string, v any) (err error) {
	switch k {
	case keyVersion:
		r.version, err = boolOption(v)
	case "seq_no_primary_term":
		r.seqNo, err = boolOption(v)
	case "track_scores":
		r.trackScores, err = boolOption(v)
	case "min_score":
		r.hasMinScore = true

		if r.minScore, err = strconv.ParseFloat(scalarString(v), 32); err != nil {
			return parsing("failed to parse [min_score] value [%s]", scalarString(v))
		}
	case "timeout":
		// A search never runs into it, but its value still has to be one.
		_, err = parseTime(k, scalarString(v))
	case "aggs", "aggregations", "highlight", "post_filter", "rescore", "collapse", "suggest", "script_fields", "fields",
		"docvalue_fields", "stored_fields", "explain", "profile", "indices_boost", "pit", "slice", "terminate_after",
		"ext", "stats", nameDerived, "runtime_mappings", "search_pipeline", queryKNN, "include_named_queries_score", "verbose_pipeline":
		return driver.Unsupported("[%s] in a search request", k)
	default:
		return parsing("Unknown key for a value in [%s].", k)
	}

	return err
}

// boolOption reads a boolean given as one or as a string.
func boolOption(v any) (bool, error) {
	switch s := scalarString(v); s {
	case dynamicTrue, dynamicFalse:
		return s == dynamicTrue, nil
	default:
		return false, parsing("Failed to parse value [%s] as only [true] or [false] are allowed.", s)
	}
}

func nonNegative(k string, v any) (int, error) {
	n, err := strconv.ParseInt(scalarString(v), 10, 32)
	if err != nil {
		return 0, parsing("failed to parse [%s] value [%s]", k, scalarString(v))
	}

	if n < 0 {
		return 0, negative(k, n)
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
	x     *Index
	doc   *Document
	score float64
	keys  []sortValue
	// sorts and cursor are the sort and the search_after values as the index of
	// the hit reads them.
	sorts  []boundSort
	cursor []sortValue
}

// collect runs the query over every document of the indexes.
func (v View) collect(found []*Index, req *SearchRequest, partial bool) (hits []scored, shards driver.SearchShards, err error) {
	query := req.query
	if query == nil {
		query = map[string]any{queryMatchAll: map[string]any{}}
	}

	if len(found) == 0 {
		// Still reject a malformed query.
		empty := &Index{Schema: &Schema{fields: map[string]*field{}, objects: map[string]*object{}}}
		q := v.newQuery(empty)
		_, err = q.compileQuery(query)

		return nil, shards, err
	}

	var first error

	for _, x := range found {
		shards.Total += x.Shards()

		more, err := v.collectIndex(x, hits, query, req)
		if err == nil {
			hits = more
			shards.Successful += x.Shards()

			continue
		}

		if f, _ := cerrors.DetailOf[driver.SearchFailure](err); !f.Shard {
			return nil, shards, err
		}

		first = cmp.Or(first, err)
		shards.Failed += x.Shards()
		shards.Failures = append(shards.Failures, driver.NewShardFailure(x.Name, err))
	}

	switch {
	case first == nil:
		return hits, shards, nil
	case shards.Successful == 0:
		return nil, shards, first
	case !partial:
		return nil, shards, driver.PartialFailure(first)
	default:
		return hits, shards, nil
	}
}

// collectIndex adds the matching documents of one index to hits.
func (v View) collectIndex(x *Index, hits []scored, query any, req *SearchRequest) ([]scored, error) {
	if err := req.checkWindow(x); err != nil {
		return nil, err
	}

	m, err := v.newQuery(x).compileQuery(query)
	if err != nil {
		return nil, err
	}

	return v.match(x, hits, m, req)
}

// checkWindow checks the page or the batch of a request against the limit of an
// index.
func (r *SearchRequest) checkWindow(x *Index) error {
	limit, err := x.boundedSetting(settingResultWindow, defaultResultWindow, 1)

	switch {
	case err != nil:
		return err
	case r.from+r.size <= limit:
		return nil
	case r.scroll:
		return x.shardFailure(typeIllegalArgument,
			"Batch size is too large, size must be less than or equal to: [%d] but was [%d]. Scroll batch sizes cost as much memory "+
				"as result windows so they are controlled by the [index.max_result_window] index level setting.", limit, r.size)
	default:
		return x.shardFailure(typeIllegalArgument,
			"Result window is too large, from + size must be less than or equal to: [%d] but was [%d]. "+
				"See the scroll api for a more efficient way to request large data sets. This limit can be set by changing the "+
				"[index.max_result_window] index level setting.", limit, r.from+r.size)
	}
}

func (v View) match(x *Index, hits []scored, m matcher, req *SearchRequest) ([]scored, error) {
	sorts, err := x.bindSort(req.sort)
	if err != nil {
		return nil, err
	}

	cursor, err := v.cursor(sorts, req.after)
	if err != nil {
		return nil, err
	}

	for _, d := range x.Docs {
		score, ok := m(d)
		// Scores are compared and reported as 32-bit floats.
		score = float64(float32(score))

		if !ok || (req.hasMinScore && score < req.minScore) {
			continue
		}

		if math.IsInf(score, 0) || math.IsNaN(score) {
			return nil, driver.Unsupported("a score that does not fit a 32-bit float")
		}

		h := scored{x: x, doc: d, score: score, sorts: sorts, cursor: cursor}
		for i := range sorts {
			h.keys = append(h.keys, sorts[i].value(&h))
		}

		hits = append(hits, h)
	}

	return hits, nil
}

// page sorts the hits and cuts the requested page.
func (v View) page(hits []scored, shards driver.SearchShards, req *SearchRequest) (*driver.SearchResult, error) {
	if err := req.settle(hits); err != nil {
		return nil, err
	}

	slices.SortFunc(hits, func(a, b scored) int { return req.compare(&a, &b) })

	out := &driver.SearchResult{Shards: shards, Hits: driver.Hits{Total: totalOf(len(hits), req.trackTotal), Hits: []driver.Hit{}}}

	withScores := len(req.sort) == 0 || req.trackScores || slices.ContainsFunc(req.sort, func(k sortKey) bool { return k.field == sortScore })

	if withScores && len(hits) > 0 && req.size > 0 {
		best := slices.MaxFunc(hits, func(a, b scored) int { return cmp.Compare(a.score, b.score) })
		n := jsonFloat(best.score)
		out.Hits.MaxScore = &n
	}

	hits = slices.DeleteFunc(hits, func(h scored) bool { return req.reached(&h) })

	start := min(req.from, len(hits))
	hits = hits[start:min(start+req.size, len(hits))]

	for i := range hits {
		h, err := v.hit(&hits[i], req, withScores)
		if err != nil {
			return nil, err
		}

		out.Hits.Hits = append(out.Hits.Hits, *h)
	}

	return out, nil
}

func totalOf(n, track int) *driver.Total {
	switch {
	case track == trackNone:
		return nil
	case track != trackAll && n > track:
		return &driver.Total{Value: track, Relation: boundGTE}
	default:
		return &driver.Total{Value: n, Relation: "eq"}
	}
}

func (v View) hit(s *scored, req *SearchRequest, withScore bool) (*driver.Hit, error) {
	h := &driver.Hit{Index: s.x.Name, Type: v.Version.DocType(), ID: s.doc.ID}

	if withScore {
		n := jsonFloat(s.score)
		h.Score = &n
	}

	if req.version {
		version := s.doc.Version
		h.Version = &version
	}

	if req.seqNo {
		seq, term := s.doc.Seq, int64(PrimaryTerm)
		h.SeqNo, h.PrimaryTerm = &seq, &term
	}

	for _, k := range s.keys {
		h.Sort = append(h.Sort, k.json())
	}

	src, err := ApplySource(req.source, s.doc.Source)
	h.Source = src

	return h, err
}

func parseSourceFilter(v any) (driver.SourceFilter, error) {
	obj, ok := v.(map[string]any)
	if !ok {
		if b, isBool := v.(bool); isBool {
			return driver.SourceFilter{Disabled: !b}, nil
		}

		return driver.SourceFilter{Includes: stringList(v)}, nil
	}

	var f driver.SourceFilter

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

// ApplySource returns the parts of a document source that f selects, as a copy.
func ApplySource(f driver.SourceFilter, source json.RawMessage) (json.RawMessage, error) {
	if f.Disabled {
		return nil, nil
	}

	if len(f.Includes)+len(f.Excludes) == 0 {
		return bytes.Clone(source), nil
	}

	obj, err := DecodeObject(source)
	if err != nil {
		return nil, err
	}

	return EncodeJSON(pathfilter.Source(obj, f.Includes, f.Excludes))
}

// readSourceFilter reads a keySource value: a boolean, a pattern, a list of
// patterns or an object with includes and excludes.
func readSourceFilter(raw json.RawMessage) (driver.SourceFilter, error) {
	v, err := Decode(raw)
	if err != nil {
		return driver.SourceFilter{}, parsing("failed to parse [_source]: %s", err)
	}

	return parseSourceFilter(v)
}
