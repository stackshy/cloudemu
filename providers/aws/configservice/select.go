package configservice

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/configservice/driver"
)

// selectQuery is the minimal parsed form of a SelectResourceConfig /
// SelectAggregateResourceConfig expression the emulator supports: a projection
// ("*", meaning the scalar fields, or an explicit list of top-level fields) plus
// the conditions of an optional WHERE clause.
type selectQuery struct {
	fields []string // documented names of the projected top-level fields
	where  []condition
}

// fieldResourceType is the property every WHERE clause has to compare.
const fieldResourceType = "resourceType"

// fieldItemStatus is the one scalar "SELECT *" leaves out.
const fieldItemStatus = "configurationItemStatus"

// Properties of an item whose names are common words.
const (
	fieldArn  = "arn"
	fieldTags = "tags"
)

// itemVersion is the version of the configuration item format.
const itemVersion = "1.3"

// selectRow returns every projectable field of an item under its documented
// name.
func selectRow(i *driver.ConfigurationItem) map[string]any {
	row := map[string]any{
		"accountId":                    i.AccountID,
		fieldArn:                       i.Arn,
		"awsRegion":                    i.AwsRegion,
		"configuration":                json.RawMessage(orNull(i.Configuration)),
		"configurationItemCaptureTime": eventTime(i.CaptureTime),
		fieldItemStatus:                i.ConfigurationState,
		"resourceId":                   i.ResourceID,
		"resourceName":                 i.ResourceName,
		fieldResourceType:              i.ResourceType,
		"supplementaryConfiguration":   rawValues(i.SupplementaryConfig),
		fieldTags:                      i.Tags,
		"version":                      itemVersion,
	}

	if i.AvailabilityZone != "" {
		row["availabilityZone"] = i.AvailabilityZone
	}

	if !i.ResourceCreated.IsZero() {
		row["resourceCreationTime"] = eventTime(i.ResourceCreated)
	}

	return row
}

// orNull returns s when it is JSON, and null when it is empty. A configuration
// PutResourceConfig supplied as plain text is quoted.
func orNull(s string) string {
	if s == "" {
		return "null"
	}

	if !json.Valid([]byte(s)) {
		quoted, _ := json.Marshal(s)

		return string(quoted)
	}

	return s
}

// rawValues renders a map whose values are themselves JSON documents.
func rawValues(in map[string]string) map[string]json.RawMessage {
	out := make(map[string]json.RawMessage, len(in))
	for k, v := range in {
		out[k] = json.RawMessage(orNull(v))
	}

	return out
}

// invalidExpression returns a typed InvalidExpressionException.
func invalidExpression(format string, args ...any) error {
	return tagged(driver.ExInvalidExpression, invalidArgCode, format, args...)
}

// parseSelect parses the supported subset of the Config SQL SELECT grammar. An
// expression using syntax outside the supported subset (unknown projected field,
// a WHERE clause the emulator can't model) is a typed InvalidExpressionException
// rather than silently-wrong rows.
func parseSelect(expression string) (selectQuery, error) {
	q := selectQuery{}

	expr := strings.TrimSpace(strings.NewReplacer("\n", " ", "\r", " ", "\t", " ").Replace(expression))
	// Drop a single trailing semicolon if present.
	expr = strings.TrimSuffix(expr, ";")

	lower := strings.ToLower(expr)
	if !strings.HasPrefix(lower, "select ") {
		return q, invalidExpression("expression must start with SELECT")
	}

	rest := strings.TrimSpace(expr[len("select "):])
	lowerRest := strings.ToLower(rest)

	// Split off an optional WHERE clause.
	whereIdx := indexKeyword(lowerRest, "where")

	selectPart := rest
	wherePart := ""

	if whereIdx >= 0 {
		selectPart = strings.TrimSpace(rest[:whereIdx])
		wherePart = strings.TrimSpace(rest[whereIdx+len("where"):])
	}

	if err := q.parseProjection(selectPart); err != nil {
		return q, err
	}

	if whereIdx >= 0 {
		if err := q.parseWhere(wherePart); err != nil {
			return q, err
		}
	}

	return q, nil
}

