package searchengine

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"
)

// Built-in analyzers the engine implements.
const (
	analyzerStandard   = "standard"
	analyzerDefault    = "default"
	analyzerSimple     = "simple"
	analyzerWhitespace = "whitespace"
	analyzerKeyword    = "keyword"
)

// maxTokenLength is where the tokenizers split a longer token.
const maxTokenLength = 255

// token is one analyzed term and its position.
type token struct {
	term string
	pos  int
}

// analyzerSupport reports whether name is an analyzer the engine implements,
// and whether it is at least one OpenSearch ships.
func analyzerSupport(name string) (supported, builtin bool) {
	switch name {
	case "", analyzerStandard, analyzerDefault, analyzerSimple, analyzerWhitespace, analyzerKeyword:
		return true, true
	case "stop", "pattern", "fingerprint", "arabic", "armenian", "basque", "bengali", "brazilian", "bulgarian",
		"catalan", "cjk", "czech", "danish", "dutch", "english", "estonian", "finnish", "french", "galician",
		"german", "greek", "hindi", "hungarian", "indonesian", "irish", "italian", "latvian", "lithuanian",
		"norwegian", "persian", "portuguese", "romanian", "russian", "sorani", "spanish", "swedish", "turkish", "thai":
		return false, true
	default:
		return false, false
	}
}

// analyze splits text into terms with the named (supported) analyzer.
func analyze(name, text string) []string {
	switch name {
	case analyzerKeyword:
		return []string{text}
	case analyzerWhitespace:
		return charTokens(text, func(r rune) bool { return !javaWhitespace(r) })
	case analyzerSimple:
		return lowerAll(charTokens(text, unicode.IsLetter))
	default:
		return lowerAll(standardTokens(text))
	}
}

// charTokens returns the runs of characters that in accepts, as Lucene's
// CharTokenizer does: it ends a token once it holds maxTokenLength UTF-16 units.
func charTokens(text string, in func(r rune) bool) []string {
	var out []string

	start, units := -1, 0

	for i, r := range text {
		if start >= 0 && (!in(r) || units >= maxTokenLength) {
			out = append(out, text[start:i])
			start, units = -1, 0
		}

		if in(r) {
			if start < 0 {
				start = i
			}

			units += max(utf16.RuneLen(r), 1)
		}
	}

	if start >= 0 {
		out = append(out, text[start:])
	}

	return out
}

// javaWhitespace is Character.isWhitespace: the no-break spaces are not white
// space, the four ASCII information separators are.
func javaWhitespace(r rune) bool {
	switch {
	case r >= '\t' && r <= '\r', r >= 0x1c && r <= 0x1f:
		return true
	case r == '\u00a0' || r == '\u2007' || r == '\u202f':
		return false
	default:
		return unicode.In(r, unicode.Zs, unicode.Zl, unicode.Zp)
	}
}

func lowerAll(in []string) []string {
	for i := range in {
		in[i] = strings.ToLower(in[i])
	}

	return in
}

// runeClass is the subset of the Unicode word-break classes (UAX #29) the
// standard tokenizer needs.
type runeClass int

const (
	classOther      runeClass = iota
	classLetter               // ALetter
	classDigit                // Numeric
	classKatakana             // Katakana
	classIdeograph            // Han and Hiragana: one token per character
	classExtend               // combining marks and format characters
	classExtendNum            // ExtendNumLet, such as "_"
	classMidLetter            // joins letters: ':' and the middle dot
	classMidNum               // joins digits: ',' and ';'
	classMidNumBoth           // joins either: '.' and apostrophes
	classEmoji                // a token of its own, with what modifies it
	classRegional             // regional indicators: a pair is a flag
)

const (
	joiner            = '\u200d' // zero width joiner
	textPresentation  = '\ufe0e'
	emojiPresentation = '\ufe0f'
	keycap            = '\u20e3'
)

