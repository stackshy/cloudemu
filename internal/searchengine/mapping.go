package searchengine

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

// Mapping keys and field types the engine interprets.
const (
	keyProperties = "properties"
	keyDynamic    = "dynamic"
	keyFields     = "fields"
	keyFormat     = "format"
	keyAnalyzer   = "analyzer"

	kindText    = "text"
	kindKeyword = "keyword"
	kindLong    = "long"
	kindFloat   = "float"
	kindBoolean = "boolean"
	kindDate    = "date"
	kindObject  = "object"
	kindNested  = "nested"

	dynamicTrue   = "true"
	dynamicStrict = "strict"
)

const (
	defaultFieldLimit = 1000
	defaultDepthLimit = 20
	// dynamicIgnoreAbove is the ignore_above dynamic mapping gives the keyword
	// sub-field of a string.
	dynamicIgnoreAbove = 256
)

// field is one searchable name: a mapped field or a multi-field of one.
type field struct {
	name, kind string
	// unsupported says why the engine cannot search the field ("" when it can).
	unsupported     string
	notIndexed      bool
	noDocValues     bool
	stored          bool
	fielddata       bool // a text field that can be sorted on
	ignoreAbove     int  // in UTF-16 units
	nullValue       any
	analyzer        string
	searchAnalyzer  string
	quoteAnalyzer   string // the search analyzer of phrases
	noNorms         bool
	scalingFactor   float64
	formats         string
	noCoerce        bool
	ignoreMalformed bool
	copyTo          []string
}

// object is a JSON object container in the mapping.
type object struct {
	dynamic  string
	disabled bool
	nested   bool
}

// Schema is the compiled form of an index mapping.
type Schema struct {
	// fields holds every searchable name, including multi-fields.
	fields map[string]*field
	// bySource lists the fields fed by a source path: the field itself and its
	// multi-fields.
	bySource map[string][]*field
	objects  map[string]*object
}

// compiler builds a schema from a mapping tree.
type compiler struct {
	out       *Schema
	analyzers map[string]bool
	// noCoerce and ignoreMalformed are the index-wide defaults of the parameters.
	noCoerce, ignoreMalformed bool
}

// LoadMapping validates a mapping tree and compiles it.
func (x *Index) LoadMapping(root map[string]any) (*Schema, error) {
	c := &compiler{
		out: &Schema{
			fields: map[string]*field{}, bySource: map[string][]*field{},
			objects: map[string]*object{"": {dynamic: dynamicTrue}},
		},
		analyzers:       map[string]bool{},
		noCoerce:        scalarString(x.Settings[settingCoerce]) == dynamicFalse,
		ignoreMalformed: scalarString(x.Settings[settingIgnoreMalformed]) == dynamicTrue,
	}

	for k := range x.Settings {
		if name, ok := strings.CutPrefix(k, "index.analysis.analyzer."); ok {
			name, _, _ = strings.Cut(name, ".")
			c.analyzers[name] = true
		}
	}

	for k, v := range root {
		if err := c.rootParam(k, v); err != nil {
			return nil, err
		}
	}

	props, err := asProperties(root[keyProperties], "_doc")
	if err != nil {
		return nil, err
	}

	if err := c.properties(props, "", object{dynamic: c.out.objects[""].dynamic}); err != nil {
		return nil, err
	}

	c.markCopyTargets()

	return c.out, nil
}

// CompileMapping compiles a mapping that a request asks for, which must fit the
// index's field limit.
func (x *Index) CompileMapping(root map[string]any) (*Schema, error) {
	sch, err := x.LoadMapping(root)
	if err != nil {
		return nil, err
	}

	limit, err := x.boundedSetting(settingFieldLimit, defaultFieldLimit, 0)
	if err != nil {
		return nil, err
	}

	if len(sch.fields)+len(sch.objects)-1 > limit {
		return nil, illegal("Limit of total fields [%d] has been exceeded", limit)
	}

	return sch, x.checkDepth(sch)
}

