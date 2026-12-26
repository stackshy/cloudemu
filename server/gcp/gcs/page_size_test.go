package gcs

import (
	"math"
	"net/url"
	"testing"
)

// TestPageSize checks the page size read from maxResults, including values above
// the 32-bit int range, which must not turn negative where int has 32 bits.
func TestPageSize(t *testing.T) {
	const def = 1000

	for value, want := range map[string]int{
		"":           def,
		"0":          def,
		"1":          1,
		"2147483647": math.MaxInt32,
		"2147483648": math.MaxInt32,
		"4294967295": math.MaxInt32,
	} {
		got, err := pageSize(url.Values{paramMaxResults: {value}}, def)
		if err != nil || got != want {
			t.Errorf("pageSize(%q) = %d, %v, want %d", value, got, err, want)
		}
	}

	for _, value := range []string{"-1", "4294967296", "x"} {
		if got, err := pageSize(url.Values{paramMaxResults: {value}}, def); err == nil {
			t.Errorf("pageSize(%q) = %d, want an error", value, got)
		}
	}
}
