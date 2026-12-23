package opensearch

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/opensearch/searchengine"
)

// APIs of the data plane, named by their path element.
const (
	apiRoot          = ""
	apiHealth        = "_cluster/health"
	apiCatIndices    = "_cat/indices"
	apiSearch        = "_search"
	apiCount         = "_count"
	apiBulk          = "_bulk"
	apiMget          = "_mget"
	apiRefresh       = "_refresh"
	apiMapping       = "_mapping"
	apiSettings      = "_settings"
	apiDeleteByQuery = "_delete_by_query"
	apiDoc           = "_doc"
	apiCreate        = "_create"
	apiSource        = "_source"
	apiUpdate        = "_update"

	allIndexes = "_all"

	// Names shared by the parameters and bodies of several APIs.
	nameIndex    = "index"
	opCreate     = "create"
	stateOpen    = "open"
	statusGreen  = "green"
	orderDesc    = "desc"
	formatJSON   = "json"
	colHealth    = "health"
	colUUIDAlias = "id"
	fieldAck     = "acknowledged"
	fieldShards  = "_shards"
	fieldError   = "error"
	fieldStatus  = "status"
	fieldDocs    = "docs"

	paramTrue  = "true"
	paramFalse = "false"
)

// routeKey is the shape of a path: the API with or without an index and an ID.
type routeKey struct {
	api             string
	hasIndex, hasID bool
}

// endpoint is what one path shape serves. params maps each accepted query
// parameter to its accepted values; no values accepts any.
type endpoint struct {
	methods map[string]action
	params  map[string][]string
}

// action runs one API call.
type action func(c *call) (*reply, error)

// call is a routed request.
type call struct {
	cluster   *searchengine.Cluster
	method    string
	index, id string
	query     url.Values
	body      []byte
}

func (c *call) flag(name string) bool {
	return c.query.Has(name) && c.query.Get(name) != paramFalse
}

func (c *call) resolve() searchengine.ResolveOptions {
	return searchengine.ResolveOptions{
		IgnoreUnavailable: c.flag("ignore_unavailable"),
		ForbidNoIndices:   c.query.Get("allow_no_indices") == paramFalse,
	}
}

// parseRoute reads the path below an endpoint: /, /<api>, /<index>,
// /<index>/<api> or /<index>/<api>/<id>. The _cluster and _cat APIs put the
// index last.
func parseRoute(segs []string) (routeKey, *call, error) {
	if len(segs) == 0 {
		return routeKey{api: apiRoot}, &call{}, nil
	}

	if segs[0] == "_cluster" || segs[0] == "_cat" {
		key, c := parseClusterRoute(segs)

		return key, c, nil
	}

	var (
		key routeKey
		c   = &call{}
	)

	if !isAPIName(segs[0]) {
		c.index, key.hasIndex = segs[0], true
		segs = segs[1:]
	}

	if len(segs) > 0 && !isAPIName(segs[0]) {
		return key, nil, searchengine.Unsupported("the mapping type [%s] in the path", segs[0])
	}

	const apiAndID = 2

	if len(segs) == apiAndID && key.hasIndex {
		key.api, key.hasID, c.id = segs[0], true, segs[1]
	} else {
		key.api = strings.Join(segs, "/")
	}

	return key, c, nil
}

// isAPIName reports whether a path element is an API rather than an index.
func isAPIName(seg string) bool { return strings.HasPrefix(seg, "_") && seg != allIndexes }

// parseClusterRoute reads /_cluster/<api>[/<index>] and /_cat/<api>[/<index>].
func parseClusterRoute(segs []string) (routeKey, *call) {
	const withIndex = 3

	if len(segs) != withIndex {
		return routeKey{api: strings.Join(segs, "/")}, &call{}
	}

	return routeKey{api: segs[0] + "/" + segs[1], hasIndex: true}, &call{index: segs[2]}
}

// commonParams are accepted by every API. The ones that only affect waiting
// have no effect here, since every operation completes at once.
func commonParams() map[string][]string {
	return map[string][]string{
		"pretty": nil, "human": nil, "error_trace": nil, "filter_path": nil, "timeout": nil, "master_timeout": nil,
		"cluster_manager_timeout": nil,
	}
}

