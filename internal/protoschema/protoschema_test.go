package protoschema

import "testing"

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
