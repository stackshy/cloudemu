// Package searchengine reads the indexes and queries of the OpenSearch REST API:
// it compiles mappings, analyzes documents and runs queries over the indexes its
// caller holds. It keeps nothing itself; the clusters live in the provider. Its
// answers are the types of the opensearch driver and its errors name an
// OpenSearch error type; the server picks the statuses.
//
// It implements a core of the API exactly rather than all of it loosely. A
// query, parameter or mapping feature it does not implement returns an
// Unsupported error; it is never ignored. Known simplification: relevance scores
// use BM25 with the statistics of the whole index, which is what a one-shard
// index reports. Real scores on more shards use each shard's own statistics.
package searchengine

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/config"
)

// View is how a cluster looks at its indexes: the engine version it runs and
// its clock.
type View struct {
	Version Version
	Clock   config.Clock
}

// Index is what the engine reads of one index. Its owner keeps it unchanged
// while a call runs.
type Index struct {
	Name, UUID string
	// Settings are the "index."-prefixed dotted settings, and Mapping the mapping
	// that Schema is compiled from.
	Settings, Mapping map[string]any
	Schema            *Schema
	Docs              map[string]*Document
}

// Document is one stored document. It is never modified after it is stored.
type Document struct {
	ID           string
	Source       json.RawMessage
	Version, Seq int64
	Fields       Fields
}

// Fields are the indexed fields of a document by name.
type Fields map[string]*fieldData

// Names lists the fields.
func (f Fields) Names() []string { return slices.Sorted(maps.Keys(f)) }

// Keep drops the fields that names does not list.
func (f Fields) Keep(names []string) {
	maps.DeleteFunc(f, func(name string, _ *fieldData) bool { return !slices.Contains(names, name) })
}

// KeywordTerms returns the terms of the keyword fields. The mapping can change
// which values are too long for one (ignore_above), and a stored document keeps
// the terms it was indexed with.
func (x *Index) KeywordTerms(f Fields) map[string][]string {
	out := map[string][]string{}

	for name, fd := range f {
		if def := x.Schema.fields[name]; def == nil || def.kind != kindKeyword {
			continue
		}

		for _, t := range fd.tokens {
			out[name] = append(out[name], t.term)
		}
	}

	return out
}

// SetTerms puts back what KeywordTerms returned.
func (f Fields) SetTerms(terms map[string][]string) {
	for name, list := range terms {
		fd := &fieldData{}
		for _, t := range list {
			fd.tokens = append(fd.tokens, token{term: t})
		}

		f[name] = fd
	}
}

// PrimaryTerm is the primary term of every document: no shard ever fails over.
const PrimaryTerm = 1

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

// DocType is the "_type" of a response, or "" when it has none.
func (v Version) DocType() string {
	if v.HasTypes() {
		return docType
	}

	return ""
}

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
		v.Number = CompatVersion
	}

	return v
}

// CompatVersion is what a domain reports with override_main_response_version.
const CompatVersion = "7.10.2"

// InternalID is the numeric version OpenSearch stores in index settings.
func (v Version) InternalID() int {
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

// EncodeJSON is json.Marshal without the escaping of "<", ">" and "&", which
// OpenSearch does not do.
func EncodeJSON(v any) ([]byte, error) {
	var buf bytes.Buffer

	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)

	if err := enc.Encode(v); err != nil {
		return nil, err
	}

	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// Decode parses one JSON value, keeping numbers exact.
func Decode(raw []byte) (any, error) {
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
var errTrailing = errors.New(typeParsing + ": unexpected data after the JSON value")

// DecodeObject parses a JSON object; an empty body is an empty object.
func DecodeObject(raw []byte) (map[string]any, error) {
	if strings.TrimSpace(string(raw)) == "" {
		return map[string]any{}, nil
	}

	v, err := Decode(raw)
	if err != nil {
		return nil, parsing("Failed to parse the request body: %s", err)
	}

	obj, ok := v.(map[string]any)
	if !ok {
		return nil, parsing("Expected [START_OBJECT] but the request body is not a JSON object")
	}

	return obj, nil
}