func (e *endpoint) checkParams(q url.Values) error {
	common := commonParams()

	for _, name := range slices.Sorted(maps.Keys(q)) {
		if _, ok := common[name]; ok {
			continue
		}

		values, ok := e.params[name]
		if !ok || (len(values) > 0 && !slices.Contains(values, q.Get(name))) {
			return searchengine.Unsupported("the query parameter [%s=%s]", name, q.Get(name))
		}
	}

	return nil
}

func params(sets ...map[string][]string) map[string][]string {
	out := map[string][]string{}
	for _, s := range sets {
		maps.Copy(out, s)
	}

	return out
}

func anyValue(names ...string) map[string][]string {
	out := map[string][]string{}
	for _, n := range names {
		out[n] = nil
	}

	return out
}

// dataRoutes is the table of the implemented APIs.
func dataRoutes() map[routeKey]endpoint {
	routes := map[routeKey]endpoint{}
	addClusterRoutes(routes)
	addIndexRoutes(routes)
	addDocumentRoutes(routes)
	addSearchRoutes(routes)

	return routes
}

// both registers an API with and without an index in the path.
func both(routes map[routeKey]endpoint, api string, e endpoint) {
	routes[routeKey{api: api}] = e
	routes[routeKey{api: api, hasIndex: true}] = e
}

func indexParams() map[string][]string {
	return params(anyValue("ignore_unavailable", "allow_no_indices", "local"), map[string][]string{
		"expand_wildcards": {stateOpen, "all", "open,closed", "open,hidden"},
	})
}

func addClusterRoutes(routes map[routeKey]endpoint) {
	routes[routeKey{api: apiRoot}] = endpoint{methods: map[string]action{http.MethodGet: info, http.MethodHead: info}}

	both(routes, apiHealth, endpoint{
		methods: map[string]action{http.MethodGet: health, http.MethodHead: health},
		params: params(indexParams(), map[string][]string{
			"level": {"cluster"}, "wait_for_status": {statusGreen, "yellow", "red"},
			"wait_for_no_relocating_shards": nil, "wait_for_no_initializing_shards": nil,
		}),
	})
	both(routes, apiCatIndices, endpoint{
		methods: map[string]action{http.MethodGet: catIndices},
		params:  params(indexParams(), anyValue("v", "h", "s"), map[string][]string{"format": {formatJSON, "text"}, "bytes": {"b"}}),
	})
}

func addIndexRoutes(routes map[routeKey]endpoint) {
	active := anyValue("wait_for_active_shards")

	routes[routeKey{hasIndex: true}] = endpoint{
		methods: map[string]action{
			http.MethodPut: createIndex, http.MethodGet: describeIndex, http.MethodHead: indexExists, http.MethodDelete: deleteIndex,
		},
		params: params(indexParams(), active),
	}

	both(routes, apiMapping, endpoint{methods: map[string]action{http.MethodGet: getMapping}, params: indexParams()})
	routes[routeKey{api: apiMapping, hasIndex: true}] = endpoint{
		methods: map[string]action{http.MethodGet: getMapping, http.MethodPut: putMapping, http.MethodPost: putMapping},
		params:  indexParams(),
	}

	both(routes, apiSettings, endpoint{
		methods: map[string]action{http.MethodGet: getSettings, http.MethodPut: putSettings},
		params:  indexParams(),
	})
	both(routes, apiRefresh, endpoint{
		methods: map[string]action{http.MethodGet: refresh, http.MethodPost: refresh},
		params:  indexParams(),
	})
}

