package bigquery_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	provbq "github.com/stackshy/cloudemu/v2/providers/gcp/bigquery"
	srvbq "github.com/stackshy/cloudemu/v2/server/gcp/bigquery"
)

func newServer(t *testing.T) *httptest.Server {
	t.Helper()

	h := srvbq.New(provbq.New(config.NewOptions()))
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)

	return ts
}

// do issues a request and decodes the JSON response into a generic map.
func do(t *testing.T, ts *httptest.Server, method, path, body string) (int, map[string]any) {
	t.Helper()

	var rdr io.Reader
	if body != "" {
		rdr = bytes.NewReader([]byte(body))
	}

	req, err := http.NewRequest(method, ts.URL+path, rdr)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)
	out := map[string]any{}

	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("decode %s %s (status %d): %v\nbody: %s", method, path, resp.StatusCode, err, raw)
		}
	}

	return resp.StatusCode, out
}

const wireProject = "proj-1"

func datasetsPath() string { return "/bigquery/v2/projects/" + wireProject + "/datasets" }

// TestDatasetWireShape asserts the dataset id colon format, default location,
// kind, and epoch-millis-STRING timestamps.
func TestDatasetWireShape(t *testing.T) {
	ts := newServer(t)

	status, ds := do(t, ts, http.MethodPost, datasetsPath(), `{
		"datasetReference": {"datasetId": "ds1"},
		"friendlyName": "Friendly",
		"labels": {"env": "test"}
	}`)
	if status != http.StatusOK {
		t.Fatalf("insert status = %d (%v)", status, ds)
	}

	if got := ds["id"]; got != wireProject+":ds1" {
		t.Fatalf("dataset id = %v, want %s:ds1 (colon)", got, wireProject)
	}

	if ds["kind"] != "bigquery#dataset" {
		t.Fatalf("kind = %v", ds["kind"])
	}

	if ds["location"] != "US" {
		t.Fatalf("location = %v, want US", ds["location"])
	}

	assertEpochMillisString(t, "creationTime", ds["creationTime"])
	assertEpochMillisString(t, "lastModifiedTime", ds["lastModifiedTime"])

	// GET round-trips the same id + labels.
	_, got := do(t, ts, http.MethodGet, datasetsPath()+"/ds1", "")
	if got["id"] != wireProject+":ds1" {
		t.Fatalf("get id = %v", got["id"])
	}

	labels, _ := got["labels"].(map[string]any)
	if labels["env"] != "test" {
		t.Fatalf("labels did not round-trip: %v", got["labels"])
	}
}

// TestTableSchemaWireShape asserts the table id colon+dot format, the mode
// NULLABLE echo on a field sent without a mode, the nested RECORD round-trip,
// and the quoted-int64 numRows/numBytes.
func TestTableSchemaWireShape(t *testing.T) {
	ts := newServer(t)

	if status, ds := do(t, ts, http.MethodPost, datasetsPath(),
		`{"datasetReference":{"datasetId":"ds1"}}`); status != http.StatusOK {
		t.Fatalf("insert dataset status = %d (%v)", status, ds)
	}

	tablesPath := datasetsPath() + "/ds1/tables"
	status, _ := do(t, ts, http.MethodPost, tablesPath, `{
		"tableReference": {"tableId": "t1"},
		"schema": {"fields": [
			{"name": "id", "type": "INTEGER", "mode": "REQUIRED"},
			{"name": "name", "type": "STRING"},
			{"name": "addr", "type": "RECORD", "fields": [
				{"name": "city", "type": "STRING"},
				{"name": "zip", "type": "STRING", "mode": "REQUIRED"}
			]}
		]}
	}`)
	if status != http.StatusOK {
		t.Fatalf("insert table status = %d", status)
	}

	_, tbl := do(t, ts, http.MethodGet, tablesPath+"/t1", "")

	if tbl["id"] != wireProject+":ds1.t1" {
		t.Fatalf("table id = %v, want %s:ds1.t1 (colon+dot)", tbl["id"], wireProject)
	}

	if tbl["type"] != "TABLE" {
		t.Fatalf("type = %v", tbl["type"])
	}

	assertQuotedInt(t, "numRows", tbl["numRows"])
	assertQuotedInt(t, "numBytes", tbl["numBytes"])
	assertEpochMillisString(t, "creationTime", tbl["creationTime"])

	fields := schemaFields(t, tbl)
	if len(fields) != 3 {
		t.Fatalf("schema fields = %d", len(fields))
	}

	// Field sent without a mode must echo NULLABLE.
	name := fields[1].(map[string]any)
	if name["name"] != "name" || name["mode"] != "NULLABLE" {
		t.Fatalf("mode NULLABLE not echoed for default field: %v", name)
	}

	// Nested RECORD round-trips with its children and their modes.
	rec := fields[2].(map[string]any)
	nested, _ := rec["fields"].([]any)
	if len(nested) != 2 {
		t.Fatalf("nested RECORD fields = %v", rec["fields"])
	}

	zip := nested[1].(map[string]any)
	if zip["name"] != "zip" || zip["mode"] != "REQUIRED" {
		t.Fatalf("nested REQUIRED field not preserved: %v", zip)
	}

	city := nested[0].(map[string]any)
	if city["mode"] != "NULLABLE" {
		t.Fatalf("nested default field mode not echoed NULLABLE: %v", city)
	}
}

