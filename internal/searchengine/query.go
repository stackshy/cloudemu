package searchengine

import (
	"encoding/json"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pathfilter"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

const (
	maxBoolDepth   = 20
	maxClauseCount = 1024

	keyBoost    = "boost"
	keyQuery    = "query"
	keyValue    = "value"
	keyMust     = "must"
	keyFilter   = "filter"
	keyShould   = "should"
	keyMustNot  = "must_not"
	keyMinMatch = "minimum_should_match"
	keyOperator = "operator"

	fieldID = "_id"
)

// matcher decides whether a document matches a query and how well.
type matcher func(d *Document) (score float64, ok bool)

// queryCompiler turns a query into a matcher for one index: field types and
// term statistics differ between indexes.
type queryCompiler struct {
	x   *Index
	now time.Time
	// scale is the constant factor of the engine version's BM25 scores.
	scale float64

	// wholeLimit is set when the engine limits the clauses of a whole query.
	wholeLimit bool
	// last is the shape of the query compiled last.
	last clauseShape
	// overflow is the first clause limit error found; a malformed query is
	// reported before it.
	overflow *cerrors.Error
}

// newQuery prepares the compilation of a query for one index.
func (v View) newQuery(x *Index) *queryCompiler {
	const (
		firstUnscaled   = 3
		firstWholeLimit = 2
	)

	q := &queryCompiler{x: x, now: v.Clock.Now(), scale: 1, wholeLimit: !v.Version.Elasticsearch && v.Version.Major >= firstWholeLimit}

	// LegacyBM25Similarity multiplies by (k1 + 1). OpenSearch 3 replaced it
	// (https://github.com/opensearch-project/OpenSearch/pull/17306).
	if v.Version.Elasticsearch || v.Version.Major < firstUnscaled {
		q.scale = bm25K1 + 1
	}

	return q
}

func matchNone(*Document) (score float64, ok bool) { return 0, false }

// constant scores every document ok accepts with boost.
func constant(boost float64, ok func(d *Document) bool) matcher {
	return func(d *Document) (float64, bool) {
		if ok(d) {
			return boost, true
		}

		return 0, false
	}
}

// compile compiles a query object.
func (q *queryCompiler) compile(raw any, depth int) (matcher, error) {
	q.last = clauseShape{}

	obj, ok := raw.(map[string]any)

	switch {
	case !ok:
		return nil, parsing("[_na] query malformed, must start with start_object")
	case len(obj) == 0:
		return nil, illegal("query malformed, empty clause found")
	case len(obj) > 1:
		return nil, parsing("[%s] malformed query, expected [END_OBJECT] but found [FIELD_NAME]", slices.Min(slices.Collect(maps.Keys(obj))))
	}

	name := slices.Collect(maps.Keys(obj))[0]

	body, ok := obj[name].(map[string]any)
	if !ok {
		return nil, parsing("[%s] query malformed, no start_object after query name", name)
	}

	return q.dispatch(name, body, depth)
}

func (q *queryCompiler) dispatch(name string, body map[string]any, depth int) (matcher, error) {
	switch name {
	case queryMatchAll, queryMatchNone:
		return q.matchAll(name, body)
	case "bool":
		return q.boolQuery(body, depth)
	case "constant_score":
		return q.constantScore(body, depth)
	case queryMatch, queryMatchPhrase:
		return q.matchQuery(name, body)
	case "multi_match":
		return q.multiMatch(body)
	case "exists":
		return q.exists(body)
	case "ids":
		return q.ids(body)
	default:
		return q.termLevel(name, body)
	}
}

func (q *queryCompiler) termLevel(name string, body map[string]any) (matcher, error) {
	switch name {
	case "term":
		return q.term(body)
	case "terms":
		return q.terms(body)
	case "range":
		return q.rangeQuery(body)
	case queryPrefix, nameWildcard:
		return q.pattern(name, body)
	case "fuzzy", "regexp", "query_string", "simple_query_string", "match_phrase_prefix", "match_bool_prefix", "nested",
		"has_child", "has_parent", "parent_id", "dis_max", "boosting", "function_score", "script_score", nameScript,
		"more_like_this", "percolate", nameRankFeature, "distance_feature", "pinned", "terms_set", "type", "wrapper",
		"geo_bounding_box", "geo_distance", "geo_polygon", nameGeoShape, nameXYShape, queryKNN, "neural", "neural_sparse",
		"hybrid", "agentic", "template", "intervals", "span_term", "span_near", "span_first", "span_or", "span_not",
		"span_containing", "span_within", "span_multi", "span_field_masking", "common", "combined_fields":
		return nil, driver.Unsupported("the [%s] query", name)
	default:
		return nil, parsing("unknown query [%s]", name)
	}
}

// onlyKeys rejects a query parameter the engine does not implement.
func onlyKeys(query string, body map[string]any, allowed ...string) error {
	for _, k := range slices.Sorted(maps.Keys(body)) {
		if !slices.Contains(allowed, k) {
			return driver.Unsupported("the parameter [%s] of the [%s] query", k, query)
		}
	}

	return nil
}

// onlyScalars rejects an array or an object where a query takes one value.
func onlyScalars(query string, params map[string]any) error {
	for _, k := range slices.Sorted(maps.Keys(params)) {
		switch params[k].(type) {
		case []any:
			return parsing("[%s] unknown token [START_ARRAY] after [%s]", query, k)
		case map[string]any:
			return parsing("[%s] unknown token [START_OBJECT] after [%s]", query, k)
		}
	}

	return nil
}

func readBoost(body map[string]any) (float64, error) {
	raw, ok := body[keyBoost]
	if !ok {
		return 1, nil
	}

	return parseBoost(scalarString(raw))
}

func parseBoost(s string) (float64, error) {
	b, err := strconv.ParseFloat(s, 32)
	if err != nil || math.IsNaN(b) || math.IsInf(b, 0) {
		return 0, parsing("failed to parse [boost] value [%s]", s)
	}

	if b < 0 {
		return 0, illegal("negative [boost] are not allowed in [query], use a value between 0 and 1 to deboost")
	}

	return b, nil
}

func (q *queryCompiler) matchAll(name string, body map[string]any) (matcher, error) {
	if err := onlyKeys(name, body, keyBoost); err != nil {
		return nil, err
	}

	boost, err := readBoost(body)
	if err != nil || name == queryMatchNone {
		return matchNone, err
	}

	q.last = clauseShape{leaves: 1}

	return constant(boost, func(*Document) bool { return true }), nil
}

func (q *queryCompiler) constantScore(body map[string]any, depth int) (matcher, error) {
	if err := onlyKeys("constant_score", body, keyFilter, keyBoost); err != nil {
		return nil, err
	}

	if body[keyFilter] == nil {
		return nil, parsing("[constant_score] requires a 'filter' element")
	}

	boost, err := readBoost(body)
	if err != nil {
		return nil, err
	}

	inner, err := q.compile(body[keyFilter], depth)
	if err != nil {
		return nil, err
	}

	q.last.disjuncts = 0

	return constant(boost, func(d *Document) bool {
		_, ok := inner(d)

		return ok
	}), nil
}

// boolClauses are the compiled clauses of a bool query.
type boolClauses struct {
	must, filter, should, mustNot []matcher
	minShould                     int
	boost                         float64
}

func (q *queryCompiler) boolQuery(body map[string]any, depth int) (matcher, error) {
	if depth >= maxBoolDepth {
		return nil, illegal("The nested depth of the query exceeds the maximum nested depth for bool queries set in " +
			"[indices.query.bool.max_nested_depth]")
	}

	if err := onlyKeys("bool", body, keyMust, keyFilter, keyShould, keyMustNot, keyMinMatch, keyBoost); err != nil {
		return nil, err
	}

	var (
		b   boolClauses
		err error
	)

	shape := &boolShape{listed: map[string]int{}}

	// A malformed clause is reported before a malformed minimum.
	var minErr error
	if raw, ok := body[keyMinMatch]; ok {
		shape.minShould, minErr = minimumMatch(scalarString(raw), len(clauseList(body[keyShould])))
	}

	b.minShould = shape.minShould

	for key, dst := range map[string]*[]matcher{
		keyMust: &b.must, keyFilter: &b.filter, keyShould: &b.should, keyMustNot: &b.mustNot,
	} {
		if *dst, err = q.clauses(key, body[key], depth+1, shape); err != nil {
			return nil, err
		}
	}

	if b.boost, err = readBoost(body); err != nil {
		return nil, err
	}

	q.finishBool(shape, b.minShould, b.boost)

	return b.matcher(), minErr
}

// clauseList returns the clauses of a list of a bool query, which may be given
// as a single one.
func clauseList(raw any) []any {
	if raw == nil {
		return nil
	}

	if list, ok := raw.([]any); ok {
		return list
	}

	return []any{raw}
}

func (b *boolClauses) matcher() matcher {
	required := len(b.must) + len(b.filter)

	if required+len(b.should)+len(b.mustNot) == 0 {
		return constant(b.boost, func(*Document) bool { return true })
	}

	// Without a required clause at least one optional clause must match.
	if required == 0 && len(b.should) > 0 {
		b.minShould = max(b.minShould, 1)
	}

	return b.match
}

// clauses compiles one list of a bool query and adds it to the shape.
func (q *queryCompiler) clauses(key string, raw any, depth int, shape *boolShape) ([]matcher, error) {
	if raw == nil {
		return nil, nil
	}

	list := clauseList(raw)
	shape.listed[key] = len(list)
	shape.total += len(list)

	if shape.total > maxClauseCount {
		return nil, q.x.shardError("failed to create query: maxClauseCount is set to %d", maxClauseCount)
	}

	out := make([]matcher, 0, len(list))
	seen := make(map[string]bool, len(list))
	repeats := key == keyShould && shape.minShould > 1

	for _, c := range list {
		m, err := q.compile(c, depth)
		if err != nil {
			return nil, err
		}

		out = append(out, m)

		if id := compactJSON(c); repeats || !seen[id] {
			seen[id] = true

			shape.add(key, q.last)
		}
	}

	return out, nil
}

func (b *boolClauses) match(d *Document) (score float64, ok bool) {
	for _, m := range b.mustNot {
		if _, hit := m(d); hit {
			return 0, false
		}
	}

	for _, m := range b.filter {
		if _, hit := m(d); !hit {
			return 0, false
		}
	}

	for _, m := range b.must {
		s, hit := m(d)
		if !hit {
			return 0, false
		}

		score += s
	}

	matched := 0

	for _, m := range b.should {
		if s, hit := m(d); hit {
			matched++
			score += s
		}
	}

	return score * b.boost, matched >= b.minShould
}

// minimumMatch evaluates a minimum_should_match of n clauses: a count or a
// percentage, negative meaning how many may be missing.
func minimumMatch(s string, n int) (int, error) {
	const percent = 100

	num, isPercent := strings.CutSuffix(strings.TrimSpace(s), "%")

	v, err := strconv.ParseInt(num, 10, 32)
	if err != nil {
		if strings.ContainsAny(s, "<") {
			return 0, driver.Unsupported("the minimum_should_match combination [%s]", s)
		}

		return 0, illegal("failed to parse [minimum_should_match] value [%s]", s)
	}

	count := int(v)
	if isPercent {
		count = count * n / percent
	}

	if v < 0 {
		count += n
	}

	return max(count, 0), nil
}

func (q *queryCompiler) ids(body map[string]any) (matcher, error) {
	if err := onlyKeys("ids", body, "values", keyBoost); err != nil {
		return nil, err
	}

	boost, err := readBoost(body)
	if err != nil {
		return nil, err
	}

	return q.idMatcher(stringList(body["values"]), boost), nil
}

func (q *queryCompiler) idMatcher(ids []string, boost float64) matcher {
	q.last = clauseShape{leaves: 1}

	set := make(map[string]bool, len(ids))
	for _, id := range ids {
		set[id] = true
	}

	return constant(boost, func(d *Document) bool { return set[d.ID] })
}

func (q *queryCompiler) exists(body map[string]any) (matcher, error) {
	if err := onlyKeys("exists", body, "field", keyBoost); err != nil {
		return nil, err
	}

	name, ok := body["field"].(string)
	if !ok || name == "" {
		return nil, parsing("[exists] must be provided with a [field]")
	}

	boost, err := readBoost(body)
	if err != nil {
		return nil, err
	}

	if strings.HasPrefix(name, "_") || strings.Contains(name, "*") {
		return nil, driver.Unsupported("an [exists] query on [%s]", name)
	}

	names, err := q.fieldsUnder(name)
	if err != nil {
		return nil, err
	}

	for _, n := range names {
		if q.x.Schema.fields[n] != nil {
			q.last.leaves++
		}
	}

	return constant(boost, func(d *Document) bool {
		return slices.ContainsFunc(names, func(n string) bool { return d.Fields[n] != nil })
	}), nil
}

// fieldsUnder returns the fields whose presence makes name exist: itself, or
// every field below an object.
func (q *queryCompiler) fieldsUnder(name string) ([]string, error) {
	names := []string{name}

	if q.x.Schema.objects[name] != nil {
		names = slices.DeleteFunc(slices.Collect(maps.Keys(q.x.Schema.fields)), func(f string) bool {
			return !strings.HasPrefix(f, name+".")
		})
	}

	for _, n := range names {
		if f := q.x.Schema.fields[n]; f != nil && f.unsupported != "" {
			return nil, driver.Unsupported("an [exists] query on [%s]: %s", n, f.unsupported)
		}
	}

	return names, nil
}

// clause is the single-field form most queries share:
// {"<field>": <value>} or {"<field>": {"<key>": <value>, ...}}.
type clause struct {
	query, field string
	params       map[string]any
	boost        float64
}

// parseClause reads a single-field query. short is the parameter a bare value
// stands for.
func parseClause(query, short string, body map[string]any, allowed ...string) (*clause, error) {
	if len(body) != 1 {
		return nil, parsing("[%s] query doesn't support multiple fields or a missing field", query)
	}

	c := &clause{query: query}

	for name, raw := range body {
		c.field = name

		switch v := raw.(type) {
		case map[string]any:
			c.params = v
		case []any:
			return nil, parsing("[%s] query does not support array of values", query)
		default:
			if short == "" {
				return nil, parsing("[%s] query malformed, no start_object after field name [%s]", query, name)
			}

			c.params = map[string]any{short: v}
		}
	}

	if err := onlyKeys(query, c.params, append(allowed, short, keyBoost)...); err != nil {
		return nil, err
	}

	if short != "" && c.params[short] == nil {
		return nil, illegal("value cannot be null")
	}

	if err := onlyScalars(query, c.params); err != nil {
		return nil, err
	}

	var err error

	c.boost, err = readBoost(c.params)

	return c, err
}

// lookup resolves a queried field. A nil field means the index does not map
// it, so nothing matches.
func (q *queryCompiler) lookup(name string) (*field, error) {
	if strings.HasPrefix(name, "_") && q.x.Schema.fields[name] == nil {
		return nil, driver.Unsupported("a query on the metadata field [%s]", name)
	}

	f := q.x.Schema.fields[name]

	switch {
	case f == nil:
		return nil, nil //nolint:nilnil // an unmapped field is not an error
	case f.unsupported != "":
		return nil, driver.Unsupported("a query on the field [%s]: %s", name, f.unsupported)
	case f.notIndexed:
		return nil, q.x.shardError("failed to create query: Cannot search on field [%s] since it is not indexed.", name)
	}

	return f, nil
}

func (q *queryCompiler) term(body map[string]any) (matcher, error) {
	c, err := parseClause("term", keyValue, body)
	if err != nil {
		return nil, err
	}

	if c.field == fieldID {
		return q.idMatcher(stringList(c.params[keyValue]), c.boost), nil
	}

	f, err := q.lookup(c.field)
	if err != nil || f == nil {
		return matchNone, err
	}

	return q.exact(f, c.params[keyValue], c.boost)
}

// exact matches one unanalyzed value.
func (q *queryCompiler) exact(f *field, v any, boost float64) (matcher, error) {
	q.last = clauseShape{leaves: 1}

	switch f.kind {
	case kindText, kindKeyword, kindBoolean:
		s, err := q.termText(f, v)
		if err != nil {
			return nil, err
		}

		return q.scoredTerms(f, []string{s}, boost, 1), nil
	default:
		in, err := q.exactRange(f, v)
		if err != nil {
			return nil, err
		}

		return constant(boost, func(d *Document) bool { return in.matches(d.Fields[f.name]) }), nil
	}
}

func (q *queryCompiler) termText(f *field, v any) (string, error) {
	s := scalarString(v)

	switch v.(type) {
	case map[string]any, []any:
		return "", parsing("[term] query does not support array or object values")
	}

	if f.kind == kindBoolean {
		b, ok := boolTerm(v)
		if !ok {
			return "", q.x.shardError("failed to create query: Can't parse boolean value [%s], expected [true] or [false]", s)
		}

		return b, nil
	}

	return s, nil
}

// exactRange is the interval one numeric or date value stands for: a date
// without a time covers its day.
func (q *queryCompiler) exactRange(f *field, v any) (*interval, error) {
	lo, err := q.bound(f, v, false)
	if err != nil {
		return nil, err
	}

	if f.kind == kindScaledFloat {
		lo.f = f.scaled(lo.f) // one value is rounded as an indexed one is
	}

	hi := lo

	if f.kind == kindDate {
		if hi, err = q.bound(f, v, true); err != nil {
			return nil, err
		}
	}

	return &interval{lo: &lo, hi: &hi, loIncl: true, hiIncl: true}, nil
}

// bound parses a numeric or date value of a query.
func (q *queryCompiler) bound(f *field, v any, roundUp bool) (number, error) {
	s := scalarString(v)

	if f.kind == kindDate {
		ms, ok := resolveDate(s, f.formats, q.now, roundUp)
		if !ok {
			return number{}, q.x.shardFailure("parse_exception", "failed to parse date field [%s] with format [%s]", s, f.formats)
		}

		return intNumber(ms), nil
	}

	n, why := f.parseNumber(numberText(v), false)
	if why != "" {
		return number{}, q.x.shardError("failed to create query: %s", why)
	}

	return n, nil
}

func (q *queryCompiler) terms(body map[string]any) (matcher, error) {
	boost, err := readBoost(body)
	if err != nil {
		return nil, err
	}

	rest := maps.Clone(body)
	delete(rest, keyBoost)

	if len(rest) != 1 {
		return nil, parsing("[terms] query requires exactly one field")
	}

	limit, err := q.x.boundedSetting(settingMaxTerms, defaultMaxTerms, 1)
	if err != nil {
		return nil, err
	}

	for name, raw := range rest {
		list, ok := raw.([]any)

		switch {
		case !ok:
			if _, lookup := raw.(map[string]any); lookup {
				return nil, driver.Unsupported("a terms lookup")
			}

			return nil, parsing("[terms] query does not support [%s]", name)
		case len(list) > limit:
			return nil, q.x.shardError("failed to create query: The number of terms [%d] used in the Terms Query request has exceeded "+
				"the allowed maximum of [%d]. This maximum can be set by changing the [%s] index level setting.",
				len(list), limit, settingMaxTerms)
		case name == fieldID:
			return q.idMatcher(stringList(list), boost), nil
		}

		return q.anyOf(name, list, boost)
	}

	return matchNone, nil
}

// anyOf matches a document holding any of the values, with a constant score.
func (q *queryCompiler) anyOf(name string, list []any, boost float64) (matcher, error) {
	f, err := q.lookup(name)
	if err != nil || f == nil {
		return matchNone, err
	}

	q.last = clauseShape{leaves: 1}
	texts := map[string]bool{}

	var ranges []*interval

	for _, v := range list {
		switch f.kind {
		case kindText, kindKeyword, kindBoolean:
			s, err := q.termText(f, v)
			if err != nil {
				return nil, err
			}

			texts[s] = true
		default:
			in, err := q.exactRange(f, v)
			if err != nil {
				return nil, err
			}

			ranges = append(ranges, in)
		}
	}

	return constant(boost, func(d *Document) bool {
		fd := d.Fields[f.name]
		if fd == nil {
			return false
		}

		return slices.ContainsFunc(fd.tokens, func(t token) bool { return texts[t.term] }) ||
			slices.ContainsFunc(ranges, func(in *interval) bool { return in.matches(fd) })
	}), nil
}

// interval is a numeric range; a nil end is open.
type interval struct {
	lo, hi         *number
	loIncl, hiIncl bool
}

func (in *interval) matches(fd *fieldData) bool {
	return fd != nil && slices.ContainsFunc(fd.nums, in.contains)
}

func (in *interval) contains(n number) bool {
	if in.lo != nil {
		if c := n.compare(*in.lo); c < 0 || (c == 0 && !in.loIncl) {
			return false
		}
	}

	if in.hi != nil {
		if c := n.compare(*in.hi); c > 0 || (c == 0 && !in.hiIncl) {
			return false
		}
	}

	return true
}

const (
	boundGT  = "gt"
	boundGTE = "gte"
	boundLT  = "lt"
	boundLTE = "lte"
)

func (q *queryCompiler) rangeQuery(body map[string]any) (matcher, error) {
	c, err := parseClause("range", "", body, boundGT, boundGTE, boundLT, boundLTE)
	if err != nil {
		return nil, err
	}

	f, err := q.lookup(c.field)
	if err != nil || f == nil {
		return matchNone, err
	}

	q.last = clauseShape{leaves: 1}

	if f.kind == kindText || f.kind == kindKeyword || f.kind == kindBoolean {
		return textRange(f.name, c), nil
	}

	in, err := q.interval(f, c)
	if err != nil {
		return nil, err
	}

	return constant(c.boost, func(d *Document) bool { return in.matches(d.Fields[f.name]) }), nil
}

func (q *queryCompiler) interval(f *field, c *clause) (*interval, error) {
	in := &interval{}

	for _, op := range []string{boundGT, boundGTE, boundLT, boundLTE} {
		v := c.params[op]
		if v == nil {
			continue
		}

		// A date without a time widens gt and lte to the end of its day.
		n, err := q.bound(f, v, op == boundGT || op == boundLTE)
		if err != nil {
			return nil, err
		}

		if op == boundGT || op == boundGTE {
			in.lo, in.loIncl = &n, op == boundGTE
		} else {
			in.hi, in.hiIncl = &n, op == boundLTE
		}
	}

	return in, nil
}

// textRange compares terms in byte order.
func textRange(name string, c *clause) matcher {
	return anyTerm(name, c.boost, func(term string) bool {
		for op, v := range c.params {
			if v != nil && !withinBound(op, strings.Compare(term, scalarString(v))) {
				return false
			}
		}

		return true
	})
}

// withinBound reports whether a term that compares as c to a bound is inside.
func withinBound(op string, c int) bool {
	switch op {
	case boundGT:
		return c > 0
	case boundGTE:
		return c >= 0
	case boundLT:
		return c < 0
	case boundLTE:
		return c <= 0
	default:
		return true
	}
}

func anyTerm(name string, boost float64, ok func(term string) bool) matcher {
	return constant(boost, func(d *Document) bool {
		fd := d.Fields[name]

		return fd != nil && slices.ContainsFunc(fd.tokens, func(t token) bool { return ok(t.term) })
	})
}

// pattern runs the prefix and wildcard queries.
func (q *queryCompiler) pattern(name string, body map[string]any) (matcher, error) {
	c, err := parseClause(name, keyValue, body)
	if err != nil {
		return nil, err
	}

	f, err := q.lookup(c.field)
	if err != nil || f == nil {
		return matchNone, err
	}

	if f.kind != kindText && f.kind != kindKeyword {
		return nil, q.x.shardError("Can only use %s queries on keyword, text and wildcard fields - not on [%s] which is of type [%s]",
			name, f.name, f.kind)
	}

	q.last = clauseShape{leaves: 1}
	want := scalarString(c.params[keyValue])

	return anyTerm(f.name, c.boost, func(t string) bool {
		if name == queryPrefix {
			return strings.HasPrefix(t, want)
		}

		return pathfilter.Glob(want, t, true)
	}), nil
}

// jsonFloat renders a score the way the API does, as a 32-bit float.
func jsonFloat(f float64) json.Number {
	return json.Number(strconv.FormatFloat(float64(float32(f)), 'g', -1, 32))
}
