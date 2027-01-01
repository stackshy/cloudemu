package bigquery_test

import (
	"cmp"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/server/authctx"
	srvbq "github.com/stackshy/cloudemu/v2/server/gcp/bigquery"
)

// mustDo issues a request that must answer 200 and returns the decoded body.
func mustDo(t *testing.T, ts *httptest.Server, method, path, body string) map[string]any {
	t.Helper()

	status, out := do(t, ts, method, path, body)
	if status != http.StatusOK {
		t.Fatalf("%s %s = %d, want 200 (%v)", method, path, status, out)
	}

	return out
}

// wantError issues a request that must fail with status, reason and canonical
// code, and returns the error message.
func wantError(t *testing.T, ts *httptest.Server, method, path, body string, status int, reason, code string) string {
	t.Helper()

	got, out := do(t, ts, method, path, body)
	if got != status {
		t.Fatalf("%s %s %s = %d, want %d (%v)", method, path, body, got, status, out)
	}

	envelope, _ := out["error"].(map[string]any)
	details, _ := envelope["errors"].([]any)

	if len(details) != 1 {
		t.Fatalf("errors[] = %v, want one entry", envelope["errors"])
	}

	detail, _ := details[0].(map[string]any)
	if detail["reason"] != reason || envelope["status"] != code {
		t.Fatalf("reason = %v, status = %v, want %s, %s", detail["reason"], envelope["status"], reason, code)
	}

	msg, _ := envelope["message"].(string)

	return msg
}

func wantLabels(t *testing.T, res map[string]any, want map[string]any) {
	t.Helper()

	got, _ := res["labels"].(map[string]any)
	if len(got) == 0 && len(want) == 0 {
		return
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("labels = %v, want %v", got, want)
	}
}

// TestLabelNullRemovesLabel covers the documented way to delete labels: a null
// value removes one key, a null labels object removes them all.
func TestLabelNullRemovesLabel(t *testing.T) {
	ts := newServer(t)
	labels := `"labels":{"env":"dev","team":"core"}`

	mustDo(t, ts, http.MethodPost, datasetsPath(), `{"datasetReference":{"datasetId":"ds1"},`+labels+`}`)
	mustDo(t, ts, http.MethodPost, datasetsPath()+"/ds1/tables", `{"tableReference":{"tableId":"t1"},`+labels+`}`)

	for _, path := range []string{datasetsPath() + "/ds1", datasetsPath() + "/ds1/tables/t1"} {
		res := mustDo(t, ts, http.MethodPatch, path, `{"labels":{"env":null,"added":"yes","absent":null}}`)
		wantLabels(t, res, map[string]any{"team": "core", "added": "yes"})

		// An empty object and an omitted one change nothing.
		mustDo(t, ts, http.MethodPatch, path, `{"labels":{}}`)
		res = mustDo(t, ts, http.MethodPatch, path, `{"description":"d"}`)
		wantLabels(t, res, map[string]any{"team": "core", "added": "yes"})

		mustDo(t, ts, http.MethodPatch, path, `{"labels":null}`)
		wantLabels(t, mustDo(t, ts, http.MethodGet, path, ""), nil)

		// PUT replaces the labels, so a null value there is not stored either.
		res = mustDo(t, ts, http.MethodPut, path, `{"labels":{"a":null,"b":""}}`)
		wantLabels(t, res, map[string]any{"b": ""})
	}
}

// TestDeleteNonEmptyDatasetResourceInUse covers the documented resourceInUse
// error: HTTP 400, not 409.
func TestDeleteNonEmptyDatasetResourceInUse(t *testing.T) {
	ts := newServer(t)
	path := datasetsPath() + "/ds1"

	mustDo(t, ts, http.MethodPost, datasetsPath(), `{"datasetReference":{"datasetId":"ds1"}}`)
	mustDo(t, ts, http.MethodPost, path+"/tables", `{"tableReference":{"tableId":"t1"}}`)

	msg := wantError(t, ts, http.MethodDelete, path, "", http.StatusBadRequest, "resourceInUse", "FAILED_PRECONDITION")
	if want := "dataset " + wireProject + ":ds1 is still in use; set deleteContents to delete it with its tables"; msg != want {
		t.Fatalf("message = %q, want %q", msg, want)
	}

	mustDo(t, ts, http.MethodGet, path+"/tables/t1", "")

	if status, out := do(t, ts, http.MethodDelete, path+"?deleteContents=true", ""); status != http.StatusNoContent {
		t.Fatalf("delete with contents = %d (%v)", status, out)
	}
}