func TestNotFoundEnvelope(t *testing.T) {
	ts := newServer(t)

	status, body := do(t, ts, http.MethodGet, datasetsPath()+"/missing", "")
	if status != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", status)
	}

	errObj, ok := body["error"].(map[string]any)
	if !ok {
		t.Fatalf("no error envelope: %v", body)
	}

	if errObj["status"] != "NOT_FOUND" {
		t.Fatalf("error.status = %v, want NOT_FOUND", errObj["status"])
	}

	// No cerrors code prefix should leak into the message.
	if msg, _ := errObj["message"].(string); bytes.Contains([]byte(msg), []byte("NotFound:")) {
		t.Fatalf("cerrors prefix leaked into message: %q", msg)
	}
}

func TestDuplicateDatasetConflict(t *testing.T) {
	ts := newServer(t)

	body := `{"datasetReference":{"datasetId":"dup"}}`
	if status, _ := do(t, ts, http.MethodPost, datasetsPath(), body); status != http.StatusOK {
		t.Fatalf("first insert status = %d", status)
	}

	status, resp := do(t, ts, http.MethodPost, datasetsPath(), body)
	if status != http.StatusConflict {
		t.Fatalf("duplicate status = %d, want 409 (%v)", status, resp)
	}
}

// TestTableSchemaChangeWireShape checks the schema changes BigQuery refuses
// through tables.patch / tables.update over HTTP: each refused change answers
// 400 with reason "invalid" and leaves the stored schema untouched, while
// adding a NULLABLE column and relaxing REQUIRED to NULLABLE go through.
func TestTableSchemaChangeWireShape(t *testing.T) {
	ts := newServer(t)

	if status, ds := do(t, ts, http.MethodPost, datasetsPath(),
		`{"datasetReference":{"datasetId":"ds1"}}`); status != http.StatusOK {
		t.Fatalf("insert dataset status = %d (%v)", status, ds)
	}

	tablesPath := datasetsPath() + "/ds1/tables"
	status, _ := do(t, ts, http.MethodPost, tablesPath, `{
		"tableReference": {"tableId": "orders"},
		"schema": {"fields": [
			{"name": "id", "type": "STRING", "mode": "REQUIRED"},
			{"name": "total", "type": "NUMERIC"}
		]}
	}`)
	if status != http.StatusOK {
		t.Fatalf("insert table status = %d", status)
	}

	refused := map[string]string{
		"add REQUIRED column": `{"schema": {"fields": [
			{"name": "id", "type": "STRING", "mode": "REQUIRED"},
			{"name": "total", "type": "NUMERIC"},
			{"name": "must", "type": "STRING", "mode": "REQUIRED"}
		]}}`,
		"change column type": `{"schema": {"fields": [
			{"name": "id", "type": "INT64", "mode": "REQUIRED"},
			{"name": "total", "type": "NUMERIC"}
		]}}`,
		"tighten NULLABLE to REQUIRED": `{"schema": {"fields": [
			{"name": "id", "type": "STRING", "mode": "REQUIRED"},
			{"name": "total", "type": "NUMERIC", "mode": "REQUIRED"}
		]}}`,
		"drop a column": `{"schema": {"fields": [
			{"name": "id", "type": "STRING", "mode": "REQUIRED"}
		]}}`,
		"unknown type on a new column": `{"schema": {"fields": [
			{"name": "id", "type": "STRING", "mode": "REQUIRED"},
			{"name": "total", "type": "NUMERIC"},
			{"name": "x", "type": "NOPE"}
		]}}`,
	}

	for name, body := range refused {
		for _, method := range []string{http.MethodPatch, http.MethodPut} {
			status, resp := do(t, ts, method, tablesPath+"/orders", body)
			if status != http.StatusBadRequest {
				t.Errorf("%s %s: status = %d, want 400 (%v)", method, name, status, resp)
				continue
			}

			if reason := errorReason(t, resp); reason != "invalid" {
				t.Errorf("%s %s: error reason = %q, want invalid", method, name, reason)
			}
		}
	}

	// A refused change leaves the stored schema untouched.
	_, tbl := do(t, ts, http.MethodGet, tablesPath+"/orders", "")
	if fields := schemaFields(t, tbl); len(fields) != 2 {
		t.Fatalf("schema changed by a refused patch: %v", fields)
	}

	// Adding a NULLABLE column goes through.
	status, resp := do(t, ts, http.MethodPatch, tablesPath+"/orders", `{"schema": {"fields": [
		{"name": "id", "type": "STRING", "mode": "REQUIRED"},
		{"name": "total", "type": "NUMERIC"},
		{"name": "note", "type": "STRING"}
	]}}`)
	if status != http.StatusOK {
		t.Fatalf("add NULLABLE column status = %d (%v)", status, resp)
	}

	// Relaxing REQUIRED to NULLABLE goes through.
	status, resp = do(t, ts, http.MethodPatch, tablesPath+"/orders", `{"schema": {"fields": [
		{"name": "id", "type": "STRING", "mode": "NULLABLE"},
		{"name": "total", "type": "NUMERIC"},
		{"name": "note", "type": "STRING"}
	]}}`)
	if status != http.StatusOK {
		t.Fatalf("relax REQUIRED status = %d (%v)", status, resp)
	}

	_, tbl = do(t, ts, http.MethodGet, tablesPath+"/orders", "")

	fields := schemaFields(t, tbl)
	if len(fields) != 3 {
		t.Fatalf("schema fields = %d, want 3", len(fields))
	}

	if id := fields[0].(map[string]any); id["mode"] != "NULLABLE" {
		t.Fatalf("id mode = %v, want NULLABLE after relaxing", id["mode"])
	}
}