func (q *selectQuery) parseProjection(selectPart string) error {
	if selectPart == "" {
		return invalidExpression("SELECT projection is empty")
	}

	if selectPart == driver.AllSelectFields {
		q.fields = driver.ScalarSelectFields()

		return nil
	}

	for _, f := range strings.Split(selectPart, ",") {
		if strings.TrimSpace(f) == "" {
			return invalidExpression("empty projected field")
		}

		field, ok := driver.SelectField(f)
		if !ok {
			return invalidExpression("unsupported projected field %q", strings.TrimSpace(f))
		}

		q.fields = append(q.fields, field)
	}

	return nil
}

// indexKeyword returns the byte index of a standalone lowercase keyword in s
// (bounded by spaces), or -1. s must already be lowercased.
func indexKeyword(s, kw string) int {
	from := 0

	for {
		i := strings.Index(s[from:], kw)
		if i < 0 {
			return -1
		}

		abs := from + i
		beforeOK := abs == 0 || s[abs-1] == ' '
		afterIdx := abs + len(kw)
		afterOK := afterIdx >= len(s) || s[afterIdx] == ' '

		if beforeOK && afterOK {
			return abs
		}

		from = abs + len(kw)
	}
}

// projectItem renders a single configuration item into the query's projection.
func (q *selectQuery) projectItem(item *driver.ConfigurationItem) (string, error) {
	all := selectRow(item)
	row := make(map[string]any, len(q.fields))

	for _, f := range q.fields {
		if v, ok := all[f]; ok {
			row[f] = v
		}
	}

	b, err := json.Marshal(row)
	if err != nil {
		return "", err
	}

	return string(b), nil
}

const (
	configurationPrefix = "configuration."

	// minWildcardLen is the shortest LIKE value Config accepts with a wildcard.
	minWildcardLen = 3
)

// condition is one comparison of a WHERE clause: the property has one of values,
// or matches like.
type condition struct {
	path   []string // below configuration; nil for a top-level property
	field  string   // documented name of a top-level property; empty with path
	values []string
	like   string
}

// parseWhere reads conditions joined by AND: "property = value",
// "property IN (value, ...)" and "property LIKE 'prefix%'". One of them has to
// be on resourceType. OR, NOT and BETWEEN are refused.
func (q *selectQuery) parseWhere(wherePart string) error {
	tokens, err := whereTokens(wherePart)
	if err != nil {
		return err
	}

	p := whereParser{tokens: tokens, clause: wherePart}

	for {
		c, err := p.condition()
		if err != nil {
			return err
		}

		q.where = append(q.where, c)

		if p.done() {
			break
		}

		if !p.keyword("and") {
			return p.unsupported()
		}
	}

	if !slices.ContainsFunc(q.where, func(c condition) bool { return c.field == fieldResourceType }) {
		return invalidExpression("unsupported WHERE clause %q (a condition on resourceType is required)", wherePart)
	}

	return nil
}

// whereTokens splits a WHERE clause into quoted values, punctuation and words.
func whereTokens(clause string) ([]string, error) {
	re := regexp.MustCompile(`^\s*('[^']*'|"[^"]*"|[(),=]|[^\s(),='"]+)`)

	var out []string

	for rest := strings.TrimSpace(clause); rest != ""; rest = strings.TrimSpace(rest) {
		m := re.FindStringSubmatch(rest)
		if m == nil {
			return nil, invalidExpression("unsupported WHERE clause %q", clause)
		}

		out = append(out, m[1])
		rest = rest[len(m[0]):]
	}

	return out, nil
}

type whereParser struct {
	tokens []string
	clause string
}

func (p *whereParser) done() bool { return len(p.tokens) == 0 }

func (p *whereParser) unsupported() error {
	return invalidExpression("unsupported WHERE clause %q", p.clause)
}

// keyword consumes the next token if it is word.
func (p *whereParser) keyword(word string) bool {
	if p.done() || !strings.EqualFold(p.tokens[0], word) {
		return false
	}

	p.tokens = p.tokens[1:]

	return true
}

// value consumes a quoted value, a number or a boolean.
func (p *whereParser) value() (string, error) {
	if p.done() || slices.Contains([]string{"(", ")", ",", "="}, p.tokens[0]) {
		return "", p.unsupported()
	}

	v := strings.Trim(p.tokens[0], `'"`)
	if v == "" {
		return "", invalidExpression("empty value in WHERE clause %q", p.clause)
	}

	p.tokens = p.tokens[1:]

	return v, nil
}