// TestDatasetLocationImmutable covers PATCH and PUT of another location.
func TestDatasetLocationImmutable(t *testing.T) {
	ts := newServer(t)
	path := datasetsPath() + "/ds1"

	mustDo(t, ts, http.MethodPost, datasetsPath(), `{"datasetReference":{"datasetId":"ds1"},"location":"US"}`)

	for _, method := range []string{http.MethodPatch, http.MethodPut} {
		msg := wantError(t, ts, method, path, `{"location":"EU","description":"x"}`,
			http.StatusBadRequest, "invalid", "INVALID_ARGUMENT")
		if !strings.Contains(msg, "location") || !strings.Contains(msg, "EU") {
			t.Fatalf("message %q does not name the field and value", msg)
		}

		if ds := mustDo(t, ts, http.MethodGet, path, ""); ds["location"] != "US" || ds["description"] != nil {
			t.Fatalf("%s changed the dataset: %v", method, ds)
		}

		// The same location, in any case, is a valid request.
		if ds := mustDo(t, ts, method, path, `{"location":"us"}`); ds["location"] != "US" {
			t.Fatalf("location = %v, want US", ds["location"])
		}
	}
}

// TestDatasetDefaultAccess covers the access list of a dataset created
// without one.
func TestDatasetDefaultAccess(t *testing.T) {
	ts := newServer(t)

	ds := mustDo(t, ts, http.MethodPost, datasetsPath(), `{"datasetReference":{"datasetId":"ds1"}}`)
	want := []any{
		map[string]any{"role": "WRITER", "specialGroup": "projectWriters"},
		map[string]any{"role": "OWNER", "specialGroup": "projectOwners"},
		map[string]any{"role": "OWNER", "userByEmail": "cloudemu@example.com"},
		map[string]any{"role": "READER", "specialGroup": "projectReaders"},
	}

	if !reflect.DeepEqual(ds["access"], want) {
		t.Fatalf("access = %v, want %v", ds["access"], want)
	}

	// An update that omits access, as Terraform sends, keeps the list.
	ds = mustDo(t, ts, http.MethodPut, datasetsPath()+"/ds1", `{"labels":{"env":"dev"}}`)
	if !reflect.DeepEqual(ds["access"], want) {
		t.Fatalf("access after an update without it = %v, want %v", ds["access"], want)
	}

	ds = mustDo(t, ts, http.MethodPost, datasetsPath(),
		`{"datasetReference":{"datasetId":"ds2"},"access":[{"role":"OWNER","userByEmail":"a@example.com"}]}`)
	if got, _ := ds["access"].([]any); len(got) != 1 {
		t.Fatalf("explicit access = %v, want it unchanged", ds["access"])
	}
}

// TestTableInheritsDefaultExpiration covers the expirationTime a new table
// takes from its dataset's defaultTableExpirationMs.
func TestTableInheritsDefaultExpiration(t *testing.T) {
	ts := newServer(t)
	tables := datasetsPath() + "/ds1/tables"

	mustDo(t, ts, http.MethodPost, datasetsPath(),
		`{"datasetReference":{"datasetId":"ds1"},"defaultTableExpirationMs":"7200000"}`)

	tbl := mustDo(t, ts, http.MethodPost, tables, `{"tableReference":{"tableId":"t1"}}`)
	created, _ := strconv.ParseInt(tbl["creationTime"].(string), 10, 64)

	if want := strconv.FormatInt(created+7200000, 10); tbl["expirationTime"] != want {
		t.Fatalf("expirationTime = %v, want %s", tbl["expirationTime"], want)
	}

	tbl = mustDo(t, ts, http.MethodPost, tables, `{"tableReference":{"tableId":"t2"},"expirationTime":"4102444800000"}`)
	if tbl["expirationTime"] != "4102444800000" {
		t.Fatalf("explicit expirationTime = %v, want it unchanged", tbl["expirationTime"])
	}

	// Clearing the default affects only tables created afterwards.
	mustDo(t, ts, http.MethodPatch, datasetsPath()+"/ds1", `{"defaultTableExpirationMs":"0"}`)

	if tbl = mustDo(t, ts, http.MethodPost, tables, `{"tableReference":{"tableId":"t3"}}`); tbl["expirationTime"] != nil {
		t.Fatalf("expirationTime = %v, want none", tbl["expirationTime"])
	}

	if tbl = mustDo(t, ts, http.MethodGet, tables+"/t1", ""); tbl["expirationTime"] == nil {
		t.Fatal("clearing the default removed the expiration of an existing table")
	}

	// A dataset with both defaults gives partitioned tables only the partition expiration.
	dsBoth := datasetsPath() + "/ds_part"
	mustDo(t, ts, http.MethodPost, datasetsPath(),
		`{"datasetReference":{"datasetId":"ds_part"},"defaultTableExpirationMs":"7200000","defaultPartitionExpirationMs":"86400000"}`)

	pt := mustDo(t, ts, http.MethodPost, dsBoth+"/tables",
		`{"tableReference":{"tableId":"pt"},"timePartitioning":{"type":"DAY"}}`)
	if pt["expirationTime"] != nil {
		t.Fatalf("partitioned table expirationTime = %v, want none", pt["expirationTime"])
	}

	tp, _ := pt["timePartitioning"].(map[string]any)
	if tp["expirationMs"] != "86400000" {
		t.Fatalf("timePartitioning.expirationMs = %v, want 86400000", tp["expirationMs"])
	}

	plain := mustDo(t, ts, http.MethodPost, dsBoth+"/tables", `{"tableReference":{"tableId":"plain"}}`)
	if plain["expirationTime"] == nil {
		t.Fatal("non-partitioned table did not inherit defaultTableExpirationMs")
	}
}

