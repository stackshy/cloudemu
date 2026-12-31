package kusto

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/stackshy/cloudemu/v2/services/kusto/driver"
)

// dataContentType is the JSON content type every Kusto data-plane response uses.
const dataContentType = "application/json; charset=utf-8"

// v1Response is the single-object body the v1 REST surface returns:
// {"Tables":[{TableName, Columns, Rows}]}. Kusto .mgmt control commands always
// answer in this shape. Each column carries both the .NET-style DataType and the
// Kusto ColumnType, which the azure-kusto-go v1 decoder accepts.
type v1Response struct {
	Tables []v1Table `json:"Tables"`
}

type v1Table struct {
	TableName string     `json:"TableName"`
	Columns   []v1Column `json:"Columns"`
	Rows      [][]any    `json:"Rows"`
}

type v1Column struct {
	ColumnName string `json:"ColumnName"`
	DataType   string `json:"DataType"`
	ColumnType string `json:"ColumnType"`
}

// encodeV1 renders result tables into the v1 {Tables:[...]} envelope. A Kusto v1
// table name defaults to Table_<ordinal> when the result carries none.
func encodeV1(tables []driver.Table) v1Response {
	out := v1Response{Tables: make([]v1Table, 0, len(tables))}

	for i, t := range tables {
		name := t.Name
		if name == "" {
			name = "Table_" + strconv.Itoa(i)
		}

		out.Tables = append(out.Tables, v1Table{
			TableName: name,
			Columns:   encodeColumns(t.Columns),
			Rows:      normalizeRows(t.Rows),
		})
	}

	return out
}

func encodeColumns(cols []driver.Column) []v1Column {
	out := make([]v1Column, len(cols))
	for i, c := range cols {
		out[i] = v1Column{ColumnName: c.Name, DataType: c.Type.DataType(), ColumnType: string(c.Type)}
	}

	return out
}

// normalizeRows guarantees a non-nil, JSON-array-shaped Rows value so an empty
// result encodes as "Rows":[] rather than "Rows":null.
func normalizeRows(rows [][]any) [][]any {
	if rows == nil {
		return [][]any{}
	}

	return rows
}

// writeV1 writes result tables as a v1 response with a 200 status.
func writeV1(w http.ResponseWriter, tables []driver.Table) {
	writeJSON(w, http.StatusOK, encodeV1(tables))
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", dataContentType)
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v) //nolint:errcheck // best-effort response
}

// oneAPIErrorResponse is the OneApiErrors error envelope the Kusto data plane
// returns on an HTTP error status; the azure-kusto-go client surfaces its
// message to the caller.
type oneAPIErrorResponse struct {
	Error oneAPIError `json:"error"`
}

type oneAPIError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeDataError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, oneAPIErrorResponse{Error: oneAPIError{Code: code, Message: message}})
}

// primaryResult is the kind and the name of the table that holds the rows of
// a query.
const primaryResult = "PrimaryResult"

// v2Header is the first frame of a v2 response.
type v2Header struct {
	FrameType     string `json:"FrameType"`
	IsProgressive bool   `json:"IsProgressive"`
	Version       string `json:"Version"`
}

type v2Table struct {
	FrameType string     `json:"FrameType"`
	TableID   int        `json:"TableId"`
	TableKind string     `json:"TableKind"`
	TableName string     `json:"TableName"`
	Columns   []v2Column `json:"Columns"`
	Rows      [][]any    `json:"Rows"`
}

type v2Column struct {
	ColumnName string `json:"ColumnName"`
	ColumnType string `json:"ColumnType"`
}

// v2Completion is the last frame of a v2 response.
type v2Completion struct {
	FrameType string `json:"FrameType"`
	HasErrors bool   `json:"HasErrors"`
	Cancelled bool   `json:"Cancelled"` //nolint:misspell // the name on the wire
}

// writeV2 writes a query result as the frames of a non-progressive v2
// response.
func writeV2(w http.ResponseWriter, t *driver.Table) {
	columns := make([]v2Column, len(t.Columns))
	for i, c := range t.Columns {
		columns[i] = v2Column{ColumnName: c.Name, ColumnType: string(c.Type)}
	}

	writeJSON(w, http.StatusOK, []any{
		v2Header{FrameType: "DataSetHeader", Version: "v2.0"},
		v2Table{
			FrameType: "DataTable", TableKind: primaryResult, TableName: primaryResult,
			Columns: columns, Rows: normalizeRows(t.Rows),
		},
		v2Completion{FrameType: "DataSetCompletion"},
	})
}