// checkDepth checks the nesting of the objects of a mapping. The fields of the
// root are at depth 1.
func (x *Index) checkDepth(sch *Schema) error {
	limit, err := x.depthLimit()
	if err != nil {
		return err
	}

	for _, path := range slices.Sorted(maps.Keys(sch.objects)) {
		if path != "" && strings.Count(path, ".")+2 > limit {
			return illegal("Limit of mapping depth [%d] has been exceeded due to object field [%s]", limit, path)
		}
	}

	return nil
}

func (c *compiler) rootParam(k string, v any) error {
	switch k {
	case keyProperties, "_meta":
		return nil
	case "date_detection":
		_, err := objectFlag(k, v)

		return err
	case keyDynamic:
		d, err := dynamicValue(v)
		c.out.objects[""].dynamic = d

		return err
	case "dynamic_templates", "_routing", keySource, "numeric_detection", "dynamic_date_formats", "runtime", nameDerived:
		return driver.Unsupported("the mapping parameter [%s]", k)
	default:
		return mapperParsing("Root mapping definition has unsupported parameters:  [%s : %s]", k, compactJSON(v))
	}
}

func dynamicValue(v any) (string, error) {
	switch s := scalarString(v); s {
	case dynamicTrue, dynamicFalse, dynamicStrict:
		return s, nil
	default:
		return "", driver.Unsupported("the mapping parameter [dynamic: %s]", s)
	}
}

func asProperties(v any, owner string) (map[string]any, error) {
	if v == nil {
		return map[string]any{}, nil
	}

	props, ok := v.(map[string]any)
	if !ok {
		return nil, mapperParsing("Expected map for property [properties] on field [%s] but got a class %T", owner, v)
	}

	return props, nil
}

func (c *compiler) properties(props map[string]any, prefix string, parent object) error {
	for name, raw := range props {
		def, ok := raw.(map[string]any)
		if !ok {
			return mapperParsing("Expected map for property [fields] on field [%s] but got a class %T", name, raw)
		}

		if name == "" {
			return mapperParsing("field name cannot be an empty string")
		}

		if err := c.property(prefix+name, name, def, parent); err != nil {
			return err
		}
	}

	return nil
}

func (c *compiler) property(path, name string, def map[string]any, parent object) error {
	kind, hasType := def[keyType].(string)

	if !hasType && !objectShaped(def) {
		return mapperParsing("No type specified for field [%s]", name)
	}

	if !hasType || kind == kindObject || kind == kindNested {
		return c.object(path, name, kind, def, parent)
	}

	f, err := c.leaf(path, name, kind, def)
	if err != nil {
		return err
	}

	if parent.nested {
		f.unsupported = "fields of a nested object"
	}

	c.add(path, f)

	return c.multiFields(path, def, f, parent.nested)
}

// objectShaped reports whether a definition without a type describes an object.
func objectShaped(def map[string]any) bool {
	return len(def) == 0 || def[keyProperties] != nil || def[keyDynamic] != nil || def["enabled"] != nil
}

// multiFields adds the sub-fields of a field, fed by the same source value.
func (c *compiler) multiFields(path string, def map[string]any, f *field, nested bool) error {
	subs, _ := def[keyFields].(map[string]any)
	for sub, raw := range subs {
		subDef, _ := raw.(map[string]any)
		subKind, _ := subDef[keyType].(string)

		if subKind == "" {
			return mapperParsing("no type specified for property [%s]", sub)
		}

		sf, err := c.leaf(path+"."+sub, sub, subKind, subDef)
		if err != nil {
			return err
		}

		if nested {
			sf.unsupported = f.unsupported
		}

		c.add(path, sf)
	}

	return nil
}

func (c *compiler) add(source string, f *field) {
	c.out.fields[f.name] = f
	c.out.bySource[source] = append(c.out.bySource[source], f)
}

