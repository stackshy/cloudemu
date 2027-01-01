package kusto

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/providers/azure/kusto/kql"
	"github.com/stackshy/cloudemu/v2/services/kusto/driver"
)

// The columns of the management command answers.
const (
	columnTable     = "TableName"
	columnDatabase  = "DatabaseName"
	columnSchema    = "Schema"
	columnFolder    = "Folder"
	columnDocString = "DocString"
)

// RunControlCommand runs a control command on db. A command begins with a
// dot; the rest is matched longest keyword first, so .show tables is not
// taken for .show table.
func (m *Mock) RunControlCommand(_ context.Context, db driver.QueryDatabase, command string) ([]driver.Table, error) {
	command = strings.TrimSpace(command)

	body, ok := strings.CutPrefix(command, ".")
	if !ok {
		return nil, cerrors.New(cerrors.InvalidArgument, "a control command (csl) must begin with '.'")
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	if err := m.requireDatabase(db); err != nil {
		return nil, err
	}

	body = strings.TrimSpace(body)
	lower := strings.ToLower(body)

	switch {
	case hasCmd(lower, "create-merge table"):
		return m.createTableCmd(db, body[len("create-merge table"):], true)
	case hasCmd(lower, "create table"):
		return m.createTableCmd(db, body[len("create table"):], false)
	case hasCmd(lower, "ingest inline into table"):
		return m.ingestInlineCmd(db, body[len("ingest inline into table"):])
	case hasCmd(lower, "drop table"):
		return m.dropTableCmd(db, body[len("drop table"):])
	case hasCmd(lower, "show tables"):
		return m.showTablesCmd(db), nil
	case hasCmd(lower, "show table"):
		return m.showTableSchemaCmd(db, body[len("show table"):])
	case hasCmd(lower, "show database"):
		return m.showDatabaseSchemaCmd(db, body[len("show database"):])
	default:
		return nil, cerrors.Newf(cerrors.InvalidArgument, "unsupported control command: %s", command)
	}
}

// hasCmd reports whether lower is exactly kw or begins with "kw ", so
// "show table" matches "show table Events schema" but not "show tables".
func hasCmd(lower, kw string) bool {
	return lower == kw || strings.HasPrefix(lower, kw+" ") || strings.HasPrefix(lower, kw+"(")
}

// createTableCmd registers a table from the "T (col:type, ...)" tail of a
// .create table / .create-merge table command and echoes the created schema.
func (m *Mock) createTableCmd(db driver.QueryDatabase, tail string, merge bool) ([]driver.Table, error) {
	tail = strings.TrimSpace(tail)

	open := strings.IndexByte(tail, '(')
	if open < 0 {
		return nil, cerrors.New(cerrors.InvalidArgument, "create table: expected a (column:type, ...) list")
	}

	name := unquoteName(strings.TrimSpace(tail[:open]))
	if name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "create table: missing table name")
	}

	cols, err := kql.ParseColumnList(tail[open:])
	if err != nil {
		return nil, err
	}

	t, err := m.createTable(db, name, cols, merge)
	if err != nil {
		return nil, err
	}

	rows := [][]any{{t.Name, kql.CSLSchema(t.Columns), db.Name}}

	return resultTable([]driver.Column{
		{Name: columnTable, Type: driver.TypeString},
		{Name: columnSchema, Type: driver.TypeString},
		{Name: columnDatabase, Type: driver.TypeString},
	}, rows), nil
}

