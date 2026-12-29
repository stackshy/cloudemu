package searchengine

import (
	"strings"
	"unicode"
)

// Built-in analyzers the engine implements.
const (
	analyzerStandard   = "standard"
	analyzerDefault    = "default"
	analyzerSimple     = "simple"
	analyzerWhitespace = "whitespace"
	analyzerKeyword    = "keyword"
)

// maxTokenLength is where the standard tokenizer splits a longer token.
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
		return strings.Fields(text)
	case analyzerSimple:
		return lowerAll(strings.FieldsFunc(text, func(r rune) bool { return !unicode.IsLetter(r) }))
	default:
		return lowerAll(standardTokens(text))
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
)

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

func classify(r rune) runeClass {
	if c := punctClass(r); c != classOther {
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
// UAX #29, dropping the segments that hold no letter or digit.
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
// contains a letter or digit.
func nextSegment(runes []rune, i int) (end int, word bool) {
	prev := classify(runes[i])
	word = wordClass(prev) || prev == classIdeograph

	if !word && prev != classExtend && prev != classExtendNum {
		return i + 1, false
	}

	j := i + 1
	for j < len(runes) {
		cur := classify(runes[j])

		switch {
		case cur == classExtend:
			j++
			continue
		case joins(prev, cur):
			j++
		case bridges(prev, cur, runes, j):
			cur = classify(runes[j+1])
			j += 2
		default:
			return j, word
		}

		prev = cur
		word = word || wordClass(cur)
	}

	return j, word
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