func (p *whereParser) condition() (condition, error) {
	if p.done() {
		return condition{}, p.unsupported()
	}

	c, err := whereProperty(p.tokens[0])
	if err != nil {
		return c, err
	}

	p.tokens = p.tokens[1:]

	switch {
	case p.keyword("="):
		c.values = make([]string, 1)
		c.values[0], err = p.value()

		return c, err
	case p.keyword("in"):
		c.values, err = p.list()

		return c, err
	case p.keyword("like"):
		c.like, err = p.value()
		if err == nil {
			err = validLike(c.like)
		}

		return c, err
	default:
		return c, p.unsupported()
	}
}

// list consumes "(value, ...)".
func (p *whereParser) list() ([]string, error) {
	if !p.keyword("(") {
		return nil, p.unsupported()
	}

	var out []string

	for {
		v, err := p.value()
		if err != nil {
			return nil, err
		}

		out = append(out, v)

		if p.keyword(")") {
			return out, nil
		}

		if !p.keyword(",") {
			return nil, p.unsupported()
		}
	}
}

// whereProperty resolves the property a condition compares: a top-level scalar
// or a path below configuration.
func whereProperty(name string) (condition, error) {
	if strings.HasPrefix(strings.ToLower(name), configurationPrefix) {
		return condition{path: strings.Split(name[len(configurationPrefix):], ".")}, nil
	}

	field, ok := driver.SelectField(name)
	if !ok || (field != fieldItemStatus && !slices.Contains(driver.ScalarSelectFields(), field)) {
		return condition{}, invalidExpression("unsupported WHERE column %q", name)
	}

	return condition{field: field}, nil
}

// validLike checks the wildcard rules of Config: only the last character may be
// % or _, after at least three others.
func validLike(pattern string) error {
	i := strings.IndexAny(pattern, "%_")
	if i >= 0 && (i != len(pattern)-1 || i < minWildcardLen) {
		return invalidExpression("unsupported wildcard in %q: only a suffix after three or more characters is supported", pattern)
	}

	return nil
}

// matches reports whether item meets every condition of the WHERE clause.
func (q *selectQuery) matches(item *driver.ConfigurationItem) bool {
	for i := range q.where {
		if !slices.ContainsFunc(q.where[i].actual(item), q.where[i].accepts) {
			return false
		}
	}

	return true
}

// actual returns the values item has for the property. A property inside an
// array has one per element.
func (c *condition) actual(item *driver.ConfigurationItem) []string {
	if c.path == nil {
		s, _ := selectRow(item)[c.field].(string)

		return []string{s}
	}

	var doc any

	dec := json.NewDecoder(strings.NewReader(item.Configuration))
	dec.UseNumber()

	if dec.Decode(&doc) != nil {
		return nil
	}

	return scalarsAt(doc, c.path)
}

// scalarsAt returns the scalars at path below v, looking into every element of
// an array on the way.
func scalarsAt(v any, path []string) []string {
	switch t := v.(type) {
	case []any:
		out := make([]string, 0, len(t))
		for _, e := range t {
			out = append(out, scalarsAt(e, path)...)
		}

		return out
	case map[string]any:
		return scalarsIn(t, path)
	case nil:
		return nil
	}

	if len(path) > 0 {
		return nil
	}

	return []string{fmt.Sprint(v)}
}

func scalarsIn(object map[string]any, path []string) []string {
	if len(path) == 0 {
		return nil
	}

	for k, v := range object {
		if strings.EqualFold(k, path[0]) {
			return scalarsAt(v, path[1:])
		}
	}

	return nil
}

func (c *condition) accepts(v string) bool {
	if c.like == "" {
		return slices.Contains(c.values, v)
	}

	prefix := c.like[:len(c.like)-1]

	switch c.like[len(c.like)-1] {
	case '%':
		return strings.HasPrefix(v, prefix)
	case '_':
		return strings.HasPrefix(v, prefix) && len([]rune(v)) == len([]rune(prefix))+1
	default:
		return v == c.like
	}
}