// ingestInlineCmd appends rows to a table from the
// "T [with (format='csv')] <| data" tail of an .ingest inline command, and
// answers with the extent it made. Only CSV is read, and format is the only
// property taken: ignoring another one could store the wrong rows.
func (m *Mock) ingestInlineCmd(db driver.QueryDatabase, tail string) ([]driver.Table, error) {
	head, data, ok := strings.Cut(tail, "<|")
	if !ok {
		return nil, cerrors.New(cerrors.InvalidArgument, "ingest inline: expected <| before the data")
	}

	name, properties := splitIngestHead(head)
	if name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "ingest inline: missing table name")
	}

	if err := checkIngestProperties(properties); err != nil {
		return nil, err
	}

	records, err := csv.NewReader(strings.NewReader(data)).ReadAll()
	if err != nil {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "ingest inline: %v", err)
	}

	if err := m.appendRows(db, name, records); err != nil {
		return nil, err
	}

	return resultTable([]driver.Column{
		{Name: "ExtentId", Type: driver.TypeGUID},
		{Name: "ItemLoaded", Type: driver.TypeString},
		{Name: "Duration", Type: driver.TypeTimespan},
		{Name: "HasErrors", Type: driver.TypeBool},
		{Name: "OperationId", Type: driver.TypeGUID},
	}, [][]any{{idgen.UUID(), "inproc:" + idgen.UUID(), "00:00:00", false, idgen.UUID()}}), nil
}

// splitIngestHead splits "T with (properties)" into the table name and the
// properties.
func splitIngestHead(head string) (name, properties string) {
	head = strings.TrimSpace(head)

	if i := strings.IndexByte(head, '('); i >= 0 {
		before := strings.TrimSpace(head[:i])
		if j := len(before) - len("with"); j > 0 && strings.EqualFold(before[j:], "with") {
			return unquoteName(before[:j]), strings.TrimSuffix(head[i+1:], ")")
		}
	}

	return unquoteName(head), ""
}

func checkIngestProperties(properties string) error {
	if strings.TrimSpace(properties) == "" {
		return nil
	}

	for p := range strings.SplitSeq(properties, ",") {
		key, value, _ := strings.Cut(p, "=")
		if !strings.EqualFold(strings.TrimSpace(key), "format") || !strings.EqualFold(unquoteName(value), "csv") {
			return cerrors.Newf(cerrors.InvalidArgument, "ingest inline: unsupported property %s", strings.TrimSpace(p))
		}
	}

	return nil
}

// appendRows adds records to a table. Kusto reads a value that does not fit
// its column, and a column a record leaves out, as null.
func (m *Mock) appendRows(db driver.QueryDatabase, name string, records [][]string) error {
	found := m.tables.Update(tableKey(db, name), func(t tableData) tableData {
		for _, record := range records {
			row := make([]string, len(t.Columns))

			for i, c := range t.Columns {
				if i < len(record) && kql.Value(c.Type, record[i]) != nil {
					row[i] = record[i]
				}
			}

			t.Rows = append(t.Rows, row)
		}

		return t
	})
	if !found {
		return tableNotFound(name)
	}

	return nil
}

// dropTableCmd removes a table named in the tail of ".drop table T [ifexists]"
// and acks with the dropped name.
func (m *Mock) dropTableCmd(db driver.QueryDatabase, tail string) ([]driver.Table, error) {
	fields := strings.Fields(tail)
	if len(fields) == 0 {
		return nil, cerrors.New(cerrors.InvalidArgument, "drop table: missing table name")
	}

	name := unquoteName(fields[0])
	ifExists := false

	for _, f := range fields[1:] {
		if strings.EqualFold(f, "ifexists") {
			ifExists = true
		}
	}

	if err := m.dropTable(db, name, ifExists); err != nil {
		return nil, err
	}

	return resultTable(
		[]driver.Column{{Name: columnTable, Type: driver.TypeString}},
		[][]any{{name}},
	), nil
}

// showTablesCmd lists every table in the database.
func (m *Mock) showTablesCmd(db driver.QueryDatabase) []driver.Table {
	tables := m.listTables(db)
	rows := make([][]any, 0, len(tables))

	for _, t := range tables {
		rows = append(rows, []any{t.Name, db.Name, "", ""})
	}

	return resultTable([]driver.Column{
		{Name: columnTable, Type: driver.TypeString},
		{Name: columnDatabase, Type: driver.TypeString},
		{Name: columnFolder, Type: driver.TypeString},
		{Name: columnDocString, Type: driver.TypeString},
	}, rows)
}

