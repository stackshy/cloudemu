package searchcluster

import (
	"fmt"
	"strings"
	"testing"
)

// A page starts after the last hit of the one before, whatever types the indexes
// give the sorted field.
func TestPagesOverEveryPairOfTypes(t *testing.T) {
	const unmapped = ""

	// The values of each type, smallest first. Every index also has a document
	// without one.
	types := []struct {
		kind, def string
		values    []string
	}{
		{"long", `{"type":"long"}`, []string{"-9007199254740993", "0", "1", "9007199254740992", "9007199254740993"}},
		{"integer", `{"type":"integer"}`, []string{"-3", "1", "16777217"}},
		{"short", `{"type":"short"}`, []string{"0", "2"}},
		{"byte", `{"type":"byte"}`, []string{"-1", "1"}},
		{"boolean", `{"type":"boolean"}`, []string{"false", "true"}},
		{"date", `{"type":"date","format":"epoch_second"}`, []string{"-1", "0", "2"}},
		{"float", `{"type":"float"}`, []string{"-0.0", "0.0", "0.1", "1.5", "16777216", "1e30"}},
		{"double", `{"type":"double"}`, []string{"-1e300", "-0.0", "0.1", "1.5", "9007199254740992", "1e300"}},
		{"scaled_float", `{"type":"scaled_float","scaling_factor":10}`, []string{"-0.1", "0.1", "1.5"}},
		{"long", unmapped, nil}, {"integer", unmapped, nil}, {"boolean", unmapped, nil}, {"date", unmapped, nil},
		{"float", unmapped, nil}, {"double", unmapped, nil}, {"keyword", unmapped, nil},
	}

	for _, a := range types {
		for _, b := range types {
			if a.def == unmapped && b.def == unmapped && a.kind != b.kind {
				continue // a sort has one unmapped_type
			}

			c, _ := newTestCluster(t)
			n, kind := 0, "long"

			for name, x := range map[string]struct {
				def    string
				values []string
			}{"a": {a.def, a.values}, "b": {b.def, b.values}} {
				props := `"id":{"type":"long"}`
				if x.def != unmapped {
					props += `,"n":` + x.def
				}

				mustIndex(t, c, name, `{"mappings":{"properties":{`+props+`}}}`)

				for i, v := range x.values {
					// The second key runs against the first, so that a wrong tie shows.
					put(t, c, name, fmt.Sprint(name, i), fmt.Sprintf(`{"n":%s,"id":%d}`, v, 100-n))
					n++
				}

				put(t, c, name, name+"-none", fmt.Sprintf(`{"id":%d}`, 100-n))
				n++
			}

			for _, x := range []struct{ kind, def string }{{a.kind, a.def}, {b.kind, b.def}} {
				if x.def == unmapped {
					kind = x.kind
				}
			}

			for _, order := range []string{"asc", "desc"} {
				for _, missing := range []string{"_first", "_last"} {
					sort := fmt.Sprintf(`[{"n":{"order":%q,"missing":%q,"unmapped_type":%q}},"id"]`, order, missing, kind)

					res, err := c.Search("a,b", []byte(`{"size":100,"sort":`+sort+`}`), ResolveOptions{})
					if err != nil {
						t.Fatal(err)
					}

					var want []string
					for i := range res.Hits.Hits {
						want = append(want, res.Hits.Hits[i].ID)
					}

					if got, sorts := pages(t, c, "a,b", sort, n); strings.Join(got, " ") != strings.Join(want, " ") {
						t.Errorf("%s%s and %s%s %s:\n got %v %v\nwant %v", a.kind, a.def, b.kind, b.def, sort, got, sorts, want)
					}
				}
			}
		}
	}
}

// A cursor that the user wrote is read as each index reads it.
func TestCursorOfEachIndex(t *testing.T) {
	const ids = `"id":{"type":"long"}`

	for _, tt := range []struct{ name, a, b, docA, docB, unmapped, after, want string }{
		{"float and unmapped float", `"n":{"type":"float"},`, "", `"n":0.1,`, "", "float", `0.1`, "b"},
		{"float and unmapped float as a string", `"n":{"type":"float"},`, "", `"n":0.1,`, "", "float", `"0.1"`, "b"},
		{"float and unmapped double", `"n":{"type":"float"},`, "", `"n":0.5,`, "", "double", `0.5`, "b"},
		{
			"the seconds of a date", `"n":{"type":"date","format":"epoch_second"},`, `"n":{"type":"double"},`,
			`"n":"1",`, "", "long", `"1"`, "b",
		},
		{"an unmapped date", "", `"n":{"type":"double"},`, "", `"n":5000,`, "date", `"1970"`, "b a"},
		{"a number for a date", `"n":{"type":"date"},`, `"n":{"type":"double"},`, `"n":1000,`, `"n":1000.5,`, "long", `1000.2`, "b"},
		{"a null for numbers", `"n":{"type":"long"},`, `"n":{"type":"double"},`, "", "", "long", `null`, "b"},
	} {
		c, _ := newTestCluster(t)
		mustIndex(t, c, "a", `{"mappings":{"properties":{`+tt.a+ids+`}}}`)
		mustIndex(t, c, "b", `{"mappings":{"properties":{`+tt.b+ids+`}}}`)
		put(t, c, "a", "a", `{`+tt.docA+`"id":1}`)
		put(t, c, "b", "b", `{`+tt.docB+`"id":2}`)

		res, err := c.Search("a,b", []byte(`{"sort":[{"n":{"unmapped_type":"`+tt.unmapped+`"}},"id"],"search_after":[`+tt.after+`,1]}`), ResolveOptions{})
		if err != nil {
			t.Errorf("%s: %v", tt.name, err)

			continue
		}

		var got []string
		for i := range res.Hits.Hits {
			got = append(got, res.Hits.Hits[i].ID)
		}

		if strings.Join(got, " ") != tt.want {
			t.Errorf("%s = %v, want %s", tt.name, got, tt.want)
		}
	}
}
