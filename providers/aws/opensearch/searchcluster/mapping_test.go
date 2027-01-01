package searchcluster

import (
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

const (
	illegalArgument = "illegal_argument_exception"
	mapperParsing   = "mapper_parsing_exception"
)

// refuse checks that index i refuses a document.
func refuse(t *testing.T, c *Cluster, doc, typ, why string) {
	t.Helper()

	_, err := c.IndexDocument("i", "refused", []byte(doc), WriteOptions{})
	if err == nil {
		t.Fatalf("%.80s was stored", doc)
	}

	wantError(t, err, cerrors.InvalidArgument, typ)

	cause := ""
	if f, _ := cerrors.DetailOf[driver.SearchFailure](err); f.Cause != nil {
		cause = f.Cause.Reason
	}

	if !strings.Contains(err.Error()+cause, why) {
		t.Fatalf("%.80s: %v (%s), want %q in it", doc, err, cause, why)
	}
}

func wantIDs(t *testing.T, c *Cluster, query, want string) {
	t.Helper()

	if got := strings.Join(searchIDs(t, c, `{"sort":["_doc"],"query":`+query+`}`), " "); got != want {
		t.Errorf("%s = %q, want %q", query, got, want)
	}
}

func TestDisabledObjectByDottedName(t *testing.T) {
	c, _ := newTestCluster(t)
	mustIndex(t, c, "i", `{"mappings":{"properties":{"off":{"type":"object","enabled":false,"properties":{"n":{"type":"long"}}}}}}`)
	put(t, c, "i", "1", `{"off.n":"no number","off.new":{"a":1},"off":{"n":"x"}}`)
	wantIDs(t, c, `{"exists":{"field":"off.n"}}`, "")
	wantIDs(t, c, `{"exists":{"field":"off.new.a"}}`, "")
}

func TestDynamicValuesThatConflict(t *testing.T) {
	c, _ := newTestCluster(t)
	put(t, c, "i", "1", `{"same":[1,2],"objects":[{"a":1},{"b":"x"},{}],"o.a":1,"o":{"b":2}}`)

	for _, doc := range []string{
		`{"f":[1,{"b":2}]}`, `{"f":[{"b":2},1]}`, `{"f":[1,2.5]}`, `{"f":[1,"x"]}`, `{"f":[{},1]}`, `{"f":["2024-01-01","2024/01/01"]}`,
		`{"f":1,"f.b":2}`,
	} {
		refuse(t, c, doc, illegalArgument, "[f]")
	}

	put(t, c, "i", "2", `{"f":"a refused document adds no field"}`)
}

func TestKeywordLimits(t *testing.T) {
	c, _ := newTestCluster(t)
	mustIndex(t, c, "i", `{"mappings":{"properties":{"k":{"type":"keyword","ignore_above":3},"none":{"type":"keyword","ignore_above":0},
		"long":{"type":"keyword"},"stored":{"type":"keyword","index":false,"doc_values":false}}}}`)
	put(t, c, "i", "1", `{"k":["abc","\ud83d\udc4b\ud83d\udc4b"],"none":["","x"]}`)
	put(t, c, "i", "2", `{"stored":"`+strings.Repeat("x", 32767)+`","long":"`+strings.Repeat("x", 32766)+`"}`)
	wantIDs(t, c, `{"term":{"k":"abc"}}`, "1")
	wantIDs(t, c, `{"term":{"k":"👋👋"}}`, "")
	wantIDs(t, c, `{"term":{"none":"x"}}`, "")
	wantIDs(t, c, `{"term":{"none":""}}`, "1")
	refuse(t, c, `{"long":"`+strings.Repeat("x", 32767)+`"}`, illegalArgument, "immense term")
	wantError(t, c.CreateIndex("bad", []byte(`{"mappings":{"properties":{"k":{"type":"keyword","ignore_above":-1}}}}`)),
		cerrors.InvalidArgument, illegalArgument)
}

func TestNumberLimits(t *testing.T) {
	c, _ := newTestCluster(t)
	mustIndex(t, c, "i", `{"mappings":{"properties":{"l":{"type":"long"},"strict":{"type":"long","coerce":false},"f":{"type":"float"},
		"s":{"type":"scaled_float","scaling_factor":10}}}}`)
	put(t, c, "i", "1", `{"l":9223372036854775807.0,"strict":2.0,"f":3.4e38,"s":-0.25}`)
	put(t, c, "i", "2", `{"l":"9007199254740993.9","s":1e300}`)
	put(t, c, "i", "3", `{"s":[0.25,0.24]}`)

	wantIDs(t, c, `{"term":{"l":9223372036854775807}}`, "1")
	wantIDs(t, c, `{"term":{"l":9007199254740993}}`, "2")
	wantIDs(t, c, `{"term":{"l":9007199254740993.0}}`, "2")
	wantIDs(t, c, `{"term":{"l":9007199254740992}}`, "")
	wantIDs(t, c, `{"term":{"s":-0.2}}`, "1")
	wantIDs(t, c, `{"term":{"s":0.31}}`, "3")
	wantIDs(t, c, `{"range":{"s":{"gte":922337203685477580}}}`, "2")
	refuse(t, c, `{"l":9223372036854775808}`, mapperParsing, "out of range for a long")
	refuse(t, c, `{"strict":2.5}`, mapperParsing, "2.5 cannot be converted to Long without data loss")
	refuse(t, c, `{"strict":"2"}`, mapperParsing, "Long value passed as String")
	refuse(t, c, `{"f":1e39}`, mapperParsing, "finite values")

	for _, factor := range []string{`"NaN"`, `"Infinity"`, "0"} {
		err := c.CreateIndex("bad", []byte(`{"mappings":{"properties":{"s":{"type":"scaled_float","scaling_factor":`+factor+`}}}}`))
		wantError(t, err, cerrors.InvalidArgument, mapperParsing)
	}
}

func TestIndexWideMappingSettings(t *testing.T) {
	c, _ := newTestCluster(t)
	mustIndex(t, c, "i", `{"settings":{"index.mapping.coerce":false,"index.mapping.ignore_malformed":true},"mappings":{"properties":{
		"n":{"type":"long","ignore_malformed":false},"own":{"type":"long","coerce":true},"d":{"type":"date"}}}}`)
	put(t, c, "i", "1", `{"own":"5","d":"no date"}`)
	wantIDs(t, c, `{"term":{"own":5}}`, "1")
	refuse(t, c, `{"n":"5"}`, mapperParsing, "passed as String")
	wantError(t, c.PutSettings("i", []byte(`{"index.mapping.coerce":true}`), ResolveOptions{}), cerrors.InvalidArgument, illegalArgument)

	for _, bad := range []string{
		`"index.mapping.coerce":"yes"`, `"max_result_window":"many"`, `"max_result_window":0`, `"mapping.total_fields.limit":"x"`,
	} {
		wantError(t, c.CreateIndex("bad", []byte(`{"settings":{`+bad+`}}`)), cerrors.InvalidArgument, illegalArgument)
	}

	wantError(t, c.PutSettings("i", []byte(`{"max_result_window":"many"}`), ResolveOptions{}), cerrors.InvalidArgument, illegalArgument)
}

func TestSortNeedsFieldValues(t *testing.T) {
	c, _ := newTestCluster(t)
	mustIndex(t, c, "i", `{"mappings":{"properties":{"k":{"type":"keyword","doc_values":false},"t":{"type":"text","fielddata":true}}}}`)
	put(t, c, "i", "1", `{"t":"beta zeta","k":"x"}`)
	put(t, c, "i", "2", `{"t":"alpha","k":"y"}`)
	wantIDs(t, c, `{"term":{"k":"x"}}`, "1")

	if got := strings.Join(searchIDs(t, c, `{"sort":["t"]}`), " "); got != "2 1" {
		t.Errorf("sorted by text = %s", got)
	}

	if got := strings.Join(searchIDs(t, c, `{"sort":["t"],"search_after":["alpha"]}`), " "); got != "1" {
		t.Errorf("after alpha = %s", got)
	}

	_, err := c.Search("i", []byte(`{"sort":["k"]}`), ResolveOptions{})
	wantError(t, err, cerrors.InvalidArgument, illegalArgument)
	wantError(t, c.CreateIndex("bad", []byte(`{"mappings":{"properties":{"t":{"type":"text","fielddata":true,"index":false}}}}`)),
		cerrors.InvalidArgument, illegalArgument)
}

func TestAnalyzersOfAField(t *testing.T) {
	c, _ := newTestCluster(t)
	mustIndex(t, c, "i", `{"settings":{"analysis":{"analyzer":{"default":{"type":"custom","tokenizer":"keyword"}}}},"mappings":{"properties":{
		"own":{"type":"text","analyzer":"standard","search_quote_analyzer":"whitespace"},"def":{"type":"text"}}}}`)
	put(t, c, "i", "1", `{"own":"The Quick fox","def":"x"}`)
	wantIDs(t, c, `{"match":{"own":"QUICK"}}`, "1")
	wantIDs(t, c, `{"match_phrase":{"own":"quick fox"}}`, "1")
	wantIDs(t, c, `{"match_phrase":{"own":"Quick fox"}}`, "") // the analyzer of phrases keeps the case

	_, err := c.Search("i", []byte(`{"query":{"match":{"def":"x"}}}`), ResolveOptions{})
	wantError(t, err, cerrors.Unimplemented, driver.TypeUnsupported)

	mustIndex(t, c, "s", `{"settings":{"analysis":{"analyzer":{"default_search":{"type":"english"}}}},"mappings":{"properties":{
		"own":{"type":"text","analyzer":"standard"},"both":{"type":"text","search_analyzer":"standard"}}}}`)

	_, err = c.Search("s", []byte(`{"query":{"match":{"own":"x"}}}`), ResolveOptions{})
	wantError(t, err, cerrors.Unimplemented, driver.TypeUnsupported)

	if _, err = c.Search("s", []byte(`{"query":{"match":{"both":"x"}}}`), ResolveOptions{}); err != nil {
		t.Errorf("a field with its own search analyzer: %v", err)
	}
}

func TestNullValueIsFixed(t *testing.T) {
	c, _ := newTestCluster(t)
	mustIndex(t, c, "i", `{"mappings":{"properties":{"k":{"type":"keyword","null_value":"none"}}}}`)
	wantError(t, c.PutMapping("i", []byte(`{"properties":{"k":{"type":"keyword","null_value":"other"}}}`), ResolveOptions{}),
		cerrors.InvalidArgument, illegalArgument)
}

// A stored document keeps the terms it was indexed with when ignore_above
// changes, also across a restore.
func TestRestoreAfterIgnoreAboveChange(t *testing.T) {
	c, _ := newTestCluster(t)
	mustIndex(t, c, "i", `{"mappings":{"properties":{"low":{"type":"keyword","ignore_above":5},"high":{"type":"keyword","ignore_above":2}}}}`)
	put(t, c, "i", "1", `{"low":["abcde","a"],"high":["abcde","a"]}`)

	if err := c.PutMapping("i", []byte(`{"properties":{"low":{"type":"keyword","ignore_above":2},"high":{"type":"keyword","ignore_above":5}}}`),
		ResolveOptions{}); err != nil {
		t.Fatal(err)
	}

	raw, err := c.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	back, _ := newTestCluster(t)
	if err := back.Restore(raw); err != nil {
		t.Fatal(err)
	}

	for _, x := range []*Cluster{c, back} {
		wantIDs(t, x, `{"term":{"low":"abcde"}}`, "1")
		wantIDs(t, x, `{"term":{"high":"abcde"}}`, "")
		wantIDs(t, x, `{"term":{"high":"a"}}`, "1")
	}
}

// Numbers and dates that a later mapping would refuse stay indexed across a
// restore.
func TestRestoreNumbersAfterMappingChange(t *testing.T) {
	c, _ := newTestCluster(t)
	mustIndex(t, c, "i", `{"mappings":{"properties":{"n":{"type":"long"},"cut":{"type":"integer"},"f":{"type":"float"},
		"s":{"type":"scaled_float","scaling_factor":10},"bad":{"type":"long","ignore_malformed":true},
		"d":{"type":"date","ignore_malformed":true}}}}`)
	put(t, c, "i", "1", `{"n":"9007199254740993","cut":2.7,"f":"0.1","s":"1.26","bad":[10,"x"],"d":["2024-01-01","x"]}`)

	if err := c.PutMapping("i", []byte(`{"properties":{"n":{"type":"long","coerce":false},"cut":{"type":"integer","coerce":false},
		"f":{"type":"float","coerce":false},"s":{"type":"scaled_float","scaling_factor":10,"coerce":false},
		"bad":{"type":"long","ignore_malformed":false},"d":{"type":"date","ignore_malformed":false}}}`), ResolveOptions{}); err != nil {
		t.Fatal(err)
	}

	raw, err := c.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	back, _ := newTestCluster(t)
	if err := back.Restore(raw); err != nil {
		t.Fatal(err)
	}

	for _, x := range []*Cluster{c, back} {
		for _, q := range []string{
			`{"term":{"n":9007199254740993}}`, `{"term":{"cut":2}}`, `{"term":{"f":0.1}}`, `{"term":{"s":1.3}}`, `{"term":{"bad":10}}`,
			`{"term":{"d":"2024-01-01"}}`,
		} {
			wantIDs(t, x, q, "1")
		}

		wantIDs(t, x, `{"term":{"n":9007199254740992}}`, "")
	}
}

func TestMappingBooleans(t *testing.T) {
	c, _ := newTestCluster(t)

	for _, mapping := range []string{
		`{"date_detection":"banana"}`, `{"properties":{"o":{"type":"object","enabled":"banana"}}}`,
		`{"properties":{"f":{"type":"text","index":"banana"}}}`, `{"properties":{"f":{"type":"text","norms":1}}}`,
		`{"properties":{"f":{"type":"text","fielddata":{}}}}`, `{"properties":{"f":{"type":"long","coerce":"yes"}}}`,
		`{"properties":{"f":{"type":"text","fields":{"k":{"type":"keyword","doc_values":"no"}}}}}`,
	} {
		wantError(t, c.CreateIndex("i", []byte(`{"mappings":`+mapping+`}`)), cerrors.InvalidArgument, "mapper_parsing_exception")
	}

	mustIndex(t, c, "i", `{"mappings":{"date_detection":"false","properties":{"o":{"type":"object","enabled":"false"},
		"f":{"type":"text","index":"true","term_vector":"yes","index_prefixes":{"min_chars":1},"meta":{"unit":"ms"}}}}}`)
	put(t, c, "i", "1", `{"f":"foo","o":{"x":1},"day":"2024-01-01"}`)
	wantIDs(t, c, `{"match":{"f":"foo"}}`, "1")
}