func (c *compiler) object(path, name, kind string, def map[string]any, parent object) error {
	obj := object{dynamic: parent.dynamic, disabled: parent.disabled, nested: parent.nested || kind == kindNested}

	for k, v := range def {
		switch k {
		case keyType, keyProperties:
		case keyDynamic:
			d, err := dynamicValue(v)
			if err != nil {
				return err
			}

			obj.dynamic = d
		case "enabled":
			if err := obj.enable(name, v); err != nil {
				return err
			}
		case "include_in_parent", "include_in_root":
			return driver.Unsupported("the mapping parameter [%s]", k)
		default:
			return mapperParsing("Mapping definition for [%s] has unsupported parameters:  [%s : %s]", name, k, compactJSON(v))
		}
	}

	c.out.objects[path] = &obj

	props, err := asProperties(def[keyProperties], name)
	if err != nil {
		return err
	}

	return c.properties(props, path+".", obj)
}

// enable applies the "enabled" parameter of an object.
func (o *object) enable(name string, v any) error {
	on, err := objectFlag(name+".enabled", v)
	o.disabled = o.disabled || !on

	return err
}

// objectFlag reads a boolean parameter of an object or of the whole mapping.
func objectFlag(name string, v any) (bool, error) {
	on, err := boolOption(v)
	if err != nil {
		return false, mapperParsing("Failed to parse mapping [_doc]: Could not convert [%s] to boolean", name)
	}

	return on, nil
}

// kindSupport reports whether the engine searches a field type, and whether
// OpenSearch has the type at all.
func kindSupport(kind string) (searchable, known bool) {
	switch kind {
	case kindText, kindKeyword, kindLong, kindFloat, kindBoolean, kindDate,
		kindInteger, kindShort, kindByte, kindDouble, kindScaledFloat:
		return true, true
	case "half_float", "unsigned_long", "ip", "binary", "alias", "date_nanos", "geo_point", nameGeoShape, "point", "shape",
		"xy_point", nameXYShape, "integer_range", "long_range", "float_range", "double_range", "date_range", "ip_range",
		"completion", "search_as_you_type", "token_count", "percolator", "join", nameRankFeature, "rank_features",
		"flat_object", "flattened", "match_only_text", "constant_keyword", nameWildcard, "knn_vector", "histogram",
		"sparse_vector", "semantic", "star_tree", nameDerived, "murmur3", keyVersion:
		return false, true
	default:
		return false, false
	}
}

func (c *compiler) leaf(path, name, kind string, def map[string]any) (*field, error) {
	searchable, known := kindSupport(kind)
	if !known {
		return nil, mapperParsing("No handler for type [%s] declared on field [%s]", kind, name)
	}

	f := &field{name: path, kind: kind, formats: defaultDateFormat, ignoreAbove: math.MaxInt32}
	if !searchable {
		f.unsupported = "the field type [" + kind + "]"

		return f, nil
	}

	if !slices.Contains([]string{kindText, kindKeyword, kindBoolean}, kind) {
		f.noCoerce, f.ignoreMalformed = c.noCoerce, c.ignoreMalformed
	}

	return f, c.params(f, name, def)
}

// params applies the parameters of a field definition to f.
func (c *compiler) params(f *field, name string, def map[string]any) error {
	for _, k := range slices.Sorted(maps.Keys(def)) {
		v := def[k]
		if k == keyType || k == keyFields || v == nil {
			continue
		}

		if err := c.param(f, name, k, v); err != nil {
			return err
		}
	}

	return c.complete(f, name)
}

// complete checks the parameters of a field together and fills in the analyzers.
func (c *compiler) complete(f *field, name string) error {
	if f.kind == kindScaledFloat && f.scalingFactor <= 0 {
		return mapperParsing("Field [%s] misses required parameter [scaling_factor]", name)
	}

	if f.fielddata && f.notIndexed {
		return illegal("Cannot enable fielddata on a [text] field that is not indexed: [%s]", f.name)
	}

	if f.kind == kindText {
		c.defaultAnalyzers(f)
	}

	return nil
}

// defaultAnalyzers fills the analyzers a text field does not name. An index can
// define its own default for each.
func (c *compiler) defaultAnalyzers(f *field) {
	for _, a := range []struct {
		custom string
		name   *string
		def    *string
	}{
		{analyzerDefault, &f.analyzer, new(string)},
		{"default_search", &f.searchAnalyzer, &f.analyzer},
		{"default_search_quoted", &f.quoteAnalyzer, &f.searchAnalyzer},
	} {
		if *a.name != "" {
			continue
		}

		if c.analyzers[a.custom] && f.unsupported == "" {
			f.unsupported = "a custom " + a.custom + " analyzer"
		}

		*a.name = *a.def
	}
}

