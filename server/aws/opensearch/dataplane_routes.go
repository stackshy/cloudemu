package opensearch

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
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
	formatJSON   = "json"
	colHealth    = "health"
	colUUIDAlias = "id"
	fieldAck     = "acknowledged"
	fieldShards  = "_shards"
	fieldIndex   = "_index"
	fieldID      = "_id"
	fieldError   = "error"
	fieldStatus  = "status"

	paramTrue              = "true"
	paramFalse             = "false"
	paramTimeout           = "timeout"
	paramIgnoreUnavailable = "ignore_unavailable"
	paramPartialResults    = "allow_partial_search_results"
	paramScrollSize        = "scroll_size"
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
type action func(ctx context.Context, c *call) (*reply, error)

// call is a routed request.
type call struct {
	os        driver.OpenSearch
	domain    string
	base      string // the path of the domain endpoint, "" for one with its own host
	accept    string // the Accept header
	index, id string
	query     url.Values
	body      []byte
}

// refuse reports a request that reaches no operation of the domain.
func (c *call) refuse(ctx context.Context, refusal error) (*reply, error) {
	return nil, c.os.RefuseRequest(ctx, c.domain, refusal)
}

func (c *call) flag(name string) bool {
	return c.query.Has(name) && c.query.Get(name) != paramFalse
}

func (c *call) indexes() driver.IndexSelector {
	return driver.IndexSelector{
		Names:             c.index,
		IgnoreUnavailable: c.flag(paramIgnoreUnavailable),
		ForbidNoIndices:   c.query.Get("allow_no_indices") == paramFalse,
	}
}

// parseRoute reads the path below an endpoint: /, /<api>, /<index>,
// /<index>/<api> or /<index>/<api>/<id>. The _cluster and _cat APIs put the
// index last.
func parseRoute(segs []string) (key routeKey, index, id string, err error) {
	if len(segs) == 0 {
		return routeKey{api: apiRoot}, "", "", nil
	}

	if segs[0] == "_cluster" || segs[0] == "_cat" {
		key, index = parseClusterRoute(segs)

		return key, index, "", nil
	}

	if !isAPIName(segs[0]) {
		index, key.hasIndex = segs[0], true
		segs = segs[1:]
	}

	if len(segs) > 0 && !isAPIName(segs[0]) {
		return key, "", "", driver.Unsupported("the mapping type [%s] in the path", segs[0])
	}

	const apiAndID = 2

	if len(segs) == apiAndID && key.hasIndex {
		key.api, key.hasID, id = segs[0], true, segs[1]
	} else {
		key.api = strings.Join(segs, "/")
	}

	return key, index, id, nil
}

// isAPIName reports whether a path element is an API rather than an index.
func isAPIName(seg string) bool { return strings.HasPrefix(seg, "_") && seg != allIndexes }

// parseClusterRoute reads /_cluster/<api>[/<index>] and /_cat/<api>[/<index>].
func parseClusterRoute(segs []string) (key routeKey, index string) {
	const withIndex = 3

	if len(segs) != withIndex {
		return routeKey{api: strings.Join(segs, "/")}, ""
	}

	return routeKey{api: segs[0] + "/" + segs[1], hasIndex: true}, segs[2]
}