// TestPatchTimePartitioningExpirationOnly covers patching only expirationMs on
// an existing partitioned table, keeping its type and field.
func TestPatchTimePartitioningExpirationOnly(t *testing.T) {
	ts := newServer(t)
	tables := datasetsPath() + "/ds1/tables"

	mustDo(t, ts, http.MethodPost, datasetsPath(), `{"datasetReference":{"datasetId":"ds1"}}`)
	mustDo(t, ts, http.MethodPost, tables,
		`{"tableReference":{"tableId":"p1"},"timePartitioning":{"type":"HOUR","field":"ts"}}`)

	got := mustDo(t, ts, http.MethodPatch, tables+"/p1",
		`{"timePartitioning":{"expirationMs":"432000000"}}`)
	want := map[string]any{"type": "HOUR", "field": "ts", "expirationMs": "432000000"}

	if !reflect.DeepEqual(got["timePartitioning"], want) {
		t.Fatalf("timePartitioning = %v, want %v", got["timePartitioning"], want)
	}

	wantInvalid(t, ts, http.MethodPatch, tables+"/p1", `{"timePartitioning":{"type":""}}`, "timePartitioning.type")
	got = mustDo(t, ts, http.MethodPatch, tables+"/p1", `{"timePartitioning":{"expirationMs":"0"}}`)
	delete(want, "expirationMs")
	if !reflect.DeepEqual(got["timePartitioning"], want) {
		t.Fatalf("after clearing expiration: got %v, want %v", got["timePartitioning"], want)
	}
}

// invalidCase is one request body BigQuery rejects; the message must contain want.
type invalidCase struct{ name, body, want string }

func invalidTableFields() []invalidCase {
	return []invalidCase{
		{"field name", `"schema":{"fields":[{"name":"bad!","type":"STRING"}]}`, `"bad!"`},
		{"field name missing", `"schema":{"fields":[{"type":"STRING"}]}`, "field name"},
		{"field name too long", `"schema":{"fields":[{"name":"` + strings.Repeat("a", 301) + `","type":"STRING"}]}`, "300"},
		{"field name reserved prefix", `"schema":{"fields":[{"name":"_PARTITIONTIME","type":"STRING"}]}`, "_PARTITION"},
		{"field type", `"schema":{"fields":[{"name":"a","type":"NOT_A_TYPE"}]}`, "NOT_A_TYPE"},
		{"foreign field", `"schema":{"fields":[{"name":"a","type":"FOREIGN"}]}`, "FOREIGN"},
		{"field type missing", `"schema":{"fields":[{"name":"a"}]}`, "type"},
		{"field mode", `"schema":{"fields":[{"name":"a","type":"STRING","mode":"BAD"}]}`, "BAD"},
		{"duplicate field", `"schema":{"fields":[{"name":"a","type":"STRING"},{"name":"A","type":"STRING"}]}`, "already exists"},
		{"nested under scalar", `"schema":{"fields":[{"name":"s","type":"STRING","fields":[{"name":"x","type":"STRING"}]}]}`, "RECORD"},
		{"record without fields", `"schema":{"fields":[{"name":"r","type":"RECORD"}]}`, "has no schema"},
		{"nested field type", `"schema":{"fields":[{"name":"r","type":"STRUCT","fields":[{"name":"x","type":"NOPE"}]}]}`, "NOPE"},
		{"nesting depth", `"schema":{"fields":` + nestedRecords(16) + `}`, "nested too deeply"},
		{"partition type", `"timePartitioning":{"type":"CENTURY"}`, "CENTURY"},
		{"partition type missing", `"timePartitioning":{"field":"a"}`, "timePartitioning.type"},
		{"partition expiration", `"timePartitioning":{"type":"DAY","expirationMs":"-1"}`, "timePartitioning.expirationMs"},
		{"clustering", `"clustering":{"fields":["a","b","c","d","e"]}`, "clustering"},
		{"label", `"labels":{"BAD KEY!":"v"}`, "BAD KEY!"},
	}
}

// nestedRecords returns a schema field list with a column under depth RECORDs.
func nestedRecords(depth int) string {
	return strings.Repeat(`[{"name":"r","type":"RECORD","fields":`, depth) +
		`[{"name":"x","type":"STRING"}]` + strings.Repeat(`}]`, depth)
}