// errorReason returns error.errors[0].reason from an error envelope.
func errorReason(t *testing.T, body map[string]any) string {
	t.Helper()

	errObj, ok := body["error"].(map[string]any)
	if !ok {
		t.Fatalf("no error envelope: %v", body)
	}

	errs, ok := errObj["errors"].([]any)
	if !ok || len(errs) == 0 {
		t.Fatalf("no error.errors in envelope: %v", body)
	}

	first, ok := errs[0].(map[string]any)
	if !ok {
		t.Fatalf("error.errors[0] is not an object: %v", errs[0])
	}

	reason, _ := first["reason"].(string)

	return reason
}

func schemaFields(t *testing.T, tbl map[string]any) []any {
	t.Helper()

	schema, ok := tbl["schema"].(map[string]any)
	if !ok {
		t.Fatalf("no schema in table: %v", tbl)
	}

	fields, ok := schema["fields"].([]any)
	if !ok {
		t.Fatalf("no schema.fields: %v", schema)
	}

	return fields
}

func assertEpochMillisString(t *testing.T, field string, v any) {
	t.Helper()

	s, ok := v.(string)
	if !ok {
		t.Fatalf("%s = %v (%T), want epoch-millis STRING not number", field, v, v)
	}

	if _, err := strconv.ParseInt(s, 10, 64); err != nil {
		t.Fatalf("%s = %q is not a decimal epoch-millis string: %v", field, s, err)
	}
}

func assertQuotedInt(t *testing.T, field string, v any) {
	t.Helper()

	s, ok := v.(string)
	if !ok {
		t.Fatalf("%s = %v (%T), want quoted int64 STRING", field, v, v)
	}

	if _, err := strconv.ParseInt(s, 10, 64); err != nil {
		t.Fatalf("%s = %q is not a decimal int string", field, s)
	}
}