// showTableSchemaCmd returns one table's schema for ".show table T schema" (a
// JSON schema) or ".show table T cslschema" (the CSL schema string).
func (m *Mock) showTableSchemaCmd(db driver.QueryDatabase, tail string) ([]driver.Table, error) {
	fields := strings.Fields(tail)
	if len(fields) == 0 {
		return nil, cerrors.New(cerrors.InvalidArgument, "show table: missing table name")
	}

	name := unquoteName(fields[0])

	t, err := m.table(db, name)
	if err != nil {
		return nil, err
	}

	cslMode := len(fields) >= 2 && strings.EqualFold(fields[1], "cslschema")

	schema := jsonTableSchema(t)
	if cslMode {
		schema = kql.CSLSchema(t.Columns)
	}

	return resultTable([]driver.Column{
		{Name: columnTable, Type: driver.TypeString},
		{Name: columnSchema, Type: driver.TypeString},
		{Name: columnDatabase, Type: driver.TypeString},
		{Name: columnFolder, Type: driver.TypeString},
		{Name: columnDocString, Type: driver.TypeString},
	}, [][]any{{t.Name, schema, db.Name, "", ""}}), nil
}

// showDatabaseSchemaCmd returns the whole-database schema, tabular by default or
// as a single JSON string when the command ends with "as json".
func (m *Mock) showDatabaseSchemaCmd(db driver.QueryDatabase, tail string) ([]driver.Table, error) {
	if strings.HasSuffix(strings.ToLower(strings.TrimSpace(tail)), "as json") {
		return m.databaseSchemaJSON(db), nil
	}

	return m.databaseSchemaTabular(db), nil
}

func (m *Mock) databaseSchemaTabular(db driver.QueryDatabase) []driver.Table {
	rows := make([][]any, 0)

	for _, t := range m.listTables(db) {
		for _, c := range t.Columns {
			rows = append(rows, []any{db.Name, t.Name, c.Name, string(c.Type)})
		}
	}

	return resultTable([]driver.Column{
		{Name: columnDatabase, Type: driver.TypeString},
		{Name: columnTable, Type: driver.TypeString},
		{Name: "ColumnName", Type: driver.TypeString},
		{Name: "ColumnType", Type: driver.TypeString},
	}, rows)
}

func (m *Mock) databaseSchemaJSON(db driver.QueryDatabase) []driver.Table {
	schema := dbSchema{Name: db.Name, Tables: map[string]tableSchema{}}
	for _, t := range m.listTables(db) {
		schema.Tables[t.Name] = buildTableSchema(t)
	}

	blob, _ := json.Marshal(schema)

	return resultTable(
		[]driver.Column{{Name: "DatabaseSchema", Type: driver.TypeString}},
		[][]any{{string(blob)}},
	)
}

// dbSchema / tableSchema / schemaColumn mirror the shape Kusto emits for a JSON
// database or table schema.
type dbSchema struct {
	Name   string                 `json:"Name"`
	Tables map[string]tableSchema `json:"Tables"`
}

type tableSchema struct {
	Name           string         `json:"Name"`
	OrderedColumns []schemaColumn `json:"OrderedColumns"`
}

type schemaColumn struct {
	Name    string `json:"Name"`
	Type    string `json:"Type"`
	CslType string `json:"CslType"`
}

func buildTableSchema(t tableData) tableSchema {
	cols := make([]schemaColumn, len(t.Columns))
	for i, c := range t.Columns {
		cols[i] = schemaColumn{Name: c.Name, Type: "System." + c.Type.DataType(), CslType: string(c.Type)}
	}

	return tableSchema{Name: t.Name, OrderedColumns: cols}
}

func jsonTableSchema(t tableData) string {
	blob, _ := json.Marshal(buildTableSchema(t))

	return string(blob)
}

// resultTable wraps a single result table (the only shape a control command
// returns) as a one-element slice.
func resultTable(cols []driver.Column, rows [][]any) []driver.Table {
	return []driver.Table{{Columns: cols, Rows: rows}}
}

// unquoteName strips the brackets, quotes and backticks Kusto tolerates around
// an entity name (e.g. ['My Table'], "T", `T`).
func unquoteName(name string) string {
	name = strings.TrimSpace(name)
	name = strings.TrimPrefix(name, "[")
	name = strings.TrimSuffix(name, "]")
	name = strings.Trim(name, "'\"`")

	return strings.TrimSpace(name)
}