// param applies one mapping parameter to f.
func (c *compiler) param(f *field, name, k string, v any) error {
	s := scalarString(v)

	switch k {
	case paramDocValues, paramStore, paramGlobalOrdinals, paramFielddata, "index_phrases", paramCoerce, paramNorms, keyIndex,
		paramIgnoreMalformed:
		return f.flag(k, v)
	case paramMeta, "term_vector", "index_prefixes", "fielddata_frequency_filter":
		// These change neither matching nor scoring.
	case keyAnalyzer, paramSearchAnalyzer, paramQuoteAnalyzer:
		return c.analyzerParam(f, k, s)
	case keyFormat:
		f.setFormats(s)
	case paramIgnoreAbove, paramScalingFactor:
		return f.numericParam(name, k, s)
	case paramNullValue:
		f.nullValue = v
	case paramCopyTo:
		f.copyTo = stringList(v)
	case paramEnrichment:
		f.setEnrichment(v)
	case "normalizer", "similarity", "index_options", "position_increment_gap", "split_queries_on_whitespace",
		"locale", nameScript, "on_script_error":
		f.unsupported = "the mapping parameter [" + k + "]"
	default:
		return mapperParsing("Mapping definition for [%s] has unsupported parameters:  [%s : %s]", name, k, compactJSON(v))
	}

	return nil
}

func (f *field) setFormats(formats string) {
	f.formats = formats

	if bad := unsupportedDateFormat(formats); bad != "" {
		f.unsupported = "the date format [" + bad + "]"
	}
}

func (f *field) setEnrichment(v any) {
	opts, _ := v.(map[string]any)
	if scalarString(opts[keyStatus]) != "DISABLED" {
		f.unsupported = "semantic enrichment"
	}
}

// flag applies a boolean parameter. Those that change neither matching nor
// scoring are only stored.
func (f *field) flag(k string, v any) error {
	on, err := boolOption(v)
	if err != nil {
		return mapperParsing("Failed to parse mapping [_doc]: %s", cerrors.Message(err))
	}

	switch k {
	case keyIndex:
		f.notIndexed = !on
	case paramDocValues:
		f.noDocValues = !on
	case paramStore:
		f.stored = on
	case paramFielddata:
		f.fielddata = f.kind == kindText && on
	case paramNorms:
		f.noNorms = !on
	case paramCoerce:
		f.noCoerce = !on
	case paramIgnoreMalformed:
		f.ignoreMalformed = on
	}

	return nil
}

func (f *field) numericParam(name, k, s string) error {
	n, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return mapperParsing("Failed to parse mapping [_doc]: Failed to parse value [%s] for [%s] on field [%s]", s, k, name)
	}

	switch {
	case math.IsNaN(n) || math.IsInf(n, 0):
		return mapperParsing("Failed to parse mapping [_doc]: [%s] must be a finite number, got [%s] on field [%s]", k, s, name)
	case k == paramScalingFactor:
		f.scalingFactor = n
	case n < 0:
		return illegal("[ignore_above] must be positive, got [%s]", s)
	default:
		f.ignoreAbove = int(min(n, math.MaxInt32))
	}

	return nil
}

func (c *compiler) analyzerParam(f *field, k, s string) error {
	supported, builtin := analyzerSupport(s)

	switch {
	case c.analyzers[s] || (builtin && !supported):
		f.unsupported = "the analyzer [" + s + "]"
	case !supported:
		return mapperParsing("Failed to parse mapping [_doc]: analyzer [%s] has not been configured in mappings", s)
	case k == keyAnalyzer:
		f.analyzer = s
	case k == paramSearchAnalyzer:
		f.searchAnalyzer = s
	default:
		f.quoteAnalyzer = s
	}

	return nil
}