func TestWireTableSchemaValidation(t *testing.T) {
	ts := newServer(t)
	tables := datasetsPath() + "/ds1/tables"
	table := tables + "/t1"

	if code, _ := do(t, ts, http.MethodPost, datasetsPath(), `{"datasetReference":{"projectId":"`+wireProject+`","datasetId":"ds1"}}`); code != http.StatusOK {
		t.Fatalf("create dataset: %d", code)
	}

	base := `{"name":"id","type":"STRING","mode":"REQUIRED"},{"name":"name","type":"STRING","mode":"NULLABLE"}`
	body := func(fields string) string {
		return `{"tableReference":{"projectId":"` + wireProject + `","datasetId":"ds1","tableId":"t1"},"schema":{"fields":[` + fields + `]}}`
	}

	if code, _ := do(t, ts, http.MethodPost, tables, body(base)); code != http.StatusOK {
		t.Fatalf("create table: %d", code)
	}

	cases := []struct {
		name   string
		method string
		path   string
		fields string
		want   int
	}{
		{"add required via patch", http.MethodPatch, table, base + `,{"name":"extra","type":"STRING","mode":"REQUIRED"}`, http.StatusBadRequest},
		{"add required via update", http.MethodPut, table, base + `,{"name":"extra","type":"STRING","mode":"REQUIRED"}`, http.StatusBadRequest},
		{"change type via patch", http.MethodPatch, table, `{"name":"id","type":"INT64","mode":"REQUIRED"},{"name":"name","type":"STRING","mode":"NULLABLE"}`, http.StatusBadRequest},
		{"unknown type via patch", http.MethodPatch, table, base + `,{"name":"extra","type":"FROBNICATE","mode":"NULLABLE"}`, http.StatusBadRequest},
		{"unknown type via update", http.MethodPut, table, base + `,{"name":"extra","type":"FROBNICATE","mode":"NULLABLE"}`, http.StatusBadRequest},
		{"add nullable", http.MethodPatch, table, base + `,{"name":"extra","type":"STRING","mode":"NULLABLE"}`, http.StatusOK},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, out := do(t, ts, tc.method, tc.path, body(tc.fields))
			if code != tc.want {
				t.Fatalf("status = %d, want %d: %v", code, tc.want, out)
			}

			if tc.want == http.StatusBadRequest {
				errObj, _ := out["error"].(map[string]any)
				errors, _ := errObj["errors"].([]any)
				if len(errors) == 0 {
					t.Fatalf("no error detail: %v", out)
				}

				first, _ := errors[0].(map[string]any)
				if first["reason"] != "invalid" {
					t.Fatalf("reason = %v, want invalid", first["reason"])
				}
			}
		})
	}

	// Relaxing REQUIRED to NULLABLE still works, on the schema the
	// add-nullable case left behind.
	relaxed := `{"name":"id","type":"STRING","mode":"NULLABLE"},{"name":"name","type":"STRING","mode":"NULLABLE"},{"name":"extra","type":"STRING","mode":"NULLABLE"}`
	if code, out := do(t, ts, http.MethodPatch, table, body(relaxed)); code != http.StatusOK {
		t.Fatalf("relax required: %d %v", code, out)
	}

	// Unknown field type on create is refused too.
	bad := `{"tableReference":{"projectId":"` + wireProject + `","datasetId":"ds1","tableId":"bad"},"schema":{"fields":[{"name":"x","type":"FROBNICATE","mode":"NULLABLE"}]}}`
	if code, out := do(t, ts, http.MethodPost, tables, bad); code != http.StatusBadRequest {
		t.Fatalf("create unknown type: %d %v", code, out)
	}
}
func TestWireTableSchemaValidationMissingAndMode(t *testing.T) {
	ts := newServer(t)
	if code, _ := do(t, ts, http.MethodPost, datasetsPath(), `{"datasetReference":{"projectId":"`+wireProject+`","datasetId":"ds1"}}`); code != http.StatusOK {
		t.Fatalf("create dataset: %d", code)
	}

	tables := datasetsPath() + "/ds1/tables"
	table := tables + "/t1"
	base := `{"name":"id","type":"STRING","mode":"REQUIRED"},{"name":"name","type":"STRING","mode":"NULLABLE"}`
	body := func(fields string) string {
		return `{"tableReference":{"projectId":"` + wireProject + `","datasetId":"ds1","tableId":"t1"},"schema":{"fields":[` + fields + `]}}`
	}
	if code, _ := do(t, ts, http.MethodPost, tables, body(base)); code != http.StatusOK {
		t.Fatalf("create table: %d", code)
	}

	cases := []struct {
		name   string
		method string
		fields string
	}{
		{"missing column via patch", http.MethodPatch, `{"name":"id","type":"STRING","mode":"REQUIRED"}`},
		{"missing column via update", http.MethodPut, `{"name":"id","type":"STRING","mode":"REQUIRED"}`},
		{"nullable to required via patch", http.MethodPatch, `{"name":"id","type":"STRING","mode":"REQUIRED"},{"name":"name","type":"STRING","mode":"REQUIRED"}`},
		{"nullable to required via update", http.MethodPut, `{"name":"id","type":"STRING","mode":"REQUIRED"},{"name":"name","type":"STRING","mode":"REQUIRED"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, out := do(t, ts, tc.method, table, body(tc.fields))
			if code != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d: %v", code, http.StatusBadRequest, out)
			}

			errObj, _ := out["error"].(map[string]any)
			errors, _ := errObj["errors"].([]any)
			if len(errors) == 0 {
				t.Fatalf("no error detail: %v", out)
			}

			first, _ := errors[0].(map[string]any)
			if first["reason"] != "invalid" {
				t.Fatalf("reason = %v, want invalid", first["reason"])
			}
		})
	}
}
