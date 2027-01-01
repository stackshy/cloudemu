package snapshot

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

// jsonValues are values of every shape, with white space, escapes and brackets
// in strings.
func jsonValues() []string {
	return []string{
		`0`, `-1.5e3`, `true`, `null`, `""`, `"a b"`, `"\""`, `"\\"`, `"\\\"]}"`, `"é\u00e9"`, `{}`, `[]`, `{ }`, "[\n]",
		`[1, 2 , "x, y" ]`, `{"a": {"b": [ {}, [ ], "}" ] }, "c d" : null}`, "\t{\r\n \"k\" : \"\\\\\" }",
		`"` + strings.Repeat("long ", readBuffer/3) + `"`, `[` + strings.Repeat(`{"a": 1}, `, readBuffer/8) + `3]`,
	}
}

// TestJSONReaderRaw: a value comes back as json.Compact writes it, whatever the
// size of the reads, and the reader stops right behind it.
func TestJSONReaderRaw(t *testing.T) {
	for _, v := range jsonValues() {
		var want bytes.Buffer
		if err := json.Compact(&want, []byte(v)); err != nil {
			t.Fatal(err)
		}

		for name, wrap := range map[string]func(io.Reader) io.Reader{
			"whole": func(r io.Reader) io.Reader { return r }, "bytes": iotest.OneByteReader, "halves": iotest.HalfReader,
		} {
			in := NewJSONReader(wrap(strings.NewReader(`{"first":` + v + ` , "last": [` + v + `,` + v + `]} `)))
			seen := 0

			check := func() error {
				seen++

				raw, err := in.Raw(nil)
				if err == nil && !bytes.Equal(raw, want.Bytes()) {
					t.Errorf("%s: Raw of %.40q = %.40q, want %.40q", name, v, raw, want.Bytes())
				}

				return err
			}

			err := in.Object(func(member string) error {
				if member == "last" {
					return in.Array(check)
				}

				return check()
			})
			if err != nil || seen != 3 || in.End() != nil {
				t.Errorf("%s: %.40q: %v, %d values, end %v; want 3 values and no error", name, v, err, seen, in.End())
			}
		}
	}
}

// TestJSONReaderCutShort: a document that stops at any byte is
// io.ErrUnexpectedEOF, and one of another shape is an error.
func TestJSONReaderCutShort(t *testing.T) {
	const doc = `{"a":[1,"x\"y",{"b":null}],"c":{"d":-2}}`

	read := func(doc string) error {
		in := NewJSONReader(strings.NewReader(doc))

		return in.Object(func(string) error { _, err := in.Raw(nil); return err })
	}

	if err := read(doc); err != nil {
		t.Fatal(err)
	}

	for n := range len(doc) {
		if err := read(doc[:n]); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("%s = %v, want ErrUnexpectedEOF", doc[:n], err)
		}
	}

	for _, bad := range []string{`[]`, `x`, `{"a" 1}`, `{"a":1 "b":2}`, `{"a":1]}`} {
		if err := read(bad); !errors.Is(err, ErrJSON) {
			t.Errorf("%s = %v, want ErrJSON", bad, err)
		}
	}

	if err := read(`{a:1}`); err == nil {
		t.Error("a name without quotes is read")
	}
}

// TestJSONReaderErrors: an error of the reader and of a value comes back, and
// End refuses what is left.
func TestJSONReaderErrors(t *testing.T) {
	errRead := errors.New("read")

	in := NewJSONReader(io.MultiReader(strings.NewReader(`[1`), iotest.ErrReader(errRead)))
	if err := in.Array(func() error { return in.Value(new(int)) }); !errors.Is(err, errRead) {
		t.Errorf("Array = %v, want the error of the reader", err)
	}

	in = NewJSONReader(strings.NewReader(`"text" 2`))
	if err := in.Value(new(int)); err == nil {
		t.Error("a string is read as a number")
	}

	if err := in.End(); !errors.Is(err, ErrJSON) {
		t.Errorf("End = %v, want ErrJSON", err)
	}
}

// TestEncodeIsCompact: the state of a segment has no white space between its
// tokens, also when a service gives JSON that has some.
func TestEncodeIsCompact(t *testing.T) {
	spaced := json.RawMessage(`{ "a": [1, "b c"] }`)

	early, err := Encoded(spaced)
	if err != nil {
		t.Fatal(err)
	}

	for name, f := range map[string]Frozen{"Encoded": early, "Value": Value(spaced)} {
		seg, err := Encode(t.Context(), f, BodyTable{})
		if err != nil || string(seg.State) != `{"a":[1,"b c"]}` {
			t.Errorf("%s: %s, %v", name, seg.State, err)
		}
	}
}
