package pubsubschema

import (
	"encoding/binary"
	"testing"
)

func TestAvroMatch(t *testing.T) {
	const def = `{"type":"record","name":"R","fields":[
		{"name":"b","type":"boolean"},{"name":"l","type":"long"},{"name":"d","type":"double"},
		{"name":"e","type":{"type":"enum","name":"E","symbols":["A","B"]}},
		{"name":"a","type":{"type":"array","items":"int"}},
		{"name":"m","type":{"type":"map","values":"string"}},
		{"name":"f","type":{"type":"fixed","name":"F","size":2}},
		{"name":"u","type":["null","E"]}]}`

	typ, err := parseAvro(def)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	jsonCases := map[string]bool{
		`{"b":true,"l":1,"d":1.5,"e":"A","a":[1],"m":{"k":"v"},"f":"ab","u":null}`: true,
		`{"b":true,"l":1,"d":1,"e":"B","a":[],"m":{},"f":"ab","u":{"E":"A"}}`:      true,
		`{"b":true,"l":1,"d":1,"e":"C","a":[],"m":{},"f":"ab","u":null}`:           false,
		`{"b":true,"l":1,"d":1,"e":"A","a":[3000000000],"m":{},"f":"ab","u":null}`: false,
		`{"b":true,"l":1,"d":1,"e":"A","a":[],"m":{},"f":"ab","u":"A"}`:            false,
		`{"b":true,"l":1,"d":1,"e":"A","a":[],"m":{},"f":"ab"}`:                    false,
		`{"b":true,"l":1,"d":1,"e":"A","a":[],"m":{},"f":"ab","u":null,"extra":1}`: false,
		`{"b":true,"l":1,"d":1,"e":"A","a":[],"m":{},"f":"ab","u":null} trailing`:  false,
		`not json`: false,
	}

	for in, want := range jsonCases {
		if got := typ.matchJSON([]byte(in)); got != want {
			t.Errorf("matchJSON(%s) = %v, want %v", in, got, want)
		}
	}

	// true, 1, 1.0, "A", [1], {"k":"v"}, "ab", null
	good := "\x01\x02\x00\x00\x00\x00\x00\x00\xf0\x3f\x00\x02\x02\x00\x02\x02k\x02v\x00ab\x00"
	binaryCases := map[string]bool{good: true, good[:len(good)-1]: false, good + "x": false, "\x07": false}

	for in, want := range binaryCases {
		if got := typ.matchBinary([]byte(in)); got != want {
			t.Errorf("matchBinary(%q) = %v, want %v", in, got, want)
		}
	}

	for _, bad := range []string{`"nope"`, `{"type":"record","name":"R"}`, `[]`, `{"type":"enum","name":"E"}`, `{`} {
		if _, err := parseAvro(bad); err == nil {
			t.Errorf("parseAvro(%s) succeeded", bad)
		}
	}
}

func TestAvroZeroWidthArrays(t *testing.T) {
	typ, err := parseAvro(`{"type":"array","items":"null"}`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	for n, want := range map[int64]bool{100: true, 1 << 40: false} {
		data := append(binary.AppendVarint(nil, n), 0)
		if got := typ.matchBinary(data); got != want {
			t.Errorf("matchBinary(%d nulls) = %v, want %v", n, got, want)
		}
	}
}
