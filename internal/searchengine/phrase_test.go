package searchengine

import (
	"math/rand/v2"
	"strings"
	"testing"
)

// countPhrase compares the whole phrase at every position.
func countPhrase(tokens []token, terms []string) int {
	n := 0

	for i := range len(tokens) - len(terms) + 1 {
		ok := true
		for j, want := range terms {
			ok = ok && tokens[i+j].term == want && tokens[i+j].pos == tokens[i].pos+j
		}

		if ok {
			n++
		}
	}

	return n
}

func TestPhraseCount(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	found := 0

	for range 20000 {
		terms := make([]string, 2+r.IntN(5))
		for i := range terms {
			terms[i] = string(rune('a' + r.IntN(2)))
		}

		tokens, pos := make([]token, r.IntN(30)), 0
		for i := range tokens {
			if pos++; r.IntN(8) == 0 {
				pos += 100
			}

			tokens[i] = token{term: string(rune('a' + r.IntN(2))), pos: pos}
		}

		got, want := newPhrase(terms).count(tokens), countPhrase(tokens, terms)
		if got != want {
			t.Fatalf("count of %v in %v = %d, want %d", terms, tokens, got, want)
		}

		found += want
	}

	if found == 0 {
		t.Fatal("no phrase was ever found")
	}
}

// A phrase that repeats a term costs about one step for each token, not one for
// each token and term: this took 1e10 steps.
func TestPhraseOfRepeatedTerms(t *testing.T) {
	const n = 200_000

	tokens := make([]token, n)
	for i := range tokens {
		tokens[i] = token{term: "a", pos: i}
	}

	terms := strings.Fields(strings.Repeat("a ", n/2))
	if got := newPhrase(terms).count(tokens); got != n/2+1 {
		t.Fatalf("count = %d, want %d", got, n/2+1)
	}
}