func invalidDatasetFields() []invalidCase {
	tooMany := make([]string, 65)
	for i := range tooMany {
		tooMany[i] = `"k` + strconv.Itoa(i) + `":""`
	}

	return []invalidCase{
		{"expiration negative", `"defaultTableExpirationMs":"-5"`, "-5"},
		{"expiration under an hour", `"defaultTableExpirationMs":"3599999"`, "3600000"},
		{"partition expiration negative", `"defaultPartitionExpirationMs":"-5"`, "-5"},
		{"label key", `"labels":{"BAD KEY!":"v"}`, "BAD KEY!"},
		{"label key empty", `"labels":{"":"v"}`, "label key"},
		{"label key first character", `"labels":{"1a":"v"}`, "1a"},
		{"label key too long", `"labels":{"` + strings.Repeat("a", 64) + `":"v"}`, "63"},
		{"label value", `"labels":{"k":"Upper"}`, "Upper"},
		{"too many labels", `"labels":{` + strings.Join(tooMany, ",") + `}`, "64"},
		{"access role", `"access":[{"role":"SUPER","userByEmail":"x@example.com"}]`, "SUPER"},
	}
}

func wantInvalid(t *testing.T, ts *httptest.Server, method, path, body, want string) {
	t.Helper()

	msg := wantError(t, ts, method, path, body, http.StatusBadRequest, "invalid", "INVALID_ARGUMENT")
	if !strings.Contains(msg, want) {
		t.Fatalf("message = %q, want it to contain %q", msg, want)
	}
}

// TestInvalidDatasetRejected sends every invalid field on insert, PATCH and PUT.
func TestInvalidDatasetRejected(t *testing.T) {
	ts := newServer(t)
	path := datasetsPath() + "/ds1"

	before := mustDo(t, ts, http.MethodPost, datasetsPath(), `{"datasetReference":{"datasetId":"ds1"}}`)

	for _, tc := range invalidDatasetFields() {
		t.Run(tc.name, func(t *testing.T) {
			wantInvalid(t, ts, http.MethodPost, datasetsPath(),
				`{"datasetReference":{"datasetId":"new"},`+tc.body+`}`, tc.want)
			wantInvalid(t, ts, http.MethodPatch, path, `{`+tc.body+`}`, tc.want)
			wantInvalid(t, ts, http.MethodPut, path, `{`+tc.body+`}`, tc.want)
		})
	}

	for _, tc := range []invalidCase{
		{"id", `{"datasetReference":{"datasetId":"bad-name!"}}`, "bad-name!"},
		{"id dash", `{"datasetReference":{"datasetId":"bad-name"}}`, "bad-name"},
		{"id too long", `{"datasetReference":{"datasetId":"` + strings.Repeat("a", 1025) + `"}}`, "1024"},
		{"location", `{"datasetReference":{"datasetId":"new"},"location":"mars-1"}`, "mars-1"},
		{"project", `{"datasetReference":{"projectId":"wrong","datasetId":"new"}}`, "wrong"},
	} {
		t.Run(tc.name, func(t *testing.T) { wantInvalid(t, ts, http.MethodPost, datasetsPath(), tc.body, tc.want) })
	}

	for _, method := range []string{http.MethodPatch, http.MethodPut} {
		wantInvalid(t, ts, method, path, `{"datasetReference":{"projectId":"wrong"}}`, "wrong")
		wantInvalid(t, ts, method, path, `{"datasetReference":{"datasetId":"other"}}`, "other")
	}

	if after := mustDo(t, ts, http.MethodGet, path, ""); !reflect.DeepEqual(after, before) {
		t.Fatalf("a rejected request changed the dataset: %v, want %v", after, before)
	}

	if status, _ := do(t, ts, http.MethodGet, datasetsPath()+"/new", ""); status != http.StatusNotFound {
		t.Fatalf("a rejected insert stored the dataset: %d", status)
	}
}

