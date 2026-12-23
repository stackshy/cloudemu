package resourcegraph

import (
	"regexp"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
)

// The $filter grammar of the generic resources listing (Resources - List and
// List By Resource Group, api-version 2021-04-01):
//
//	field eq|ne 'value'            field: resourceType, name, location, resourceGroup
//	tagName eq 'n' [and tagValue eq 'v']
//	substringof('value', name|resourceGroup)
//	startswith(tagName, 'prefix')
//
// Clauses join with "and" (binding tighter) and "or". Values compare
// case-insensitively except tag values, as in ARM. A quote inside a value is
// written twice, as OData escapes it ('it”s').
var (
	reFilterCompare   = regexp.MustCompile(`(?i)^(resourceType|name|location|resourceGroup|tagName|tagValue)\s+(eq|ne)\s+'((?:[^']|'')*)'$`)
	reFilterSubstring = regexp.MustCompile(`(?i)^substringof\(\s*'((?:[^']|'')*)'\s*,\s*(name|resourceGroup)\s*\)$`)
	reFilterStarts    = regexp.MustCompile(`(?i)^startswith\(\s*tagName\s*,\s*'((?:[^']|'')*)'\s*\)$`)
)

// unquote turns an OData literal's doubled quotes back into one.
func unquote(v string) string { return strings.ReplaceAll(v, "''", "'") }

const (
	fieldTagName  = "tagname"
	fieldTagValue = "tagvalue"
	colGroup      = "resourceGroup"
	opNotEqual    = "ne"
)

// rowPredicate tests one listing row.
type rowPredicate func(row map[string]any) bool

// tagClause is the tag part of an and-group: a name (exact or prefix) and an
// optional value, matched against the same tag.
type tagClause struct {
	name, value       string
	prefix, wantValue bool
	set               bool
}

// armFilter is a compiled $filter: an or of and-groups.
type armFilter struct {
	groups [][]rowPredicate
	// byTagValue is set when the filter names a tag value; ARM then leaves the
	// tags out of the listed resources.
	byTagValue bool
}

func (f *armFilter) match(row map[string]any) bool {
	if len(f.groups) == 0 {
		return true
	}

	for _, group := range f.groups {
		if allMatch(group, row) {
			return true
		}
	}

	return false
}

func allMatch(preds []rowPredicate, row map[string]any) bool {
	for _, p := range preds {
		if !p(row) {
			return false
		}
	}

	return true
}

// parseARMFilter compiles a generic-resources $filter. An empty filter
// matches everything.
func parseARMFilter(filter string) (*armFilter, error) {
	f := &armFilter{}

	filter = strings.TrimSpace(filter)
	if filter == "" {
		return f, nil
	}

	for _, part := range splitOutsideQuotes(filter, "or") {
		group, byValue, err := parseAndGroup(part)
		if err != nil {
			return nil, err
		}

		f.groups = append(f.groups, group)
		f.byTagValue = f.byTagValue || byValue
	}

	return f, nil
}

func parseAndGroup(expr string) (preds []rowPredicate, byTagValue bool, err error) {
	var tag tagClause

	for _, clause := range splitOutsideQuotes(expr, "and") {
		clause = strings.TrimSpace(clause)

		pred, err := parseClause(clause, &tag)
		if err != nil {
			return nil, false, err
		}

		if pred != nil {
			preds = append(preds, pred)
		}
	}

	if tag.wantValue && !tag.set {
		return nil, false, invalid("invalid $filter %q: tagValue needs a tagName", expr)
	}

	if tag.set {
		preds = append(preds, tag.match)
	}

	return preds, tag.wantValue, nil
}

