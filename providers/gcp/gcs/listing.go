package gcs

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

const (
	paramMatchGlob = "matchGlob"

	// globDelimiter is the only delimiter matchGlob works with.
	globDelimiter = "/"
	// maxGlobBytes is the longest matchGlob, in UTF-8 bytes.
	maxGlobBytes = 1024
	// globWildcard is the glob token that also matches slashes.
	globWildcard = "**"
)

// The regular expressions of the glob wildcards.
const (
	globAny     = ".*"
	globSegment = "[^/]*"
	globOneChar = "[^/]"
	globAnyDirs = "(?:.*/)?"
)

// listFilter selects the objects and common prefixes of an objects.list
// request, by the rules of
// https://cloud.google.com/storage/docs/json_api/v1/objects/list.
type listFilter struct {
	opts *driver.ListOptions
	// glob is the compiled matchGlob, nil when the request has none.
	glob *regexp.Regexp
}

func newListFilter(opts *driver.ListOptions) (*listFilter, error) {
	f := &listFilter{opts: opts}

	if opts.MatchGlob == "" {
		return f, nil
	}

	if len(opts.MatchGlob) > maxGlobBytes || !utf8.ValidString(opts.MatchGlob) {
		return nil, invalidGlob("it must be valid UTF-8 of at most 1024 bytes.")
	}

	if opts.Delimiter != "" && opts.Delimiter != globDelimiter {
		return nil, invalidGlob("with matchGlob the delimiter must be '/', got '" + opts.Delimiter + "'.")
	}

	glob, err := compileGlob(opts.MatchGlob)
	if err != nil {
		return nil, err
	}

	f.glob = glob

	return f, nil
}

// match reports whether the object named key is listed as an item, and adds the
// common prefixes it stands for to prefixes.
func (f *listFilter) match(key string, prefixes map[string]struct{}) bool {
	o := f.opts

	if !strings.HasPrefix(key, o.Prefix) || key < o.StartOffset || (o.EndOffset != "" && key >= o.EndOffset) {
		return false
	}

	if o.Delimiter == "" {
		return f.globMatches(key)
	}

	rest := key[len(o.Prefix):]

	idx := strings.Index(rest, o.Delimiter)
	if idx < 0 {
		return f.globMatches(key)
	}

	if f.glob != nil {
		return f.matchFolded(key, prefixes)
	}

	end := idx + len(o.Delimiter)
	prefixes[o.Prefix+rest[:end]] = struct{}{}

	return end == len(rest) && f.trailingIncluded(key)
}

// matchFolded applies the glob to an object whose name contains the delimiter:
// both the object and each of its prefixes are listed when the glob matches
// them, at any depth.
func (f *listFilter) matchFolded(key string, prefixes map[string]struct{}) bool {
	for i := len(f.opts.Prefix); i < len(key); i++ {
		if p := key[:i+1]; key[i] == globDelimiter[0] && f.globMatches(p) {
			prefixes[p] = struct{}{}
		}
	}

	if strings.HasSuffix(key, globDelimiter) && !f.trailingIncluded(key) {
		return false
	}

	return f.globMatches(key)
}

// trailingIncluded reports whether an object ending in the delimiter is listed
// as an item too: includeTrailingDelimiter asks for the names that end in
// exactly one.
func (f *listFilter) trailingIncluded(key string) bool {
	return f.opts.IncludeTrailingDelimiter && !strings.HasSuffix(key, f.opts.Delimiter+f.opts.Delimiter)
}

func (f *listFilter) globMatches(name string) bool {
	return f.glob == nil || f.glob.MatchString(name)
}

func invalidGlob(reason string) error {
	return &driver.GCSInvalidParameterError{Name: paramMatchGlob, Reason: reason}
}

// globCompiler translates a matchGlob pattern into a regular expression, by the
// syntax table of
// https://cloud.google.com/storage/docs/json_api/v1/objects/list#list-objects-and-prefixes-using-glob.
type globCompiler struct {
	in  []rune
	pos int
	// depth counts the open braces.
	depth int
	out   strings.Builder
}

