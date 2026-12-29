package pathfilter

import (
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"
)

// backtrackingMatch is the definition segmentsMatch must agree with. It is
// exponential in the number of "**".
func backtrackingMatch(pattern, path []string) bool {
	switch {
	case len(pattern) == 0:
		return len(path) == 0
	case pattern[0] == "**":
		return backtrackingMatch(pattern[1:], path) || (len(path) > 0 && backtrackingMatch(pattern, path[1:]))
	default:
		return len(path) > 0 && Glob(pattern[0], path[0], false) && backtrackingMatch(pattern[1:], path[1:])
	}
}

func TestSegmentsMatchAgreesWithDefinition(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	pick := func(from []string, most int) []string {
		out := make([]string, rng.IntN(most+1))
		for i := range out {
			out[i] = from[rng.IntN(len(from))]
		}

		return out
	}

	matched := 0

	for range 50000 {
		pattern := pick([]string{"**", "**", "*", "a", "b", "a*", "*b", ""}, 6)
		path := pick([]string{"a", "b", "ab", "ba", ""}, 7)

		want := backtrackingMatch(pattern, path)
		if got := segmentsMatch(pattern, path); got != want {
			t.Fatalf("segmentsMatch(%q, %q) = %v, want %v", pattern, path, got, want)
		}

		if want {
			matched++
		}
	}

	if matched < 1000 {
		t.Fatalf("only %d of the random cases match", matched)
	}
}

// With backtracking none of these would finish within a test run, so the test
// needs no clock.
func TestResponseManyWildcards(t *testing.T) {
	const depth = 30

	var doc any = "leaf"
	for range depth {
		doc = map[string]any{"o": doc}
	}

	obj, _ := doc.(map[string]any)

	for _, p := range []string{strings.Repeat("**.", 40) + "zzz", strings.Repeat("**.o.", 20) + "zzz"} {
		if got := Response(obj, []string{p}, nil); len(got) != 0 {
			t.Errorf("include %s = %v, want nothing", p, got)
		}

		if got := Response(obj, nil, []string{p}); !reflect.DeepEqual(got, obj) {
			t.Errorf("exclude %s = %v, want everything", p, got)
		}
	}

	if Glob(strings.Repeat("*a", 40)+"z", strings.Repeat("a", 200), true) {
		t.Error("a wildcard pattern matched without its last character")
	}
}
