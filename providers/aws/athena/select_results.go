package athena

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/athena/driver"
)

// There is no query engine, but a table-less SELECT of literals (SELECT 1,
// SELECT 'a' AS x, 2) has a fully determined result, so GetQueryResults
// returns it like Athena does: a header row of column names followed by one
// data row.

const (
	selectKeyword = "SELECT"
	typeVarchar   = "varchar"
	typeInteger   = "integer"
	typeBigint    = "bigint"
	typeDecimal   = "decimal"
	typeBoolean   = "boolean"
	typeUnknown   = "unknown"
)

var (
	intLiteral     = regexp.MustCompile(`^-?\d+$`)
	decimalLiteral = regexp.MustCompile(`^-?\d+\.\d+$`)
	aliasPattern   = regexp.MustCompile(`(?i)^(.*\S)\s+AS\s+("?)([A-Za-z_][A-Za-z0-9_]*)("?)$`)
)

// literalSelectResults evaluates a literal-only SELECT. It reports false for
// any query it cannot evaluate.
func literalSelectResults(query string) (*driver.QueryResults, bool) {
	q := strings.TrimSpace(strings.TrimRight(strings.TrimSpace(query), ";"))
	if len(q) <= len(selectKeyword) || !strings.EqualFold(q[:len(selectKeyword)], selectKeyword) {
		return nil, false
	}

	rest := q[len(selectKeyword):]
	if rest[0] != ' ' && rest[0] != '\t' && rest[0] != '\n' {
		return nil, false
	}

	items, ok := splitTopLevel(strings.TrimSpace(rest))
	if !ok {
		return nil, false
	}

	cols := make([]driver.ColumnInfo, 0, len(items))
	header := driver.Row{}
	data := driver.Row{}

	for i, item := range items {
		col, cell, ok := evalSelectItem(item, i)
		if !ok {
			return nil, false
		}

		cols = append(cols, col)
		header.Data = append(header.Data, driver.Datum{VarCharValue: col.Name})
		data.Data = append(data.Data, cell)
	}

	return &driver.QueryResults{ColumnInfo: cols, Rows: []driver.Row{header, data}}, true
}

// evalSelectItem evaluates one select-list item (a literal with an optional
// alias) into its column and cell.
func evalSelectItem(item string, index int) (driver.ColumnInfo, driver.Datum, bool) {
	expr, name := item, fmt.Sprintf("_col%d", index)

	if m := aliasPattern.FindStringSubmatch(item); m != nil {
		expr, name = strings.TrimSpace(m[1]), m[3]
	}

	lit, ok := parseLiteral(expr)
	if !ok {
		return driver.ColumnInfo{}, driver.Datum{}, false
	}

	cell := driver.Datum{}
	if !lit.isNull {
		cell.VarCharValue = lit.value
	}

	return driver.ColumnInfo{Name: name, Type: lit.typ}, cell, true
}

// splitTopLevel splits on commas outside single quotes. It reports false on
// an unterminated quote or an empty item, or when parentheses or a FROM
// clause make the statement more than a literal list.
func splitTopLevel(s string) ([]string, bool) {
	var (
		items   []string
		current strings.Builder
		inQuote bool
	)

	for i := 0; i < len(s); i++ {
		c := s[i]

		switch {
		case c == '\'':
			inQuote = !inQuote

			current.WriteByte(c)
		case inQuote:
			current.WriteByte(c)
		case c == ',':
			items = append(items, strings.TrimSpace(current.String()))
			current.Reset()
		case c == '(' || c == ')':
			return nil, false
		default:
			current.WriteByte(c)
		}
	}

	if inQuote {
		return nil, false
	}

	items = append(items, strings.TrimSpace(current.String()))

	for _, it := range items {
		if it == "" {
			return nil, false
		}
	}

	return items, true
}

type literal struct {
	value  string
	typ    string
	isNull bool
}

// parseLiteral interprets one literal expression.
func parseLiteral(expr string) (literal, bool) {
	switch {
	case intLiteral.MatchString(expr):
		return literal{value: expr, typ: intType(expr)}, true
	case decimalLiteral.MatchString(expr):
		return literal{value: expr, typ: typeDecimal}, true
	case strings.EqualFold(expr, "true"), strings.EqualFold(expr, "false"):
		return literal{value: strings.ToLower(expr), typ: typeBoolean}, true
	case strings.EqualFold(expr, "null"):
		return literal{typ: typeUnknown, isNull: true}, true
	default:
		return parseStringLiteral(expr)
	}
}

// intType picks integer or bigint (or decimal past int64) for an integer literal.
func intType(expr string) string {
	n, err := strconv.ParseInt(expr, 10, 64)

	switch {
	case err != nil:
		return typeDecimal
	case n > math.MaxInt32 || n < math.MinInt32:
		return typeBigint
	default:
		return typeInteger
	}
}

// parseStringLiteral handles a single-quoted literal with ” escapes.
func parseStringLiteral(expr string) (literal, bool) {
	if len(expr) < 2 || expr[0] != '\'' || expr[len(expr)-1] != '\'' {
		return literal{}, false
	}

	inner := expr[1 : len(expr)-1]
	if strings.Contains(strings.ReplaceAll(inner, "''", ""), "'") {
		return literal{}, false
	}

	return literal{value: strings.ReplaceAll(inner, "''", "'"), typ: typeVarchar}, true
}