// TestInvalidTableRejected sends every invalid field on insert, PATCH and PUT.
func TestInvalidTableRejected(t *testing.T) {
	ts := newServer(t)
	tables := datasetsPath() + "/ds1/tables"

	mustDo(t, ts, http.MethodPost, datasetsPath(), `{"datasetReference":{"datasetId":"ds1"}}`)
	before := mustDo(t, ts, http.MethodPost, tables, `{"tableReference":{"tableId":"t1"}}`)

	for _, tc := range invalidTableFields() {
		t.Run(tc.name, func(t *testing.T) {
			wantInvalid(t, ts, http.MethodPost, tables, `{"tableReference":{"tableId":"new"},`+tc.body+`}`, tc.want)
			wantInvalid(t, ts, http.MethodPatch, tables+"/t1", `{`+tc.body+`}`, tc.want)
			wantInvalid(t, ts, http.MethodPut, tables+"/t1", `{`+tc.body+`}`, tc.want)
		})
	}

	for _, tc := range []invalidCase{
		{"id", `{"tableReference":{"tableId":"bad-tbl!"}}`, "bad-tbl!"},
		{"id too long", `{"tableReference":{"tableId":"` + strings.Repeat("a", 1025) + `"}}`, "1024"},
		{"id too many UTF-8 bytes", `{"tableReference":{"tableId":"` + strings.Repeat("Ü", 600) + `"}}`, "1024"},
		{"project", `{"tableReference":{"projectId":"wrong","tableId":"new"}}`, "wrong"},
		{"dataset", `{"tableReference":{"datasetId":"other","tableId":"new"}}`, "other"},
	} {
		t.Run(tc.name, func(t *testing.T) { wantInvalid(t, ts, http.MethodPost, tables, tc.body, tc.want) })
	}

	for _, method := range []string{http.MethodPatch, http.MethodPut} {
		wantInvalid(t, ts, method, tables+"/t1", `{"tableReference":{"projectId":"wrong"}}`, "wrong")
		wantInvalid(t, ts, method, tables+"/t1", `{"tableReference":{"datasetId":"other"}}`, "other")
		wantInvalid(t, ts, method, tables+"/t1", `{"tableReference":{"tableId":"t9"}}`, "t9")
	}

	if after := mustDo(t, ts, http.MethodGet, tables+"/t1", ""); !reflect.DeepEqual(after, before) {
		t.Fatalf("a rejected request changed the table: %v, want %v", after, before)
	}

	if status, _ := do(t, ts, http.MethodGet, tables+"/new", ""); status != http.StatusNotFound {
		t.Fatalf("a rejected insert stored the table: %d", status)
	}
}

// TestDocumentedFormsAccepted sends the less common forms Google's reference
// allows, so validation does not reject them.
func TestDocumentedFormsAccepted(t *testing.T) {
	ts := newServer(t)

	for i, tc := range []struct{ body, want string }{
		{`"location":"europe-west12"`, ""},
		{`"location":"aws-us-east-1"`, ""},
		{`"defaultTableExpirationMs":3600000`, `{"defaultTableExpirationMs":"3600000"}`},
		{`"defaultTableExpirationMs":"0"`, `{"defaultTableExpirationMs":null}`},
		{`"labels":{"k":"","ключ":"значение","a-b_1":"1-x_"}`, ""},
		{`"access":[{"role":"roles/bigquery.dataOwner","userByEmail":"a@example.com"},
			{"role":"roles/bigquery.dataEditor","specialGroup":"projectWriters"},
			{"role":"roles/bigquery.dataViewer","specialGroup":"projectReaders"},
			{"role":"projects/p/roles/custom","iamMember":"allUsers"},
			{"view":{"projectId":"p","datasetId":"d","tableId":"v"}}]`,
			`{"access":[{"role":"OWNER","userByEmail":"a@example.com"},
			{"role":"WRITER","specialGroup":"projectWriters"},
			{"role":"READER","specialGroup":"projectReaders"},
			{"role":"projects/p/roles/custom","iamMember":"allUsers"},
			{"view":{"projectId":"p","datasetId":"d","tableId":"v"}}]}`},
	} {
		id := "_Ds" + strconv.Itoa(i)
		created := mustDo(t, ts, http.MethodPost, datasetsPath(),
			`{"datasetReference":{"projectId":"`+wireProject+`","datasetId":"`+id+`"},`+tc.body+`}`)

		// Without a wanted form, the field is answered as it was sent.
		want := cmp.Or(tc.want, "{"+tc.body+"}")
		wantStored(t, created, want)
		wantStored(t, mustDo(t, ts, http.MethodGet, datasetsPath()+"/"+id, ""), want)
	}

	tables := datasetsPath() + "/_Ds0/tables"
	longID := strings.Repeat("Ü", 512)

	for _, tc := range []struct{ id, fields, want string }{
		{"Übersicht-2024 final", "", ""},
		{longID, "", ""},
		{
			"flex", `,"schema":{"fields":[{"name":"1st col %","type":"INT64"},{"name":"_é","type":"RANGE"}]}`,
			`{"schema":{"fields":[{"name":"1st col %","type":"INT64","mode":"NULLABLE"},
				{"name":"_é","type":"RANGE","mode":"NULLABLE"}]}}`,
		},
		{"deep", `,"schema":{"fields":` + nestedRecords(15) + `}`, ""},
		// type is output only: a supplied value is ignored, not refused.
		{"typed", `,"type":"MATERIALIZED_VIEW"`, `{"type":"TABLE"}`},
		{"badtype", `,"type":"FROBNICATE"`, `{"type":"TABLE"}`},
		{"part", `,"timePartitioning":{"type":"HOUR"},"clustering":{"fields":["a","b","c","d"]}`, ""},
	} {
		created := mustDo(t, ts, http.MethodPost, tables,
			`{"tableReference":{"projectId":"`+wireProject+`","datasetId":"_Ds0","tableId":"`+tc.id+`"}`+tc.fields+`}`)
		got := mustDo(t, ts, http.MethodGet, tables+"/"+url.PathEscape(tc.id), "")

		for _, tbl := range []map[string]any{created, got} {
			ref, _ := tbl["tableReference"].(map[string]any)
			if ref["tableId"] != tc.id {
				t.Fatalf("tableId = %v, want %s", ref["tableId"], tc.id)
			}

			switch {
			case tc.id == "deep":
				if depth := recordDepth(schemaFields(t, tbl)); depth != 16 {
					t.Fatalf("record depth = %d, want 16", depth)
				}
			case tc.fields != "":
				wantStored(t, tbl, cmp.Or(tc.want, "{"+tc.fields[1:]+"}"))
			}
		}
	}

	// Enum values are read in any case and answered in upper case.
	tbl := mustDo(t, ts, http.MethodPost, tables,
		`{"tableReference":{"tableId":"lower"},"schema":{"fields":[{"name":"a","type":"string","mode":"required"}]}}`)

	field, _ := schemaFields(t, tbl)[0].(map[string]any)
	if field["type"] != "STRING" || field["mode"] != "REQUIRED" {
		t.Fatalf("field = %v, want STRING REQUIRED", field)
	}
}

