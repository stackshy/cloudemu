// Package kql parses the parts of the Kusto Query Language the emulator reads:
// column types, table schemas, values and table names.
package kql

import (
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/kusto/driver"
)

const (
	bits32 = 32
	bits64 = 64
	base10 = 10
)

var (
	tableName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$|^\[\s*(?:'[^']+'|"[^"]+")\s*\]$`)
	decimal   = regexp.MustCompile(`^[+-]?\d+(\.\d+)?([eE][+-]?\d+)?$`)
	guid      = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)
	timespan  = regexp.MustCompile(`^-?(\d+\.)?\d{2}:\d{2}:\d{2}(\.\d{1,7})?$`)
)

// columnPartLen is the count of colon-separated parts in a "name:type" column
// declaration.
const columnPartLen = 2

// ParseColumnType maps a Kusto scalar type name, or one of the .NET / CLR
// aliases real Kusto accepts (Int64, System.String, ...), to its canonical
// ColumnType. ok is false for an unknown type.
func ParseColumnType(name string) (driver.ColumnType, bool) {
	aliases := map[string]driver.ColumnType{
		"string": driver.TypeString, "system.string": driver.TypeString,
		"long": driver.TypeLong, "int64": driver.TypeLong, "system.int64": driver.TypeLong,
		"int": driver.TypeInt, "int32": driver.TypeInt, "system.int32": driver.TypeInt,
		"real": driver.TypeReal, "double": driver.TypeReal, "system.double": driver.TypeReal,
		"bool": driver.TypeBool, "boolean": driver.TypeBool, "system.boolean": driver.TypeBool,
		"datetime": driver.TypeDateTime, "date": driver.TypeDateTime, "system.datetime": driver.TypeDateTime,
		"timespan": driver.TypeTimespan, "time": driver.TypeTimespan, "system.timespan": driver.TypeTimespan,
		"dynamic": driver.TypeDynamic, "object": driver.TypeDynamic, "system.object": driver.TypeDynamic,
		"guid": driver.TypeGUID, "uuid": driver.TypeGUID, "system.guid": driver.TypeGUID,
		"decimal": driver.TypeDecimal, "sqldecimal": driver.TypeDecimal, "system.data.sqltypes.sqldecimal": driver.TypeDecimal,
	}

	t, ok := aliases[strings.ToLower(strings.TrimSpace(name))]

	return t, ok
}

// CSLSchema renders columns as the comma-separated "name:type" CSL schema string
// Kusto uses in .create table and .show table cslschema (e.g. "id:long,name:string").
func CSLSchema(cols []driver.Column) string {
	parts := make([]string, len(cols))
	for i, c := range cols {
		parts[i] = c.Name + ":" + string(c.Type)
	}

	return strings.Join(parts, ",")
}

// ParseColumnList parses the parenthesised column list of a Kusto table schema
// declaration: the "id:long, name:string, ts:datetime" body of
// .create table T (...), into an ordered, typed column set. The surrounding
// parentheses may be present or absent. It errors on an empty list, a malformed
// "name:type" pair, a duplicate column name, or an unknown scalar type.
func ParseColumnList(def string) ([]driver.Column, error) {
	def = strings.TrimSpace(def)
	def = strings.TrimPrefix(def, "(")
	def = strings.TrimSuffix(def, ")")
	def = strings.TrimSpace(def)

	if def == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "table schema has no columns")
	}

	cols := make([]driver.Column, 0)
	seen := make(map[string]bool)

	for _, raw := range strings.Split(def, ",") {
		col, err := parseColumn(raw)
		if err != nil {
			return nil, err
		}

		if seen[strings.ToLower(col.Name)] {
			return nil, cerrors.Newf(cerrors.InvalidArgument, "duplicate column: %s", col.Name)
		}

		seen[strings.ToLower(col.Name)] = true

		cols = append(cols, col)
	}

	return cols, nil
}

// parseColumn parses a single "name:type" declaration into a typed Column.
func parseColumn(raw string) (driver.Column, error) {
	parts := strings.SplitN(strings.TrimSpace(raw), ":", columnPartLen)
	if len(parts) != columnPartLen {
		return driver.Column{}, cerrors.Newf(cerrors.InvalidArgument, "malformed column declaration: %q", raw)
	}

	name := strings.TrimSpace(parts[0])
	if name == "" {
		return driver.Column{}, cerrors.Newf(cerrors.InvalidArgument, "empty column name in %q", raw)
	}

	typ, ok := ParseColumnType(parts[1])
	if !ok {
		return driver.Column{}, cerrors.Newf(cerrors.InvalidArgument, "unknown column type: %q", strings.TrimSpace(parts[1]))
	}

	return driver.Column{Name: name, Type: typ}, nil
}

// TableName returns the table a query names when the query is nothing but a
// table name, plain or as ['name'].
func TableName(query string) (string, bool) {
	query = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(query), ";"))
	if !tableName.MatchString(query) {
		return "", false
	}

	return strings.Trim(query, `[]'" `), true
}

// Value reads the text of a value of type t, in the form the query endpoint
// sends it. A text that is not a value of the type is null, which is nil. A
// string is never null.
func Value(t driver.ColumnType, text string) any {
	if t == driver.TypeString {
		return text
	}

	text = strings.TrimSpace(text)

	switch t { //nolint:exhaustive // the default handles the types kept as text
	case driver.TypeLong:
		return integer(text, bits64)
	case driver.TypeInt:
		return integer(text, bits32)
	case driver.TypeReal:
		return realNumber(text)
	case driver.TypeBool:
		return boolean(text)
	case driver.TypeDateTime:
		return dateTime(text)
	default:
		return textValue(t, text)
	}
}

func integer(text string, bits int) any {
	n, err := strconv.ParseInt(text, base10, bits)
	if err != nil {
		return nil
	}

	return n
}

func realNumber(text string) any {
	f, err := strconv.ParseFloat(text, bits64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return nil
	}

	return f
}

func boolean(text string) any {
	switch strings.ToLower(text) {
	case "true", "1":
		return true
	case "false", "0":
		return false
	default:
		return nil
	}
}

// dateTime reads the ISO 8601 forms. A time without a zone is UTC.
func dateTime(text string) any {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999", time.DateTime, "2006-01-02T15:04", time.DateOnly} {
		if at, err := time.Parse(layout, text); err == nil {
			return at.UTC().Format(time.RFC3339Nano)
		}
	}

	return nil
}

// textValue reads the types the endpoint sends as text.
func textValue(t driver.ColumnType, text string) any {
	valid := false

	switch t { //nolint:exhaustive // strings are always valid here, the others parsed before
	case driver.TypeGUID:
		valid = guid.MatchString(text)
		text = strings.ToLower(text)
	case driver.TypeDecimal:
		valid = decimal.MatchString(text)
	case driver.TypeTimespan:
		valid = timespan.MatchString(text)
	case driver.TypeDynamic:
		valid = json.Valid([]byte(text))
	}

	if !valid {
		return nil
	}

	return text
}