// commonParams are accepted by every API. The ones that only affect waiting
// have no effect here, since every operation completes at once.
func commonParams() map[string][]string {
	return map[string][]string{
		"pretty": nil, "human": nil, "error_trace": nil, "filter_path": nil, paramTimeout: nil, "master_timeout": nil,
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
			return driver.Unsupported("the query parameter [%s=%s]", name, q.Get(name))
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
	return params(anyValue(paramIgnoreUnavailable, "allow_no_indices", "local"), map[string][]string{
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

// activeShards accepts the numbers of shard copies that are always active. A
// write that waits for more can time out, which is not implemented.
func activeShards() map[string][]string {
	return map[string][]string{"wait_for_active_shards": {"0", "1"}}
}

func addIndexRoutes(routes map[routeKey]endpoint) {
	routes[routeKey{hasIndex: true}] = endpoint{
		methods: map[string]action{
			http.MethodPut: createIndex, http.MethodGet: describeIndex, http.MethodHead: indexExists, http.MethodDelete: deleteIndex,
		},
		params: params(indexParams(), activeShards()),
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
	write := params(anyValue("refresh", "if_seq_no", "if_primary_term"), activeShards(),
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
		params:  params(anyValue("refresh"), activeShards()),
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
			paramPartialResults, "batched_reduce_size", "max_concurrent_shard_requests", "ccs_minimize_roundtrips",
			"pre_filter_shard_size"),
			map[string][]string{"search_type": {"query_then_fetch"}}),
	})
	both(routes, apiCount, endpoint{
		methods: map[string]action{http.MethodGet: count, http.MethodPost: count},
		params:  params(indexParams(), anyValue("preference")),
	})

	routes[routeKey{api: apiDeleteByQuery, hasIndex: true}] = endpoint{
		methods: map[string]action{http.MethodPost: deleteByQuery},
		params: params(indexParams(), activeShards(), anyValue("refresh", "conflicts", "slices", paramScrollSize, "preference"),
			map[string][]string{"wait_for_completion": {paramTrue, ""}}),
	}
}

// Cluster and index actions.

// replyWith turns the answer of an operation into a reply.
func replyWith[T any](body T, err error) (*reply, error) {
	if err != nil {
		return nil, err
	}

	return ok(body)
}

func acknowledge(err error) (*reply, error) {
	return replyWith(map[string]any{fieldAck: true}, err)
}

func info(ctx context.Context, c *call) (*reply, error) {
	return replyWith(c.os.GetClusterInfo(ctx, c.domain))
}

func health(ctx context.Context, c *call) (*reply, error) {
	sel := c.indexes()
	if !c.query.Has(paramIgnoreUnavailable) {
		sel.IgnoreUnavailable = true // the one API that skips a missing index by default
	}

	h, err := c.os.GetClusterHealth(ctx, c.domain, driver.ClusterHealthInput{
		IndexSelector: sel, WaitForStatus: c.query.Get("wait_for_status"),
	})
	if err != nil {
		return nil, err
	}

	return &reply{status: healthStatus(h), body: h}, nil
}

func createIndex(ctx context.Context, c *call) (*reply, error) {
	err := c.os.PutIndex(ctx, c.domain, c.index, c.body)

	return replyWith(map[string]any{fieldAck: true, "shards_acknowledged": true, nameIndex: c.index}, err)
}

func describeIndex(ctx context.Context, c *call) (*reply, error) {
	return replyWith(c.os.DescribeIndexes(ctx, c.domain,
		driver.DescribeIndexesInput{IndexSelector: c.indexes(), Settings: true, Mappings: true, Aliases: true}))
}

func getMapping(ctx context.Context, c *call) (*reply, error) {
	return replyWith(c.os.DescribeIndexes(ctx, c.domain, driver.DescribeIndexesInput{IndexSelector: c.indexes(), Mappings: true}))
}

func getSettings(ctx context.Context, c *call) (*reply, error) {
	return replyWith(c.os.DescribeIndexes(ctx, c.domain, driver.DescribeIndexesInput{IndexSelector: c.indexes(), Settings: true}))
}

func indexExists(ctx context.Context, c *call) (*reply, error) {
	exist, err := c.os.IndexesExist(ctx, c.domain, c.index)
	if err != nil {
		return nil, err
	}

	return &reply{status: foundStatus(exist)}, nil
}

func deleteIndex(ctx context.Context, c *call) (*reply, error) {
	return acknowledge(c.os.DeleteIndexes(ctx, c.domain, c.indexes()))
}

func putMapping(ctx context.Context, c *call) (*reply, error) {
	return acknowledge(c.os.PutIndexMapping(ctx, c.domain, c.indexes(), c.body))
}

func putSettings(ctx context.Context, c *call) (*reply, error) {
	return acknowledge(c.os.PutIndexSettings(ctx, c.domain, c.indexes(), c.body))
}

func refresh(ctx context.Context, c *call) (*reply, error) {
	shards, err := c.os.RefreshIndexes(ctx, c.domain, c.indexes())

	return replyWith(map[string]any{fieldShards: shards}, err)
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

	for _, name := range []string{"from", "size", "track_total_hits", "version", "seq_no_primary_term", "track_scores", paramTimeout} {
		if c.query.Has(name) {
			body[name] = queryValue(c.query.Get(name))
		}
	}

	if s := c.query.Get("sort"); s != "" {
		body["sort"] = sortParam(s)
	}

	if f, given := c.sourceParams(); given {
		body["_source"] = sourceBody(f)
	}

	return json.Marshal(body)
}

// queryValue is a parameter value in a JSON body. One without a value is a flag
// that is set.
func queryValue(s string) json.RawMessage {
	if s == "" {
		return json.RawMessage(paramTrue)
	}

	raw, _ := json.Marshal(s) //nolint:errchkjson // a string always marshals

	return raw
}

// sortParam turns "field:desc,other" into a body sort.
func sortParam(s string) json.RawMessage {
	list := []any{}

	for part := range strings.SplitSeq(s, ",") {
		if name, order, hasOrder := strings.Cut(part, ":"); hasOrder {
			list = append(list, map[string]string{name: order})
		} else {
			list = append(list, part)
		}
	}

	raw, _ := json.Marshal(list) //nolint:errchkjson // strings always marshal

	return raw
}

func sourceBody(f driver.SourceFilter) json.RawMessage {
	var v any = map[string][]string{"includes": f.Includes, "excludes": f.Excludes}
	if f.Disabled {
		v = false
	}

	raw, _ := json.Marshal(v) //nolint:errchkjson // strings always marshal

	return raw
}

// sourceParams reads the _source query parameters.
func (c *call) sourceParams() (f driver.SourceFilter, given bool) {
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
		return driver.SourceFilter{Disabled: true}, true
	default:
		f.Includes = append(f.Includes, list("_source")...)
	}

	return f, given
}

func search(ctx context.Context, c *call) (*reply, error) {
	body, err := c.searchBody()
	if err != nil {
		return c.refuse(ctx, err)
	}

	return replyWith(c.os.SearchDocuments(ctx, c.domain, driver.SearchInput{
		IndexSelector: c.indexes(), Body: body, RequireAllShards: c.query.Get(paramPartialResults) == paramFalse,
	}))
}

func count(ctx context.Context, c *call) (*reply, error) {
	return replyWith(c.os.CountDocuments(ctx, c.domain, c.indexes(), c.body))
}

func deleteByQuery(ctx context.Context, c *call) (*reply, error) {
	in := driver.DeleteByQueryInput{IndexSelector: c.indexes(), Body: c.body}

	if s := c.query.Get(paramScrollSize); s != "" {
		n, err := driver.ParseInt(paramScrollSize, s)
		if err != nil {
			return c.refuse(ctx, err)
		}

		in.ScrollSize = &n
	}

	return replyWith(c.os.DeleteDocumentsByQuery(ctx, c.domain, in))
}