// wantStored checks that got holds each field of the wanted JSON object. A null
// there means the field must be absent.
func wantStored(t *testing.T, got map[string]any, want string) {
	t.Helper()

	var fields map[string]any
	if err := json.Unmarshal([]byte(want), &fields); err != nil {
		t.Fatalf("decode %s: %v", want, err)
	}

	for name, value := range fields {
		if !reflect.DeepEqual(got[name], value) {
			t.Fatalf("%s = %v, want %v", name, got[name], value)
		}
	}
}

// recordDepth counts the fields along the first branch of a nested schema.
func recordDepth(fields []any) int {
	if len(fields) == 0 {
		return 0
	}

	field, _ := fields[0].(map[string]any)
	nested, _ := field["fields"].([]any)

	return 1 + recordDepth(nested)
}

// doIfMatch sends body with an If-Match header.
func doIfMatch(t *testing.T, ts *httptest.Server, method, path, etag, body string) (int, map[string]any) {
	t.Helper()

	req, err := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}

	req.Header.Set("If-Match", etag)

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	out := map[string]any{}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}

	return resp.StatusCode, out
}

// TestStaleEtagRejected covers the If-Match header and the body etag of a
// dataset and table update: a stale one answers 412 and changes nothing.
func TestStaleEtagRejected(t *testing.T) {
	ts := newServer(t)
	ds := datasetsPath() + "/ds1"

	mustDo(t, ts, http.MethodPost, datasetsPath(), `{"datasetReference":{"datasetId":"ds1"}}`)
	mustDo(t, ts, http.MethodPost, ds+"/tables", `{"tableReference":{"tableId":"t1"}}`)

	for _, path := range []string{ds, ds + "/tables/t1"} {
		for _, method := range []string{http.MethodPatch, http.MethodPut} {
			before := mustDo(t, ts, http.MethodGet, path, "")
			etag, _ := before["etag"].(string)

			for _, stale := range []string{
				`"stale-etag"`, "stale-etag", `"a", "b"`, `W/"` + etag + `"`,
				// A comma or an asterisk inside a quoted etag is part of the etag.
				`"stale,*,tag"`, `"stale,` + etag + `,tag"`, `W/"stale,*,tag"`, `"*"`,
				// Only a header that is just an asterisk is the wildcard.
				`"stale", *`, `*, "stale"`, `"stale,*`, ",",
			} {
				status, out := doIfMatch(t, ts, method, path, stale, `{"description":"no"}`)
				envelope, _ := out["error"].(map[string]any)

				if status != http.StatusPreconditionFailed || envelope["status"] != "FAILED_PRECONDITION" {
					t.Fatalf("%s %s If-Match %s = %d (%v), want 412", method, path, stale, status, out)
				}
			}

			// A current body etag does not excuse a stale header.
			if status, _ := doIfMatch(t, ts, method, path, "stale", `{"etag":"`+etag+`"}`); status != http.StatusPreconditionFailed {
				t.Fatalf("stale header with a current body etag = %d, want 412", status)
			}

			wantError(t, ts, method, path, `{"etag":"stale-etag","description":"no"}`,
				http.StatusPreconditionFailed, "conditionNotMet", "FAILED_PRECONDITION")

			if after := mustDo(t, ts, http.MethodGet, path, ""); !reflect.DeepEqual(after, before) {
				t.Fatalf("a rejected %s changed the resource: %v, want %v", method, after, before)
			}

			for _, format := range []string{"%s", `"%s"`, `"other", "%s"`, `"a,b","%s"`, "*", " * "} {
				header := strings.Replace(format, "%s", etag, 1)

				status, out := doIfMatch(t, ts, method, path, header, `{"description":"yes"}`)
				if status != http.StatusOK || out["description"] != "yes" {
					t.Fatalf("%s %s If-Match %s = %d (%v), want 200", method, path, header, status, out)
				}

				etag, _ = out["etag"].(string)
			}
		}
	}

	if status, _ := doIfMatch(t, ts, http.MethodPatch, datasetsPath()+"/absent", "x", `{}`); status != http.StatusNotFound {
		t.Fatalf("If-Match on an absent dataset = %d, want 404", status)
	}
}

