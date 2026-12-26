// Package kql parses the parts of the Kusto Query Language the emulator reads:
// column types and table schemas.
package kql

import (
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/kusto/driver"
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