// emoji are the characters Lucene 9 gives an <EMOJI> token.
//
//nolint:gochecknoglobals // closed lookup table
var emoji = &unicode.RangeTable{
	R16: []unicode.Range16{
		{0x00a9, 0x00a9, 1}, {0x00ae, 0x00ae, 1}, {0x203c, 0x203c, 1}, {0x2049, 0x2049, 1}, {0x2122, 0x2122, 1},
		{0x2139, 0x2139, 1}, {0x2194, 0x2199, 1}, {0x21a9, 0x21aa, 1}, {0x231a, 0x231b, 1}, {0x2328, 0x2328, 1},
		{0x2388, 0x2388, 1}, {0x23cf, 0x23cf, 1}, {0x23e9, 0x23f3, 1}, {0x23f8, 0x23fa, 1}, {0x24c2, 0x24c2, 1},
		{0x25aa, 0x25ab, 1}, {0x25b6, 0x25b6, 1}, {0x25c0, 0x25c0, 1}, {0x25fb, 0x25fe, 1}, {0x2600, 0x2605, 1},
		{0x2607, 0x2612, 1}, {0x2614, 0x2685, 1}, {0x2690, 0x2705, 1}, {0x2708, 0x2712, 1}, {0x2714, 0x2714, 1},
		{0x2716, 0x2716, 1}, {0x271d, 0x271d, 1}, {0x2721, 0x2721, 1}, {0x2728, 0x2728, 1}, {0x2733, 0x2734, 1},
		{0x2744, 0x2744, 1}, {0x2747, 0x2747, 1}, {0x274c, 0x274c, 1}, {0x274e, 0x274e, 1}, {0x2753, 0x2755, 1},
		{0x2757, 0x2757, 1}, {0x2763, 0x2767, 1}, {0x2795, 0x2797, 1}, {0x27a1, 0x27a1, 1}, {0x27b0, 0x27b0, 1},
		{0x27bf, 0x27bf, 1}, {0x2934, 0x2935, 1}, {0x2b05, 0x2b07, 1}, {0x2b1b, 0x2b1c, 1}, {0x2b50, 0x2b50, 1},
		{0x2b55, 0x2b55, 1}, {0x3030, 0x3030, 1}, {0x303d, 0x303d, 1}, {0x3297, 0x3297, 1}, {0x3299, 0x3299, 1},
	},
	R32: []unicode.Range32{
		{0x1f000, 0x1f0ff, 1}, {0x1f10d, 0x1f10f, 1}, {0x1f12f, 0x1f12f, 1}, {0x1f16c, 0x1f171, 1}, {0x1f17e, 0x1f17f, 1},
		{0x1f18e, 0x1f18e, 1}, {0x1f191, 0x1f19a, 1}, {0x1f1ad, 0x1f1e5, 1}, {0x1f201, 0x1f20f, 1}, {0x1f21a, 0x1f21a, 1},
		{0x1f22f, 0x1f22f, 1}, {0x1f232, 0x1f23a, 1}, {0x1f23c, 0x1f23f, 1}, {0x1f249, 0x1f53d, 1}, {0x1f546, 0x1f64f, 1},
		{0x1f680, 0x1f6ff, 1}, {0x1f774, 0x1f77f, 1}, {0x1f7d5, 0x1f7ff, 1}, {0x1f80c, 0x1f80f, 1}, {0x1f848, 0x1f84f, 1},
		{0x1f85a, 0x1f85f, 1}, {0x1f888, 0x1f88f, 1}, {0x1f8ae, 0x1f8ff, 1}, {0x1f90c, 0x1f93a, 1}, {0x1f93c, 0x1f945, 1},
		{0x1f947, 0x1fffd, 1},
	},
	LatinOffset: 2,
}

func punctClass(r rune) runeClass {
	switch r {
	case ':', '\u00b7', '\u0387', '\u05f4', '\u2027', '\ufe13', '\ufe55', '\uff1a':
		return classMidLetter
	case ',', ';', '\u037e', '\u0589', '\u060c', '\u060d', '\u066c', '\u07f8', '\u2044', '\ufe10', '\ufe14':
		return classMidNum
	case '.', '\'', '\u2018', '\u2019', '\u2024', '\ufe52', '\uff07', '\uff0e':
		return classMidNumBoth
	default:
		return classOther
	}
}

func emojiClass(r rune) runeClass {
	switch {
	case unicode.Is(emoji, r):
		return classEmoji
	case unicode.Is(unicode.Regional_Indicator, r):
		return classRegional
	default:
		return classOther
	}
}

func classify(r rune) runeClass {
	if c := punctClass(r); c != classOther {
		return c
	}

	if c := emojiClass(r); c != classOther {
		return c
	}

	switch {
	case unicode.In(r, unicode.Han, unicode.Hiragana):
		return classIdeograph
	case unicode.Is(unicode.Katakana, r):
		return classKatakana
	case unicode.IsLetter(r) || unicode.Is(unicode.Nl, r):
		return classLetter
	case unicode.Is(unicode.Nd, r):
		return classDigit
	case unicode.In(r, unicode.Mn, unicode.Mc, unicode.Me, unicode.Cf):
		return classExtend
	case unicode.Is(unicode.Pc, r):
		return classExtendNum
	default:
		return classOther
	}
}

// standardTokens implements the standard tokenizer: the word-break rules of
// UAX #29, dropping the segments that hold no letter, digit or emoji.
func standardTokens(text string) []string {
	runes := []rune(text)

	var out []string

	for i := 0; i < len(runes); {
		end, word := nextSegment(runes, i)
		if word {
			out = appendToken(out, runes[i:end])
		}

		i = end
	}

	return out
}