// TestGetViews covers the datasetView parameter of datasets.get and the view
// parameter of tables.get.
func TestGetViews(t *testing.T) {
	ts := newServer(t)
	ds := datasetsPath() + "/ds1"
	tbl := ds + "/tables/t1"

	full := mustDo(t, ts, http.MethodPost, datasetsPath(), `{"datasetReference":{"datasetId":"ds1"},"friendlyName":"f",
		"description":"d","labels":{"k":"v"},"defaultTableExpirationMs":"3600000"}`)
	stats := mustDo(t, ts, http.MethodPost, ds+"/tables", `{"tableReference":{"tableId":"t1"},"description":"d",
		"schema":{"fields":[{"name":"a","type":"STRING"}]},"timePartitioning":{"type":"DAY"}}`)

	for _, tc := range []struct {
		path    string
		from    map[string]any
		without []string
	}{
		{ds, full, nil},
		{ds + "?datasetView=DATASET_VIEW_UNSPECIFIED", full, nil},
		{ds + "?datasetView=FULL", full, nil},
		{ds + "?datasetView=BASIC", full, nil},
		{ds + "?datasetView=BASIC_REPLICA_METADATA_VIEW", full, nil},
		{ds + "?datasetView=METADATA", full, []string{"access"}},
		{ds + "?datasetView=ACL", full, []string{
			"friendlyName", "description", "labels", "defaultTableExpirationMs", "location",
		}},
		{tbl, stats, nil},
		{tbl + "?view=TABLE_METADATA_VIEW_UNSPECIFIED", stats, nil},
		{tbl + "?view=STORAGE_STATS", stats, nil},
		{tbl + "?view=FULL", stats, nil},
		{tbl + "?view=BASIC", stats, []string{"numRows", "numBytes", "lastModifiedTime"}},
	} {
		want := maps.Clone(tc.from)
		for _, field := range tc.without {
			if want[field] == nil {
				t.Fatalf("%s is not set on the full resource", field)
			}

			delete(want, field)
		}

		if got := mustDo(t, ts, http.MethodGet, tc.path, ""); !reflect.DeepEqual(got, want) {
			t.Errorf("GET %s = %v, want %v", tc.path, got, want)
		}
	}

	wantInvalid(t, ts, http.MethodGet, ds+"?datasetView=SOME", "", "SOME")
	wantInvalid(t, ts, http.MethodGet, tbl+"?view=SOME", "", "SOME")
}

// wantView fails unless the table resource holds the view.
func wantView(t *testing.T, tbl map[string]any, query string, useLegacySQL bool) {
	t.Helper()

	want := map[string]any{"query": query, "useLegacySql": useLegacySQL}
	if !reflect.DeepEqual(tbl["view"], want) {
		t.Fatalf("view = %v, want %v", tbl["view"], want)
	}
}

// TestViewUseLegacySQL covers the documented default, true, and the PATCH
// merge of a view: a field the body omits keeps its value.
func TestViewUseLegacySQL(t *testing.T) {
	ts := newServer(t)
	tables := datasetsPath() + "/ds1/tables"

	mustDo(t, ts, http.MethodPost, datasetsPath(), `{"datasetReference":{"datasetId":"ds1"}}`)

	wantView(t, mustDo(t, ts, http.MethodPost, tables,
		`{"tableReference":{"tableId":"legacy"},"view":{"query":"SELECT 1"}}`), "SELECT 1", true)
	wantView(t, mustDo(t, ts, http.MethodPost, tables,
		`{"tableReference":{"tableId":"std"},"view":{"query":"SELECT 1","useLegacySql":false}}`), "SELECT 1", false)

	for id, legacy := range map[string]bool{"legacy": true, "std": false} {
		path := tables + "/" + id

		wantView(t, mustDo(t, ts, http.MethodPatch, path, `{"view":{"query":"SELECT 2"}}`), "SELECT 2", legacy)
		wantView(t, mustDo(t, ts, http.MethodPatch, path, `{"view":{"useLegacySql":false}}`), "SELECT 2", false)
		wantView(t, mustDo(t, ts, http.MethodPatch, path, `{"description":"d"}`), "SELECT 2", false)

		before := mustDo(t, ts, http.MethodGet, path, "")
		for _, query := range []string{`null`, `""`} {
			wantInvalid(t, ts, http.MethodPatch, path,
				`{"view":{"query":`+query+`,"useLegacySql":true},"description":"changed"}`, "view.query")

			if after := mustDo(t, ts, http.MethodGet, path, ""); !reflect.DeepEqual(after, before) {
				t.Fatalf("view.query %s changed the table: %v, want %v", query, after, before)
			}
		}

		// PUT replaces the view, so an omitted flag takes the default again.
		wantView(t, mustDo(t, ts, http.MethodPut, path, `{"view":{"query":"SELECT 3"}}`), "SELECT 3", true)
		wantView(t, mustDo(t, ts, http.MethodGet, path, ""), "SELECT 3", true)
	}
}

