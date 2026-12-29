package servetest

import (
	"reflect"
	"testing"
)

func TestDecodeCBOR(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want any
	}{
		{"small uint", "\x0a", uint64(10)},
		{"uint8", "\x18\x64", uint64(100)},
		{"uint16", "\x19\x01\xf4", uint64(500)},
		{"uint32", "\x1a\x00\x01\x00\x00", uint64(65536)},
		{"uint64", "\x1b\x00\x00\x00\x01\x00\x00\x00\x00", uint64(1 << 32)},
		{"negint", "\x38\x63", int64(-100)},
		{"bytes", "\x42\x01\x02", []byte{1, 2}},
		{"text", "\x62ab", "ab"},
		{"indefinite text", "\x7f\x61a\x61b\xff", "ab"},
		{"indefinite bytes", "\x5f\x41\x01\x41\x02\xff", []byte{1, 2}},
		{"array", "\x82\x01\x02", []any{uint64(1), uint64(2)}},
		{"indefinite array", "\x9f\x01\xff", []any{uint64(1)}},
		{"map", "\xa1\x01\x61a", map[string]any{"1": "a"}},
		{"indefinite map", "\xbf\x61k\xf5\xff", map[string]any{"k": true}},
		{"tag", "\xc1\x1a\x65\x53\xf1\x00", map[string]any{"tag 1": uint64(1700000000)}},
		{"false", "\xf4", false},
		{"null", "\xf6", nil},
		{"undefined", "\xf7", nil},
		{"float32", "\xfa\x3f\xc0\x00\x00", 1.5},
		{"float64", "\xfb\xc0\x02\x00\x00\x00\x00\x00\x00", -2.25},
	}

	for _, tt := range tests {
		got, err := decodeCBOR([]byte(tt.in))
		if err != nil {
			t.Errorf("%s: %v", tt.name, err)
			continue
		}

		if !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: got %#v, want %#v", tt.name, got, tt.want)
		}
	}
}

func TestDecodeCBORRejectsBadBodies(t *testing.T) {
	for name, in := range map[string]string{
		"empty":              "",
		"short argument":     "\x19\x01",
		"short text":         "\x62a",
		"reserved info":      "\x1c",
		"trailing bytes":     "\x01\x02",
		"half float":         "\xf9\x3c\x00",
		"negint range":       "\x3b\xff\xff\xff\xff\xff\xff\xff\xff",
		"huge length":        "\x5b\xff\xff\xff\xff\xff\xff\xff\xff",
		"short array":        "\x82\x01",
		"short map key":      "\xbf\x61",
		"short map value":    "\xa1\x01",
		"short tag":          "\xc1",
		"short chunk":        "\x7f\x61",
		"unterminated chunk": "\x7f\x61a",
	} {
		if v, err := decodeCBOR([]byte(in)); err == nil {
			t.Errorf("%s: decoded %#v", name, v)
		}
	}
}