func addDocumentRoutes(routes map[routeKey]endpoint) {
	write := params(anyValue("refresh", "wait_for_active_shards", "if_seq_no", "if_primary_term"),
		map[string][]string{"op_type": {nameIndex, opCreate}})
	read := anyValue("_source", "_source_includes", "_source_excludes", "realtime", "refresh", "preference")

	routes[routeKey{api: apiDoc, hasIndex: true}] = endpoint{
		methods: map[string]action{http.MethodPost: putDocument}, params: write,
	}
	routes[routeKey{api: apiDoc, hasIndex: true, hasID: true}] = endpoint{
		methods: map[string]action{
			http.MethodGet: getDocument, http.MethodHead: getDocument,
			http.MethodPut: putDocument, http.MethodPost: putDocument, http.MethodDelete: deleteDocument,
		},
		params: params(write, read),
	}
	routes[routeKey{api: apiCreate, hasIndex: true, hasID: true}] = endpoint{
		methods: map[string]action{http.MethodPut: createDocument, http.MethodPost: createDocument}, params: write,
	}
	routes[routeKey{api: apiSource, hasIndex: true, hasID: true}] = endpoint{
		methods: map[string]action{http.MethodGet: getSource, http.MethodHead: getSource}, params: read,
	}
	routes[routeKey{api: apiUpdate, hasIndex: true, hasID: true}] = endpoint{
		methods: map[string]action{http.MethodPost: updateDocument}, params: params(write, anyValue("retry_on_conflict")),
	}

	both(routes, apiBulk, endpoint{
		methods: map[string]action{http.MethodPost: bulk, http.MethodPut: bulk},
		params:  anyValue("refresh", "wait_for_active_shards"),
	})
	both(routes, apiMget, endpoint{
		methods: map[string]action{http.MethodGet: mget, http.MethodPost: mget}, params: read,
	})
}

func addSearchRoutes(routes map[routeKey]endpoint) {
	both(routes, apiSearch, endpoint{
		methods: map[string]action{http.MethodGet: search, http.MethodPost: search},
		params: params(indexParams(), anyValue("from", "size", "sort", "_source", "_source_includes", "_source_excludes",
			"track_total_hits", "version", "seq_no_primary_term", "track_scores", "preference", "request_cache", "typed_keys",
			"allow_partial_search_results", "batched_reduce_size", "max_concurrent_shard_requests", "ccs_minimize_roundtrips",
			"pre_filter_shard_size"),
			map[string][]string{"search_type": {"query_then_fetch"}}),
	})
	both(routes, apiCount, endpoint{
		methods: map[string]action{http.MethodGet: count, http.MethodPost: count},
		params:  params(indexParams(), anyValue("preference")),
	})

	routes[routeKey{api: apiDeleteByQuery, hasIndex: true}] = endpoint{
		methods: map[string]action{http.MethodPost: deleteByQuery},
		params: params(indexParams(), anyValue("refresh", "conflicts", "slices", "scroll_size", "wait_for_active_shards", "preference"),
			map[string][]string{"wait_for_completion": {paramTrue, ""}}),
	}
}

// Cluster and index actions.

func acknowledged() (*reply, error) { return ok(map[string]any{fieldAck: true}) }

func info(c *call) (*reply, error) { return ok(c.cluster.Info()) }

// health answers at once. A wait_for_status the cluster has not reached
// reports what a real wait ends with, a timeout.
func health(c *call) (*reply, error) {
	h, err := c.cluster.Health(c.index)
	if err != nil {
		return nil, err
	}

	rep := &reply{status: http.StatusOK, body: h}

	if c.query.Get("wait_for_status") == statusGreen && h.Status != statusGreen {
		h.TimedOut = true
		rep.status = http.StatusRequestTimeout
	}

	return rep, nil
}

func createIndex(c *call) (*reply, error) {
	if err := c.cluster.CreateIndex(c.index, c.body); err != nil {
		return nil, err
	}

	return ok(map[string]any{fieldAck: true, "shards_acknowledged": true, nameIndex: c.index})
}

func describeIndex(c *call) (*reply, error) {
	return c.describe(searchengine.IndexParts{Settings: true, Mappings: true, Aliases: true})
}

func getMapping(c *call) (*reply, error) { return c.describe(searchengine.IndexParts{Mappings: true}) }

func getSettings(c *call) (*reply, error) { return c.describe(searchengine.IndexParts{Settings: true}) }

func (c *call) describe(parts searchengine.IndexParts) (*reply, error) {
	desc, err := c.cluster.GetIndex(c.index, parts, c.resolve())
	if err != nil {
		return nil, err
	}

	return ok(desc)
}

