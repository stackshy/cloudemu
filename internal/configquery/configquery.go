// Package configquery reads the projection of an AWS Config SQL SELECT
// expression. The provider runs the query and the handler names the projected
// fields in the response, so both read it here.
package configquery

import (
	"errors"
	"fmt"
	"strings"
)

// AllFields is the projection that returns every scalar field.
const AllFields = "*"

// Errors an expression is refused with.
var (
	ErrNotSelect       = errors.New("expression must start with SELECT")
	ErrEmptyProjection = errors.New("SELECT projection is empty")
	ErrEmptyField      = errors.New("empty projected field")
	ErrUnknownField    = errors.New("unsupported projected field")
)

// Query is a SELECT expression split at its WHERE clause.
type Query struct {
	Fields   []string // documented names of the projected fields, in query order
	Where    string   // the text after WHERE
	Filtered bool     // whether there is a WHERE clause
}

// ScalarFields returns the fields "SELECT *" expands to: Config returns only the
// top-level scalar fields for it.
func ScalarFields() []string {
	return []string{
		"accountId", "arn", "availabilityZone", "awsRegion", "configurationItemCaptureTime",
		"resourceCreationTime", "resourceId", "resourceName", "resourceType", "version",
	}
}

// Field returns the documented name of a projected field. SQL column names are
// case-insensitive; the result keys always use the documented casing.
func Field(name string) (string, bool) {
	name = strings.TrimSpace(name)

	for _, f := range append(ScalarFields(),
		"configuration", "configurationItemStatus", "supplementaryConfiguration", "tags") {
		if strings.EqualFold(f, name) {
			return f, true
		}
	}

	return "", false
}

// Parse splits expression and resolves its projection. The WHERE clause is left
// to the caller.
func Parse(expression string) (Query, error) {
	const keyword = "select "

	expr := strings.TrimSpace(strings.NewReplacer("\n", " ", "\r", " ", "\t", " ").Replace(expression))
	expr = strings.TrimSuffix(expr, ";")

	if len(expr) < len(keyword) || !strings.EqualFold(expr[:len(keyword)], keyword) {
		return Query{}, ErrNotSelect
	}

	var q Query

	projection := strings.TrimSpace(expr[len(keyword):])
	if i := indexWhere(projection); i >= 0 {
		q.Filtered = true
		q.Where = strings.TrimSpace(projection[i+len(where):])
		projection = strings.TrimSpace(projection[:i])
	}

	var err error
	q.Fields, err = fields(projection)

	return q, err
}

func fields(projection string) ([]string, error) {
	switch projection {
	case "":
		return nil, ErrEmptyProjection
	case AllFields:
		return ScalarFields(), nil
	}

	names := strings.Split(projection, ",")
	out := make([]string, 0, len(names))

	for _, name := range names {
		if strings.TrimSpace(name) == "" {
			return nil, ErrEmptyField
		}

		f, ok := Field(name)
		if !ok {
			return nil, fmt.Errorf("%w %q", ErrUnknownField, strings.TrimSpace(name))
		}

		out = append(out, f)
	}

	return out, nil
}

const where = "where"

// indexWhere returns the index of the WHERE keyword, bounded by spaces, or -1.
func indexWhere(s string) int {
	for i := 0; i+len(where) <= len(s); i++ {
		end := i + len(where)
		if strings.EqualFold(s[i:end], where) && (i == 0 || s[i-1] == ' ') && (end == len(s) || s[end] == ' ') {
			return i
		}
	}

	return -1
}
