package configservice

import (
	"encoding/json"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/configservice/driver"
)

// selectQuery is the minimal parsed form of a SelectResourceConfig /
// SelectAggregateResourceConfig expression the emulator supports: a projection
// ("*", meaning the scalar fields, or an explicit list of top-level fields) plus an optional
// WHERE resourceType = '...' equality filter.
type selectQuery struct {
	fields       []string // documented names of the projected top-level fields
	resourceType string   // WHERE resourceType filter; empty = no filter
	hasResFilter bool
}

// itemVersion is the version of the configuration item format.
const itemVersion = "1.3"

// selectRow returns every projectable field of an item under its documented
// name.
func selectRow(i *driver.ConfigurationItem) map[string]any {
	row := map[string]any{
		"accountId":                    i.AccountID,
		"arn":                          i.Arn,
		"awsRegion":                    i.AwsRegion,
		"configuration":                json.RawMessage(orNull(i.Configuration)),
		"configurationItemCaptureTime": eventTime(i.CaptureTime),
		"configurationItemStatus":      i.ConfigurationState,
		"resourceId":                   i.ResourceID,
		"resourceName":                 i.ResourceName,
		"resourceType":                 i.ResourceType,
		"supplementaryConfiguration":   rawValues(i.SupplementaryConfig),
		"tags":                         i.Tags,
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

	expr := strings.TrimSpace(expression)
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

	if wherePart != "" {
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

func (q *selectQuery) parseWhere(wherePart string) error {
	// Only a single equality on resourceType is supported.
	const equalityParts = 2

	eq := strings.SplitN(wherePart, "=", equalityParts)
	if len(eq) != equalityParts {
		return invalidExpression("unsupported WHERE clause %q", wherePart)
	}

	col := strings.TrimSpace(eq[0])
	if !strings.EqualFold(col, "resourceType") {
		return invalidExpression("unsupported WHERE column %q (only resourceType is supported)", col)
	}

	val := strings.TrimSpace(eq[1])
	val = strings.Trim(val, "'\"")

	if val == "" {
		return invalidExpression("WHERE resourceType value is empty")
	}

	q.resourceType = val
	q.hasResFilter = true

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