func indexExists(c *call) (*reply, error) {
	if !c.cluster.IndexExists(c.index) {
		return &reply{status: http.StatusNotFound}, nil
	}

	return &reply{status: http.StatusOK}, nil
}

func deleteIndex(c *call) (*reply, error) {
	if err := c.cluster.DeleteIndex(c.index, c.resolve()); err != nil {
		return nil, err
	}

	return acknowledged()
}

func putMapping(c *call) (*reply, error) {
	if err := c.cluster.PutMapping(c.index, c.body, c.resolve()); err != nil {
		return nil, err
	}

	return acknowledged()
}

func putSettings(c *call) (*reply, error) {
	if err := c.cluster.PutSettings(c.index, c.body, c.resolve()); err != nil {
		return nil, err
	}

	return acknowledged()
}

func refresh(c *call) (*reply, error) {
	shards, err := c.cluster.Refresh(c.index, c.resolve())
	if err != nil {
		return nil, err
	}

	return ok(map[string]any{fieldShards: shards})
}

// Search actions.

// searchBody merges the URI search parameters into the request body, which
// they override.
func (c *call) searchBody() ([]byte, error) {
	body := map[string]json.RawMessage{}

	if len(c.body) > 0 {
		if err := json.Unmarshal(c.body, &body); err != nil || body == nil {
			return c.body, nil //nolint:nilerr // the engine reports the malformed body
		}
	}

	for _, name := range []string{"from", "size", "track_total_hits", "version", "seq_no_primary_term", "track_scores"} {
		if !c.query.Has(name) {
			continue
		}

		v := c.query.Get(name)
		if v == "" {
			v = paramTrue
		}

		body[name] = marshalString(v)
	}

	if s := c.query.Get("sort"); s != "" {
		body["sort"] = sortParam(s)
	}

	if f, given := c.sourceParams(); given {
		body["_source"] = sourceBody(f)
	}

	return json.Marshal(body)
}

func marshalString(s string) json.RawMessage {
	raw, _ := json.Marshal(s) //nolint:errchkjson // a string always marshals

	return raw
}

// sortParam turns "field:desc,other" into a body sort.
func sortParam(s string) json.RawMessage {
	list := []map[string]string{}

	for part := range strings.SplitSeq(s, ",") {
		name, order, hasOrder := strings.Cut(part, ":")
		if !hasOrder {
			order = "asc"
			if name == "_score" {
				order = orderDesc
			}
		}

		list = append(list, map[string]string{name: order})
	}

	raw, _ := json.Marshal(list) //nolint:errchkjson // strings always marshal

	return raw
}

func sourceBody(f searchengine.SourceFilter) json.RawMessage {
	var v any = map[string][]string{"includes": f.Includes, "excludes": f.Excludes}
	if f.Disabled {
		v = false
	}

	raw, _ := json.Marshal(v) //nolint:errchkjson // strings always marshal

	return raw
}

// sourceParams reads the _source query parameters.
func (c *call) sourceParams() (f searchengine.SourceFilter, given bool) {
	list := func(name string) []string {
		if v := c.query.Get(name); v != "" {
			given = true

			return strings.Split(v, ",")
		}

		return nil
	}

	f.Includes, f.Excludes = list("_source_includes"), list("_source_excludes")

	switch v := c.query.Get("_source"); v {
	case "":
	case paramTrue:
		given = true
	case paramFalse:
		return searchengine.SourceFilter{Disabled: true}, true
	default:
		f.Includes = append(f.Includes, list("_source")...)
	}

	return f, given
}

func search(c *call) (*reply, error) {
	body, err := c.searchBody()
	if err != nil {
		return nil, err
	}

	res, err := c.cluster.Search(c.index, body, c.resolve())
	if err != nil {
		return nil, err
	}

	return ok(res)
}

func count(c *call) (*reply, error) {
	n, shards, err := c.cluster.Count(c.index, c.body, c.resolve())
	if err != nil {
		return nil, err
	}

	return ok(map[string]any{"count": n, fieldShards: shards})
}

func deleteByQuery(c *call) (*reply, error) {
	res, err := c.cluster.DeleteByQuery(c.index, c.body, c.resolve())
	if err != nil {
		return nil, err
	}

	return ok(res)
}