// TestPatchNullClearsTableField covers the documented way to delete a field: a
// PATCH that sends null for it.
func TestPatchNullClearsTableField(t *testing.T) {
	ts := newServer(t)
	tables := datasetsPath() + "/ds1/tables"

	mustDo(t, ts, http.MethodPost, datasetsPath(), `{"datasetReference":{"datasetId":"ds1"}}`)
	mustDo(t, ts, http.MethodPost, tables, `{"tableReference":{"tableId":"t1"},"description":"d","friendlyName":"f",
		"schema":{"fields":[{"name":"ts","type":"TIMESTAMP"}]},"clustering":{"fields":["ts"]},"expirationTime":"4102444800000",
		"timePartitioning":{"type":"DAY","field":"ts","expirationMs":"86400000"}}`)
	mustDo(t, ts, http.MethodPost, tables, `{"tableReference":{"tableId":"v1"},"view":{"query":"SELECT 1"}}`)

	// Clearing the schema would remove an existing column, which BigQuery refuses.
	wantInvalid(t, ts, http.MethodPatch, tables+"/t1", `{"schema":null}`, "removing column")
	if fields := schemaFields(t, mustDo(t, ts, http.MethodGet, tables+"/t1", "")); len(fields) != 1 {
		t.Fatalf("schema changed after rejected patch: %v", fields)
	}

	for _, field := range []string{"description", "friendlyName", "clustering", "expirationTime"} {
		if tbl := mustDo(t, ts, http.MethodPatch, tables+"/t1", `{"labels":{"k":"v"}}`); tbl[field] == nil {
			t.Fatalf("a PATCH without %s cleared it", field)
		}

		mustDo(t, ts, http.MethodPatch, tables+"/t1", `{"`+field+`":null}`)

		if tbl := mustDo(t, ts, http.MethodGet, tables+"/t1", ""); tbl[field] != nil {
			t.Fatalf("%s = %v after a PATCH with null, want none", field, tbl[field])
		}
	}

	// BigQuery cannot change the partitioning scheme of a table in place.
	want := mustDo(t, ts, http.MethodGet, tables+"/t1", "")["timePartitioning"]
	mustDo(t, ts, http.MethodPatch, tables+"/t1", `{"timePartitioning":null}`)

	if got := mustDo(t, ts, http.MethodGet, tables+"/t1", "")["timePartitioning"]; want == nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("timePartitioning = %v after a PATCH with null, want %v", got, want)
	}

	mustDo(t, ts, http.MethodPatch, tables+"/v1", `{"view":null}`)

	if tbl := mustDo(t, ts, http.MethodGet, tables+"/v1", ""); tbl["view"] != nil || tbl["type"] != "TABLE" {
		t.Fatalf("view = %v, type = %v after a PATCH with null, want a TABLE without a view", tbl["view"], tbl["type"])
	}

	// Keys match without regard to case when decoded, so the later "View" wins.
	mustDo(t, ts, http.MethodPost, tables, `{"tableReference":{"tableId":"v2"},"view":{"query":"SELECT 1"}}`)
	mustDo(t, ts, http.MethodPatch, tables+"/v2", `{"view":{"query":"SELECT 2"},"View":null}`)

	if tbl := mustDo(t, ts, http.MethodGet, tables+"/v2", ""); tbl["view"] != nil || tbl["type"] != "TABLE" {
		t.Fatalf("view = %v, type = %v after a repeated view key, want a TABLE without a view", tbl["view"], tbl["type"])
	}
}

// TestInsertDatasetNamesAuthenticatedCreator checks that the handler passes the
// authenticated service account on to the default access list.
func TestInsertDatasetNamesAuthenticatedCreator(t *testing.T) {
	const email = "sa@proj-1.iam.gserviceaccount.com"

	h := srvbq.New(cloudemu.NewGCP().BigQuery)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := authctx.GCPPrincipal{Kind: authctx.GCPServiceAccount, Email: email}
		h.ServeHTTP(w, r.WithContext(authctx.WithGCPPrincipal(r.Context(), p)))
	}))
	t.Cleanup(ts.Close)

	out := mustDo(t, ts, http.MethodPost, "/bigquery/v2/projects/proj-1/datasets",
		`{"datasetReference":{"datasetId":"ds1"}}`)

	want := map[string]any{"role": "OWNER", "userByEmail": email}
	access, _ := out["access"].([]any)

	for _, entry := range access {
		if reflect.DeepEqual(entry, want) {
			return
		}
	}

	t.Errorf("access = %v, want %v", out["access"], want)
}
