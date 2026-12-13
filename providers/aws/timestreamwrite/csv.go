package timestreamwrite

import (
	"strings"
	"unicode/utf8"

	"github.com/stackshy/cloudemu/v2/services/timestreamwrite/driver"
)

// csvDialect is a parsed CsvConfiguration.
type csvDialect struct {
	sep    rune
	quote  rune
	escape rune
	null   string
	trim   bool
}

// dialectFor resolves a CsvConfiguration to a dialect, applying the defaults
// (comma separator, double-quote quote character, no escape, no null marker).
// ok is false when a configured value is not one Timestream allows.
func dialectFor(c *driver.CsvConfiguration) (d csvDialect, ok bool) {
	d = csvDialect{sep: ',', quote: '"'}

	if c == nil {
		return d, true
	}

	if c.ColumnSeparator != "" {
		if d.sep, ok = separatorRune(c.ColumnSeparator); !ok {
			return d, false
		}
	}

	if c.QuoteChar != "" {
		if c.QuoteChar != "'" && c.QuoteChar != `"` {
			return d, false
		}

		d.quote, _ = utf8.DecodeRuneInString(c.QuoteChar)
	}

	if c.EscapeChar != "" {
		r, size := utf8.DecodeRuneInString(c.EscapeChar)
		if size != len(c.EscapeChar) {
			return d, false
		}

		d.escape = r
	}

	d.null = c.NullValue
	d.trim = c.TrimWhiteSpace != nil && *c.TrimWhiteSpace

	return d, true
}

// separatorRune maps the allowed column separators (comma, pipe, semicolon,
// tab, blank space) to their rune.
func separatorRune(s string) (rune, bool) {
	switch s {
	case ",", "|", ";", " ", "\t":
		r, _ := utf8.DecodeRuneInString(s)

		return r, true
	case "\\t", "/t":
		return '\t', true
	}

	return 0, false
}

func (d csvDialect) isEscape(c rune) bool {
	return d.escape != 0 && d.escape != d.quote && c == d.escape
}

// csvParser accumulates fields and rows while scanning the input.
type csvParser struct {
	d       csvDialect
	rows    [][]string
	row     []string
	field   strings.Builder
	inQuote bool
	quoted  bool
}

func (p *csvParser) endField() {
	v := p.field.String()
	if p.d.trim && !p.quoted {
		v = strings.TrimSpace(v)
	}

	p.row = append(p.row, v)
	p.field.Reset()
	p.quoted = false
}

func (p *csvParser) endRow() {
	p.endField()

	// A blank line is not a record.
	if len(p.row) == 1 && p.row[0] == "" {
		p.row = nil

		return
	}

	p.rows = append(p.rows, p.row)
	p.row = nil
}

// step consumes text[i] (and possibly the next rune) and returns the index of
// the last rune consumed.
func (p *csvParser) step(text []rune, i int) int {
	c := text[i]
	d := p.d

	switch {
	case d.isEscape(c) && i+1 < len(text):
		p.field.WriteRune(text[i+1])

		return i + 1
	case c == d.quote && (p.inQuote || p.field.Len() == 0):
		return p.quote(text, i)
	case !p.inQuote && c == d.sep:
		p.endField()
	case !p.inQuote && c == '\n':
		p.endRow()
	default:
		p.field.WriteRune(c)
	}

	return i
}

// quote handles a quote character: it opens a quoted field at the start of a
// field, and inside one either yields a literal quote (when doubled) or closes
// it.
func (p *csvParser) quote(text []rune, i int) int {
	if !p.inQuote {
		p.inQuote, p.quoted = true, true

		return i
	}

	if i+1 < len(text) && text[i+1] == p.d.quote {
		p.field.WriteRune(p.d.quote)

		return i + 1
	}

	p.inQuote = false

	return i
}

// parseCSV splits data into rows of fields. A quoted field may contain the
// separator and line breaks; a doubled quote inside a quoted field, or an
// escape character, yields the literal character.
func (d csvDialect) parseCSV(data []byte) [][]string {
	p := &csvParser{d: d}
	text := []rune(strings.ReplaceAll(string(data), "\r\n", "\n"))

	for i := 0; i < len(text); i++ {
		i = p.step(text, i)
	}

	if p.field.Len() > 0 || len(p.row) > 0 {
		p.endRow()
	}

	return p.rows
}
