package protoschema

import (
	"runtime"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	desc, err := Parse(`syntax = "proto3"; message M { map<string, int32> order_counts = 1; oneof o { string a = 2; } }`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	if got := desc.Fields().ByName("order_counts"); got == nil || !got.IsMap() {
		t.Fatalf("order_counts is not a map field: %v", got)
	}

	for _, def := range []string{"", "message M { Missing a = 1; }", "message A {} message B {}"} {
		if _, err := Parse(def); err == nil {
			t.Errorf("Parse(%q) accepted", def)
		}
	}
}

func TestParseJSONName(t *testing.T) {
	for literal, want := range map[string]string{
		`"na\u006de"`:   "name",
		`'na\x6d\145'`:  "name",
		`"na" "me"`:     "name",
		`"say\?\"hi\""`: `say?"hi"`,
	} {
		desc, err := Parse(`message M { string original = 1 [json_name = ` + literal + `]; }`)
		if err != nil {
			t.Fatalf("parse %s: %v", literal, err)
		}

		if got := desc.Fields().ByName("original").JSONName(); got != want {
			t.Errorf("json_name %s = %q, want %q", literal, got, want)
		}
	}

	if _, err := Parse(`message M { string a = 1 [json_name = name]; }`); err == nil {
		t.Error("json_name without quotes accepted")
	}
}

func TestParseManyAdjacentLiterals(t *testing.T) {
	const maxAllocated = 500 << 20 // copying the string per literal takes gigabytes

	def := `message M { string original = 1 [json_name = "na"` + strings.Repeat(` ""`, 1<<16) + ` "me"]; }`

	var before, after runtime.MemStats

	runtime.ReadMemStats(&before)
	desc, err := Parse(def)
	runtime.ReadMemStats(&after)

	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	if got := desc.Fields().ByName("original").JSONName(); got != "name" {
		t.Errorf("json_name = %q, want %q", got, "name")
	}

	if got := after.TotalAlloc - before.TotalAlloc; got > maxAllocated {
		t.Errorf("Parse allocated %d bytes, want at most %d", got, maxAllocated)
	}
}