// appendToken adds a token, splitting it at maxTokenLength.
func appendToken(out []string, word []rune) []string {
	for len(word) > maxTokenLength {
		out = append(out, string(word[:maxTokenLength]))
		word = word[maxTokenLength:]
	}

	return append(out, string(word))
}

// nextSegment returns the end of the segment starting at i and whether it
// contains a letter or digit, or is an emoji.
func nextSegment(runes []rune, i int) (end int, word bool) {
	if n := emojiLen(runes[i:]); n > 0 {
		return i + n, true
	}

	return nextWord(runes, i)
}

func nextWord(runes []rune, i int) (end int, word bool) {
	last := runes[i]
	first := classify(last)
	word = wordClass(first) || first == classIdeograph

	if !word && first != classExtend && first != classExtendNum {
		return i + 1, false
	}

	j := i + 1
	for j < len(runes) {
		if classify(runes[j]) == classExtend {
			j++

			continue
		}

		n := follows(last, runes, j)
		if n == 0 {
			break
		}

		j += n
		last = runes[j-1]
		word = word || wordClass(classify(last))
	}

	return j, word
}

// follows returns how many characters at runes[j] stay in the word whose last
// character is last, without those that extend it.
func follows(last rune, runes []rune, j int) int {
	const withNext = 2

	prev, cur := classify(last), classify(runes[j])

	switch {
	case joins(prev, cur):
		return 1
	case bridges(prev, cur, runes, j), isHebrew(last) && runes[j] == '"' && j+1 < len(runes) && isHebrew(runes[j+1]):
		return withNext
	case isHebrew(last) && runes[j] == '\'':
		return 1 // a geresh typed as an apostrophe, also at the end of a word
	default:
		return 0
	}
}

// isHebrew reports whether r is a Hebrew letter, which quotes do not end.
func isHebrew(r rune) bool { return unicode.Is(unicode.Hebrew, r) && unicode.IsLetter(r) }

// emojiLen returns the length of the emoji that runes starts with, or 0: a
// keycap, a flag, or an emoji with its modifiers and what a joiner adds to it.
func emojiLen(runes []rune) int {
	if n := keycapLen(runes); n > 0 {
		return n
	}

	if n := flagLen(runes); n > 0 {
		return n
	}

	if emojiClass(runes[0]) != classEmoji {
		return 0
	}

	n := 1 + extendLen(runes[1:])
	for n < len(runes) && emojiClass(runes[n]) == classEmoji && (runes[n-1] == joiner || unicode.Is(unicode.Sk, runes[n])) {
		n += 1 + extendLen(runes[n+1:])
	}

	return n
}

// flagLen returns the length of the pair of regional indicators that runes
// starts with, or 0.
func flagLen(runes []rune) int {
	const pair = 2

	if len(runes) < pair || emojiClass(runes[0]) != classRegional || emojiClass(runes[1]) != classRegional {
		return 0
	}

	return pair + extendLen(runes[pair:])
}

// keycapLen returns the length of the keycap that runes starts with, or 0.
func keycapLen(runes []rune) int {
	if !strings.ContainsRune("0123456789#*", runes[0]) {
		return 0
	}

	rest := runes[1:]
	if len(rest) > 0 && rest[0] == emojiPresentation {
		rest = rest[1:]
	}

	if len(rest) == 0 || rest[0] != keycap {
		return 0
	}

	return len(runes) - len(rest) + 1
}

// extendLen counts the leading characters that extend an emoji. The text
// presentation selector ends one.
func extendLen(runes []rune) int {
	n := slices.IndexFunc(runes, func(r rune) bool { return r == textPresentation || classify(r) != classExtend })
	if n < 0 {
		return len(runes)
	}

	return n
}

// wordClass reports whether a class makes a segment a word.
func wordClass(c runeClass) bool { return c == classLetter || c == classDigit || c == classKatakana }

// joins reports whether two adjacent classes stay in one word.
func joins(prev, cur runeClass) bool {
	alnum := func(c runeClass) bool { return c == classLetter || c == classDigit }

	switch {
	case alnum(prev) && alnum(cur), prev == classKatakana && cur == classKatakana:
		return true
	case cur == classExtendNum:
		return alnum(prev) || prev == classKatakana || prev == classExtendNum
	case prev == classExtendNum:
		return alnum(cur) || cur == classKatakana
	default:
		return false
	}
}

// bridges reports whether the punctuation at runes[j] sits between two letters
// or two digits it joins, as in "example.com", "don't" and "3.14".
func bridges(prev, cur runeClass, runes []rune, j int) bool {
	if j+1 >= len(runes) || classify(runes[j+1]) != prev {
		return false
	}

	return (prev == classLetter && (cur == classMidLetter || cur == classMidNumBoth)) ||
		(prev == classDigit && (cur == classMidNum || cur == classMidNumBoth))
}