// compileGlob compiles a pattern that must match a whole name.
func compileGlob(pattern string) (*regexp.Regexp, error) {
	c := &globCompiler{in: []rune(pattern)}
	c.out.WriteString(`(?s)\A(?:`)

	for c.pos < len(c.in) {
		if err := c.next(); err != nil {
			return nil, err
		}
	}

	if c.depth > 0 {
		return nil, invalidGlob("a '{' in '" + pattern + "' is not closed.")
	}

	c.out.WriteString(`)\z`)

	re, err := regexp.Compile(c.out.String())
	if err != nil {
		return nil, invalidGlob("'" + pattern + "' is not a valid glob pattern.")
	}

	return re, nil
}

// next translates the token at pos.
func (c *globCompiler) next() error {
	switch r := c.in[c.pos]; r {
	case '*':
		return c.star()
	case '[':
		return c.class()
	case '\\':
		return c.escaped()
	case '?':
		c.out.WriteString(globOneChar)
	case '{':
		c.depth++
		c.out.WriteString("(?:")
	default:
		if c.depth > 0 {
			return c.inBraces(r)
		}

		c.out.WriteString(regexp.QuoteMeta(string(r)))
	}

	c.pos++

	return nil
}

// inBraces translates a character that may have a meaning in a brace expansion.
func (c *globCompiler) inBraces(r rune) error {
	switch r {
	case '/':
		return errSlashInBraces()
	case '}':
		c.depth--
		c.out.WriteString(")")
	case ',':
		c.out.WriteString("|")
	default:
		c.out.WriteString(regexp.QuoteMeta(string(r)))
	}

	c.pos++

	return nil
}

// star translates "*", "**" and "**/". The last one also matches nothing at a
// directory boundary, so foo/**/bar matches foo/bar.
func (c *globCompiler) star() error {
	if !strings.HasPrefix(string(c.in[c.pos:]), globWildcard) {
		c.pos++
		c.out.WriteString(globSegment)

		return nil
	}

	if c.depth > 0 {
		return errSlashInBraces()
	}

	atBoundary := c.pos == 0 || c.in[c.pos-1] == '/'
	c.pos += len(globWildcard)

	if atBoundary && c.pos < len(c.in) && c.in[c.pos] == '/' {
		c.pos++
		c.out.WriteString(globAnyDirs)

		return nil
	}

	c.out.WriteString(globAny)

	return nil
}

// escaped translates a backslash and the character it makes literal.
func (c *globCompiler) escaped() error {
	c.pos++

	if c.pos == len(c.in) {
		return invalidGlob("a pattern cannot end in a single backslash.")
	}

	if c.in[c.pos] == '/' && c.depth > 0 {
		return errSlashInBraces()
	}

	c.pos++
	c.out.WriteString(regexp.QuoteMeta(string(c.in[c.pos-1])))

	return nil
}

// class translates a bracket expression: [abc], [a-z], [!abc] or [^abc].
func (c *globCompiler) class() error {
	c.pos++
	c.out.WriteString("[")

	if c.pos < len(c.in) && (c.in[c.pos] == '!' || c.in[c.pos] == '^') {
		c.pos++
		c.out.WriteString("^")
	}

	for first := true; c.pos < len(c.in); first = false {
		r := c.in[c.pos]
		c.pos++

		switch {
		case r == ']' && !first:
			c.out.WriteString("]")

			return nil
		case r == '\\' && c.pos < len(c.in):
			c.pos++
			c.out.WriteString(classLiteral(c.in[c.pos-1]))
		case r == '-':
			c.out.WriteString("-")
		default:
			c.out.WriteString(classLiteral(r))
		}
	}

	return invalidGlob("a '[' in '" + string(c.in) + "' is not closed.")
}

// classLiteral quotes a character for use inside a bracket expression, where
// "-" is special too.
func classLiteral(r rune) string {
	if r == '-' {
		return `\-`
	}

	return regexp.QuoteMeta(string(r))
}

func errSlashInBraces() error {
	return invalidGlob("a brace expansion ({}) cannot contain '/' or '**'.")
}
