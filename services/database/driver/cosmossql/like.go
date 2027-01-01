package cosmossql

import (
	"unicode/utf8"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

type likeAtomKind int

const (
	atomAnySeq likeAtomKind = iota
	atomAnyChar
	atomLiteral
	atomClass
)

type runeRange struct {
	lo, hi rune
}

type likeAtom struct {
	kind    likeAtomKind
	r       rune
	negated bool
	chars   []rune
	ranges  []runeRange
}

func (a likeAtom) matches(ch rune) bool {
	//nolint:exhaustive // atomAnySeq is handled in the DP loop, never via matches.
	switch a.kind {
	case atomAnyChar:
		return true
	case atomLiteral:
		return ch == a.r
	case atomClass:
		return a.matchesClass(ch)
	default:
		return false
	}
}

func (a likeAtom) matchesClass(ch rune) bool {
	hit := false

	for _, r := range a.chars {
		if ch == r {
			hit = true
			break
		}
	}

	if !hit {
		for _, rg := range a.ranges {
			if ch >= rg.lo && ch <= rg.hi {
				hit = true
				break
			}
		}
	}

	if a.negated {
		return !hit
	}

	return hit
}

// matchLike evaluates a Cosmos SQL LIKE pattern (%, _, [...], [^...], optional
// ESCAPE character) in O(len(str) * len(atoms)) time with full Unicode rune
// support.
func matchLike(s, pattern, escape string, hasEscape bool) (bool, error) {
	var esc rune

	if hasEscape {
		if utf8.RuneCountInString(escape) != 1 {
			return false, cerrors.New(cerrors.InvalidArgument, "ESCAPE character must be a single character")
		}

		esc, _ = utf8.DecodeRuneInString(escape)
	}

	atoms, err := compileLikePattern([]rune(pattern), esc, hasEscape)
	if err != nil {
		return false, err
	}

	return evalLikeDP([]rune(s), atoms), nil
}

func compileLikePattern(pat []rune, esc rune, hasEscape bool) ([]likeAtom, error) {
	var atoms []likeAtom

	unclosedBracket := false

	for i := 0; i < len(pat); {
		r := pat[i]

		if hasEscape && r == esc {
			if i+1 >= len(pat) {
				return nil, cerrors.New(cerrors.InvalidArgument, "dangling ESCAPE character in LIKE pattern")
			}

			atoms = append(atoms, likeAtom{kind: atomLiteral, r: pat[i+1]})
			i += 2

			continue
		}

		atom, next, closed := compileLikeRune(pat, i, r, unclosedBracket)
		if !closed {
			unclosedBracket = true
		}

		if atom.kind != atomAnySeq || len(atoms) == 0 || atoms[len(atoms)-1].kind != atomAnySeq {
			atoms = append(atoms, atom)
		}

		i = next
	}

	return atoms, nil
}

func compileLikeRune(pat []rune, i int, r rune, unclosedBracket bool) (atom likeAtom, next int, closed bool) {
	switch r {
	case '%':
		return likeAtom{kind: atomAnySeq}, i + 1, true
	case '_':
		return likeAtom{kind: atomAnyChar}, i + 1, true
	case '[':
		if unclosedBracket {
			return likeAtom{kind: atomLiteral, r: '['}, i + 1, false
		}

		return parseLikeClass(pat, i)
	default:
		return likeAtom{kind: atomLiteral, r: r}, i + 1, true
	}
}

func parseLikeClass(pat []rune, start int) (atom likeAtom, next int, closed bool) {
	i := start + 1
	if i >= len(pat) {
		return likeAtom{kind: atomLiteral, r: '['}, start + 1, false
	}

	atom = likeAtom{kind: atomClass}
	if pat[i] == '^' {
		atom.negated = true
		i++
	}

	for i < len(pat) && pat[i] != ']' {
		if i+2 < len(pat) && pat[i+1] == '-' && pat[i+2] != ']' {
			atom.ranges = append(atom.ranges, runeRange{lo: pat[i], hi: pat[i+2]})
			i += 3

			continue
		}

		atom.chars = append(atom.chars, pat[i])
		i++
	}

	if i >= len(pat) {
		// Unterminated '[' is treated as a literal '[' in Cosmos LIKE.
		return likeAtom{kind: atomLiteral, r: '['}, start + 1, false
	}

	return atom, i + 1, true
}

func evalLikeDP(s []rune, atoms []likeAtom) bool {
	m := len(atoms)
	prev := make([]bool, m+1)
	prev[0] = true

	for j := 1; j <= m; j++ {
		if atoms[j-1].kind == atomAnySeq {
			prev[j] = prev[j-1]
		}
	}

	for _, ch := range s {
		cur := make([]bool, m+1)

		for j := 1; j <= m; j++ {
			if atoms[j-1].kind == atomAnySeq {
				cur[j] = cur[j-1] || prev[j]
			} else if prev[j-1] && atoms[j-1].matches(ch) {
				cur[j] = true
			}
		}

		prev = cur
	}

	return prev[m]
}
