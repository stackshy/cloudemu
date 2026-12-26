package gcs

import (
	"regexp"
	"strings"
)

const (
	globAny      = ".*"
	globSegment  = "[^/]*"
	globOneChar  = "[^/]"
	globAnyDirs  = "(?:.*/)?"
	globWildcard = "**"
)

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
	r := c.in[c.pos]

	switch {
	case r == '*':
		return c.star()
	case r == '[':
		return c.class()
	case r == '\\':
		return c.escaped()
	case r == '/' && c.depth > 0:
		return errSlashInBraces()
	case r == '?':
		c.out.WriteString(globOneChar)
	case r == '{':
		c.depth++
		c.out.WriteString("(?:")
	case r == '}' && c.depth > 0:
		c.depth--
		c.out.WriteString(")")
	case r == ',' && c.depth > 0:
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
		c.out.WriteString(globSegment)
		c.pos++

		return nil
	}

	if c.depth > 0 {
		return errSlashInBraces()
	}

	atBoundary := c.pos == 0 || c.in[c.pos-1] == '/'
	c.pos += len(globWildcard)

	if atBoundary && c.pos < len(c.in) && c.in[c.pos] == '/' {
		c.out.WriteString(globAnyDirs)
		c.pos++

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

	c.out.WriteString(regexp.QuoteMeta(string(c.in[c.pos])))
	c.pos++

	return nil
}

// class translates a bracket expression: [abc], [a-z], [!abc] or [^abc].
func (c *globCompiler) class() error {
	c.pos++
	c.out.WriteString("[")

	if c.pos < len(c.in) && (c.in[c.pos] == '!' || c.in[c.pos] == '^') {
		c.out.WriteString("^")
		c.pos++
	}

	for first := true; c.pos < len(c.in); first = false {
		r := c.in[c.pos]
		c.pos++

		switch {
		case r == ']' && !first:
			c.out.WriteString("]")

			return nil
		case r == '\\' && c.pos < len(c.in):
			c.out.WriteString(classLiteral(c.in[c.pos]))
			c.pos++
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