// parseClause compiles one clause. Tag clauses fold into tag and return nil.
func parseClause(clause string, tag *tagClause) (rowPredicate, error) {
	if m := reFilterSubstring.FindStringSubmatch(clause); m != nil {
		col, want := filterColumn(m[2]), strings.ToLower(unquote(m[1]))

		return func(row map[string]any) bool {
			return strings.Contains(strings.ToLower(valueString(row[col])), want)
		}, nil
	}

	if m := reFilterStarts.FindStringSubmatch(clause); m != nil {
		tag.name, tag.prefix, tag.set = unquote(m[1]), true, true
		return nil, nil
	}

	m := reFilterCompare.FindStringSubmatch(clause)
	if m == nil {
		return nil, invalid("invalid $filter clause %q", clause)
	}

	field, op, value := strings.ToLower(m[1]), strings.ToLower(m[2]), unquote(m[3])

	switch field {
	case fieldTagName, fieldTagValue:
		if op == opNotEqual {
			return nil, invalid("invalid $filter clause %q: tags support only eq", clause)
		}

		if field == fieldTagName {
			tag.name, tag.set = value, true
		} else {
			tag.value, tag.wantValue = value, true
		}

		return nil, nil
	}

	col := filterColumn(field)

	return func(row map[string]any) bool {
		return strings.EqualFold(valueString(row[col]), value) == (op != opNotEqual)
	}, nil
}

func filterColumn(field string) string {
	switch strings.ToLower(field) {
	case "resourcetype":
		return colType
	case "resourcegroup":
		return colGroup
	case colName:
		return colName
	default:
		return colLocation
	}
}

// match reports whether a row carries a tag whose name (case-insensitive,
// exact or by prefix) matches and, when a value is wanted, whose value equals
// it exactly.
func (t *tagClause) match(row map[string]any) bool {
	tags, _ := row["tags"].(map[string]string)

	for k, v := range tags {
		lk, ln := strings.ToLower(k), strings.ToLower(t.name)

		nameOK := lk == ln || (t.prefix && strings.HasPrefix(lk, ln))
		if nameOK && (!t.wantValue || v == t.value) {
			return true
		}
	}

	return false
}

// splitOutsideQuotes splits s on the whole word sep (case-insensitive,
// surrounded by whitespace) wherever it is not inside a quoted value.
func splitOutsideQuotes(s, sep string) []string {
	var (
		parts   []string
		start   int
		inQuote bool
	)

	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '\'':
			inQuote = !inQuote
		case !inQuote && isSpace(s[i]):
			if end, ok := wordAt(s, i, sep); ok {
				parts = append(parts, s[start:i])
				start, i = end, end-1
			}
		}
	}

	return append(parts, s[start:])
}

// wordAt reports whether s holds whitespace, sep and whitespace from i on,
// and where the text after it starts.
func wordAt(s string, i int, sep string) (int, bool) {
	j := i
	for j < len(s) && isSpace(s[j]) {
		j++
	}

	if j+len(sep) >= len(s) || !strings.EqualFold(s[j:j+len(sep)], sep) || !isSpace(s[j+len(sep)]) {
		return 0, false
	}

	j += len(sep)
	for j < len(s) && isSpace(s[j]) {
		j++
	}

	return j, true
}

func isSpace(b byte) bool { return b == ' ' || b == '\t' }

// The $expand values of the generic resources listing.
const (
	expandCreated     = "createdtime"
	expandChanged     = "changedtime"
	expandProvisioned = "provisioningstate"

	stateSucceeded = "Succeeded"
)

// parseExpand reads the comma-separated $expand list into a lower-cased set.
// Unknown values are ignored.
func parseExpand(raw string) map[string]bool {
	out := map[string]bool{}

	for _, v := range strings.Split(raw, ",") {
		if v = strings.ToLower(strings.TrimSpace(v)); v != "" {
			out[v] = true
		}
	}

	return out
}

// expandRow adds the $expand properties to a listing row: createdTime and
// changedTime when the inventory knows the creation time (it keeps no
// separate change time, so both carry it) and the resource's
// provisioningState.
func expandRow(row map[string]any, res *resourcediscovery.Resource, expand map[string]bool) {
	if len(expand) == 0 {
		return
	}

	stamp := ""
	if !res.CreatedAt.IsZero() {
		stamp = res.CreatedAt.UTC().Format(time.RFC3339Nano)
	}

	if expand[expandCreated] && stamp != "" {
		row["createdTime"] = stamp
	}

	if expand[expandChanged] && stamp != "" {
		row["changedTime"] = stamp
	}

	if expand[expandProvisioned] {
		state := stateSucceeded
		if v := valueString(res.Properties["provisioningState"]); v != "" {
			state = v
		}

		row["provisioningState"] = state
	}
}