// markCopyTargets makes the target of a copy_to unsearchable: its values are
// not copied.
func (c *compiler) markCopyTargets() {
	const why = "the target of a copy_to parameter"

	for _, f := range c.out.fields {
		for _, target := range f.copyTo {
			if t := c.out.fields[target]; t != nil {
				t.unsupported = why
			} else {
				c.out.fields[target] = &field{name: target, kind: kindText, unsupported: why}
			}
		}
	}
}

// MergeMapping merges update into a copy of base, rejecting a change of an
// existing field that OpenSearch does not allow.
func MergeMapping(base, update map[string]any) (map[string]any, error) {
	out := CloneMap(base)

	for k, v := range update {
		if k != keyProperties {
			out[k] = v
		}
	}

	props, err := asProperties(update[keyProperties], "_doc")
	if err != nil || len(props) == 0 {
		return out, err
	}

	cur, _ := out[keyProperties].(map[string]any)

	merged, err := mergeProperties(cur, props, "")
	out[keyProperties] = merged

	return out, err
}

func mergeProperties(cur, update map[string]any, prefix string) (map[string]any, error) {
	if cur == nil {
		cur = map[string]any{}
	}

	for name, raw := range update {
		def, ok := raw.(map[string]any)
		if !ok {
			return nil, mapperParsing("Expected map for property [fields] on field [%s] but got a class %T", name, raw)
		}

		old, exists := cur[name].(map[string]any)
		if !exists {
			cur[name] = CloneMap(def)

			continue
		}

		if err := mergeProperty(old, def, prefix+name); err != nil {
			return nil, err
		}
	}

	return cur, nil
}

func kindOf(def map[string]any) string {
	if k, ok := def[keyType].(string); ok {
		return k
	}

	return kindObject
}

func mergeProperty(old, def map[string]any, path string) error {
	oldKind, newKind := kindOf(old), kindOf(def)
	if oldKind != newKind {
		return illegal("mapper [%s] cannot be changed from type [%s] to type [%s]", path, oldKind, newKind)
	}

	for _, k := range slices.Sorted(maps.Keys(def)) {
		v := def[k]

		switch k {
		case keyProperties, keyFields:
			sub, err := asProperties(v, path)
			if err != nil {
				return err
			}

			cur, _ := old[k].(map[string]any)

			merged, err := mergeProperties(cur, sub, path+".")
			if err != nil {
				return err
			}

			old[k] = merged
		case paramIgnoreAbove, paramIgnoreMalformed, paramCoerce, paramMeta, paramSearchAnalyzer, paramQuoteAnalyzer, keyDynamic, paramCopyTo,
			paramFielddata, paramGlobalOrdinals, paramEnrichment:
			old[k] = v
		default:
			if compactJSON(old[k]) != compactJSON(v) {
				return illegal("Mapper for [%s] conflicts with existing mapper:\n\tCannot update parameter [%s] from [%s] to [%s]",
					path, k, scalarString(old[k]), scalarString(v))
			}
		}
	}

	return nil
}

// CloneMap deep-copies a JSON object.
func CloneMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = cloneValue(v)
	}

	return out
}

func cloneValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		return CloneMap(t)
	case []any:
		out := make([]any, len(t))
		for i := range t {
			out[i] = cloneValue(t[i])
		}

		return out
	default:
		return v
	}
}

func compactJSON(v any) string {
	b, err := EncodeJSON(v)
	if err != nil {
		return fmt.Sprint(v)
	}

	return string(b)
}

// scalarString renders a JSON scalar the way settings and parameters read it.
func scalarString(v any) string {
	switch t := v.(type) {
	case nil:
		return "null"
	case string:
		return t
	case json.Number:
		return t.String()
	case bool:
		return strconv.FormatBool(t)
	default:
		return compactJSON(v)
	}
}

// stringList reads a string or an array of strings.
func stringList(v any) []string {
	switch t := v.(type) {
	case nil:
		return nil
	case []any:
		out := make([]string, 0, len(t))
		for _, e := range t {
			out = append(out, scalarString(e))
		}

		return out
	default:
		return []string{scalarString(v)}
	}
}
