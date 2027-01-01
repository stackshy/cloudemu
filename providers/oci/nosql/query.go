package nosql

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/ocierr"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
)

// Statement kinds the query endpoint runs. OCI's NoSQL REST API has no
// multi-delete operation of its own; DELETE FROM over the query endpoint is
// how several rows go at once.
const (
	dmlSelect = "SELECT"
	dmlDelete = "DELETE FROM"
)

// deletedRowsField is the column OCI reports a DELETE's row count in.
const deletedRowsField = "NumRowsDeleted"

// condition is one `column = literal` equality test.
type condition struct {
	Column string
	Value  string
}

// QueryOCI runs one SELECT or DELETE statement against a table in the given
// compartment. Only `SELECT *` and `DELETE FROM`, each with AND-ed equality
// conditions on declared columns, are parsed; anything else is refused by
// name rather than accepted and quietly reinterpreted.
//
// A SELECT returns up to limit rows (all for zero or less) after those of the
// page that returned token, and the token of the next page, "" on the last. A
// row written or deleted between two pages does not shift the second.
func (m *Mock) QueryOCI(
	_ context.Context, compartmentID, statement, token string, limit int,
) (rows []map[string]any, next string, err error) {
	if compartmentID == "" {
		return nil, "", cerrors.New(cerrors.InvalidArgument, "compartmentId is required")
	}

	if missing := ocierr.Required("statement", statement); missing != nil {
		return nil, "", missing
	}

	stmt := normaliseStatement(statement)
	upper := strings.ToUpper(stmt)

	switch {
	case strings.HasPrefix(upper, dmlSelect):
		return m.runSelect(compartmentID, stmt, token, limit)
	case strings.HasPrefix(upper, dmlDelete):
		rows, err = m.runDelete(compartmentID, stmt)

		return rows, "", err
	}

	return nil, "", cerrors.Newf(cerrors.InvalidArgument,
		"unsupported statement %q; CloudEmu's query endpoint runs SELECT * and DELETE FROM over one table "+
			"with AND-ed equality conditions", leadingWords(stmt))
}

