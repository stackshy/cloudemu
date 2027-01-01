package servetest

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestContainsAllowsAdditionsAndReorder(t *testing.T) {
	want := `{"a":1,"b":{"c":"x"},"l":[{"n":"p"},{"n":"q"}]}`
	got := `{"a":1,"b":{"c":"x","d":true},"l":[{"n":"q","z":0},{"n":"p"}],"e":null}`

	if d := Contains([]byte(want), []byte(got)); len(d) != 0 {
		t.Fatalf("Contains = %q, want no difference", d)
	}
}

func TestContainsReportsMissingRetypedAndChanged(t *testing.T) {
	want := `{"a":1,"b":{"c":"x"},"l":[1,2],"t":"s","k/1":true}`
	got := `{"a":2,"b":{},"l":[1],"t":5}`

	d := Contains([]byte(want), []byte(got))
	joined := strings.Join(d, "\n")

	for _, w := range []string{"/a: 2, want 1", "/b/c: missing", "/l/1: missing", "/t: number 5, want string", "/k~11: missing"} {
		if !strings.Contains(joined, w) {
			t.Errorf("Contains = %q, want a line %q", d, w)
		}
	}
}

func TestKeyPathsAbstractsNamesAndIDs(t *testing.T) {
	a := `{"format":"f","providers":{"aws":{"s3":{"state":{"bucket-1":{"Name":"x","Tags":[{"k":"v"}]}}}}}}`
	b := `{"format":"g","providers":{"aws":{"s3":{"state":{"other-2":{"Name":"y","Tags":[]}}}}}}`

	pa, err := KeyPaths([]byte(a))
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Contains(pa, "/providers/aws/*/state/*/Name string") || !slices.Contains(pa, "/providers/aws/*/state/*/Tags/[]/k string") {
		t.Fatalf("KeyPaths = %q", pa)
	}

	pb, err := KeyPaths([]byte(b))
	if err != nil {
		t.Fatal(err)
	}

	if slices.Equal(pa, pb) {
		t.Fatal("KeyPaths ignored the element shape of Tags")
	}

	pb = append(pb, "/providers/aws/*/state/*/Tags/[] object", "/providers/aws/*/state/*/Tags/[]/k string")
	slices.Sort(pb)

	if !slices.Equal(pa, pb) {
		t.Fatalf("KeyPaths differ beyond Tags:\n%q\n%q", pa, pb)
	}
}

// TestKeyPathsAbstractsIDsWithoutDigit: a random id can come out with letters
// only. It is still no field name. The ids are put together here, so that no
// source file has them as a word.
func TestKeyPathsAbstractsIDsWithoutDigit(t *testing.T) {
	for _, id := range []string{"EXQJ" + "ZKVWPNRTBD", "qxzj" + "vkwpgh", "fade" + "decafbad"} {
		got, err := KeyPaths([]byte(`{"state":{"` + id + `":{"Name":"x","URL":"y","mixedCase":1}}}`))
		if err != nil {
			t.Fatal(err)
		}

		want := []string{"/ object", "/state object", "/state/* object", "/state/*/Name string", "/state/*/URL string", "/state/*/mixedCase number"}
		if !slices.Equal(got, want) {
			t.Errorf("KeyPaths with the id %s = %q, want %q", id, got, want)
		}
	}
}

// TestShiftTimes: the times a document took on move by the same whole seconds
// in every shape a snapshot writes (RFC 3339 with its zone and fraction, epoch
// seconds and milliseconds), also the ones set to end later. The zero time, a
// time from before the document, and a number or text that is no time stay.
func TestShiftTimes(t *testing.T) {
	from := time.Date(2026, 12, 25, 18, 0, 27, 0, time.UTC)
	to := from.Add(30*24*time.Hour + 500*time.Millisecond)

	doc := `{"at":["2026-12-25T18:00:27.700Z","2026-12-25T23:30:27.708101+05:30"],"end":"2027-12-25T18:00:27Z",` +
		`"keep":["0001-01-01T00:00:00Z","2025-01-15T00:00:00Z","rt-2026-12-25T18:00:27Z",6,1.5,true,null],` +
		`"ms":1798225227725,"s":1798221627}`
	want := `{"at":["2027-01-24T18:00:27.700Z","2027-01-24T23:30:27.708101+05:30"],"end":"2028-01-24T18:00:27Z",` +
		`"keep":["0001-01-01T00:00:00Z","2025-01-15T00:00:00Z","rt-2026-12-25T18:00:27Z",6,1.5,true,null],` +
		`"ms":1800817227725,"s":1800813627}`

	got, err := ShiftTimes([]byte(doc), from, to)
	if err != nil {
		t.Fatal(err)
	}

	if string(got) != want {
		t.Fatalf("ShiftTimes =\n%s\nwant\n%s", got, want)
	}

	if _, err := ShiftTimes([]byte("{"), from, to); err == nil {
		t.Fatal("ShiftTimes accepted a document that is not JSON")
	}
}