func (m *Mock) runSelect(compartmentID, stmt, token string, limit int) (rows []map[string]any, next string, err error) {
	table, conds, err := parseDML(stmt, dmlSelect)
	if err != nil {
		return nil, "", err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	t, err := m.lookup(compartmentID, table)
	if err != nil {
		return nil, "", err
	}

	matched, next, err := m.matchRows(t, conds, token, limit)
	if err != nil {
		return nil, "", err
	}

	rows = make([]map[string]any, 0, len(matched))
	for _, item := range matched {
		rows = append(rows, visible(item))
	}

	return rows, next, nil
}

func (m *Mock) runDelete(compartmentID, stmt string) ([]map[string]any, error) {
	table, conds, err := parseDML(stmt, dmlDelete)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	t, err := m.lookup(compartmentID, table)
	if err != nil {
		return nil, err
	}

	matched, _, err := m.matchRows(t, conds, "", 0)
	if err != nil {
		return nil, err
	}

	for _, item := range matched {
		t.items.Delete(itemKey(t, item))
	}

	return []map[string]any{{deletedRowsField: len(matched)}}, nil
}

// matchRows returns the unexpired rows satisfying every condition, in the
// order of their primary key text: up to limit rows (all for zero or less)
// after the position token carries, and the token of the next page. Callers
// must hold m.mu.
func (m *Mock) matchRows(t *tableData, conds []condition, token string, limit int) (rows []map[string]any, next string, err error) {
	declared := make([]condition, 0, len(conds))

	for _, c := range conds {
		i := columnIndex(t, c.Column)
		if i < 0 {
			return nil, "", cerrors.Newf(cerrors.InvalidArgument, "column %q is not declared on table %q", c.Column, t.Name)
		}

		declared = append(declared, condition{Column: t.Schema.Columns[i].Name, Value: c.Value})
	}

	return pagination.StorePage(t.items, "", token, limit, func(_ string, item map[string]any) bool {
		return !m.expired(t, item) && rowMatches(t, item, declared)
	})
}

// rowMatches reports whether a row satisfies every condition. A condition on a
// numeric column is compared numerically: a DOUBLE holding 5 and the literal
// 5.0 are the same value, which their text forms are not. Every other column
// is compared by text, so a STRING "007" and the literal 7 stay apart. A null
// or missing value equals no literal.
func rowMatches(t *tableData, item map[string]any, conds []condition) bool {
	for _, c := range conds {
		v := item[c.Column]
		if v == nil {
			return false
		}

		got := fmt.Sprintf("%v", v)

		if isNumericColumn(t, c.Column) {
			if compareStrings(got, c.Value) != 0 {
				return false
			}

			continue
		}

		if got != c.Value {
			return false
		}
	}

	return true
}

// isNumericColumn reports whether a column's declared type orders numerically.
func isNumericColumn(t *tableData, name string) bool {
	i := columnIndex(t, name)
	if i < 0 {
		return false
	}

	switch t.Schema.Columns[i].Type {
	case typeInteger, typeLong, typeFloat, typeDouble, typeNumber:
		return true
	}

	return false
}

// parseDML splits "<verb> [*] FROM table [WHERE conds]" and refuses the
// clauses the mock does not run.
func parseDML(stmt, verb string) (table string, conds []condition, err error) {
	rest := strings.TrimSpace(stmt[len(verb):])

	if verb == dmlSelect {
		if !strings.HasPrefix(rest, "*") {
			return "", nil, cerrors.New(cerrors.InvalidArgument,
				"only SELECT * is supported; column projections, aggregates and joins are not")
		}

		rest = strings.TrimSpace(rest[1:])

		if !strings.HasPrefix(strings.ToUpper(rest), "FROM ") {
			return "", nil, cerrors.New(cerrors.InvalidArgument, "SELECT * must be followed by FROM <table>")
		}

		rest = strings.TrimSpace(rest[len("FROM "):])
	}

	words := splitWords(rest)
	if len(words) == 0 {
		return "", nil, cerrors.New(cerrors.InvalidArgument, "statement names no table")
	}

	if table, err = requireIdentifier(words[0], "table name"); err != nil {
		return "", nil, err
	}

	tail := strings.Join(words[1:], " ")
	if tail == "" {
		return table, nil, nil
	}

	if !strings.HasPrefix(strings.ToUpper(tail), "WHERE ") {
		return "", nil, cerrors.Newf(cerrors.InvalidArgument,
			"unsupported clause %q; CloudEmu runs a WHERE of AND-ed equality conditions and nothing else", tail)
	}

	conds, err = parseConditions(tail[len("WHERE "):])

	return table, conds, err
}

// parseConditions reads `col = literal [AND col = literal]...`.
func parseConditions(clause string) ([]condition, error) {
	var out []condition

	for _, part := range splitAnd(clause) {
		eq := strings.IndexByte(part, '=')
		if eq < 0 {
			return nil, cerrors.Newf(cerrors.InvalidArgument,
				"unsupported condition %q; CloudEmu compares a column to a literal with =", part)
		}

		col, err := requireIdentifier(part[:eq], "column name")
		if err != nil {
			return nil, err
		}

		literal, err := parseLiteral(strings.TrimSpace(part[eq+1:]))
		if err != nil {
			return nil, err
		}

		out = append(out, condition{Column: col, Value: literal})
	}

	if len(out) == 0 {
		return nil, cerrors.New(cerrors.InvalidArgument, "WHERE names no conditions")
	}

	return out, nil
}

// splitAnd splits on the AND keyword, case-insensitively, leaving an AND inside
// a quoted literal alone.
func splitAnd(clause string) []string {
	var (
		out   []string
		words = splitWords(clause)
		cur   []string
	)

	for _, w := range words {
		if strings.EqualFold(w, "AND") {
			out = append(out, strings.Join(cur, " "))
			cur = nil

			continue
		}

		if strings.EqualFold(w, "OR") {
			// Reported as an unsupported condition by parseConditions, which
			// sees the OR still embedded in the part it cannot read.
			cur = append(cur, w)

			continue
		}

		cur = append(cur, w)
	}

	if len(cur) > 0 {
		out = append(out, strings.Join(cur, " "))
	}

	return out
}

// parseLiteral normalises a quoted string, number or boolean to the text form
// row values are compared in.
func parseLiteral(raw string) (string, error) {
	if raw == "" {
		return "", cerrors.New(cerrors.InvalidArgument, "condition names no value")
	}

	if (strings.HasPrefix(raw, `"`) && strings.HasSuffix(raw, `"`)) ||
		(strings.HasPrefix(raw, `'`) && strings.HasSuffix(raw, `'`)) {
		if len(raw) < 2 { //nolint:mnd // a quoted literal is at least both quotes
			return "", cerrors.Newf(cerrors.InvalidArgument, "unterminated literal %q", raw)
		}

		return raw[1 : len(raw)-1], nil
	}

	if strings.EqualFold(raw, "true") || strings.EqualFold(raw, "false") {
		return strings.ToLower(raw), nil
	}

	if _, err := strconv.ParseFloat(raw, 64); err != nil {
		return "", cerrors.Newf(cerrors.InvalidArgument,
			"literal %q is not a quoted string, a number or a boolean", raw)
	}

	return raw, nil
}
