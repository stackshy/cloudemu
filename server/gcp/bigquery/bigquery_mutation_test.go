package bigquery_test

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func mustDo(t *testing.T, ts *httptest.Server, method, path, body string) map[string]any {
	t.Helper()

	status, out := do(t, ts, method, path, body)
	if status != http.StatusOK {
		t.Fatalf("%s %s = %d, want 200 (%v)", method, path, status, out)
	}

	return out
}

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

func TestDeleteNonEmptyDatasetResourceInUse(t *testing.T) {
	ts := newServer(t)
	path := datasetsPath() + "/ds1"

	mustDo(t, ts, http.MethodPost, datasetsPath(), `{"datasetReference":{"datasetId":"ds1"}}`)
	mustDo(t, ts, http.MethodPost, path+"/tables", `{"tableReference":{"tableId":"t1"}}`)

	msg := wantError(t, ts, http.MethodDelete, path, "", http.StatusBadRequest, "resourceInUse", "FAILED_PRECONDITION")
	if want := "Dataset " + wireProject + ":ds1 is still in use"; msg != want {
		t.Fatalf("message = %q, want %q", msg, want)
	}

	mustDo(t, ts, http.MethodGet, path+"/tables/t1", "")

	if status, out := do(t, ts, http.MethodDelete, path+"?deleteContents=true", ""); status != http.StatusNoContent {
		t.Fatalf("delete with contents = %d (%v)", status, out)
	}
}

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

	ds = mustDo(t, ts, http.MethodPost, datasetsPath(),
		`{"datasetReference":{"datasetId":"ds2"},"access":[{"role":"OWNER","userByEmail":"a@example.com"}]}`)
	if got, _ := ds["access"].([]any); len(got) != 1 {
		t.Fatalf("explicit access = %v, want it unchanged", ds["access"])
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
		{"field type missing", `"schema":{"fields":[{"name":"a"}]}`, "type"},
		{"field mode", `"schema":{"fields":[{"name":"a","type":"STRING","mode":"BAD"}]}`, "BAD"},
		{"duplicate field", `"schema":{"fields":[{"name":"a","type":"STRING"},{"name":"A","type":"STRING"}]}`, "already exists"},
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
		{"type", `{"tableReference":{"tableId":"new"},"type":"HOLOGRAM"}`, "HOLOGRAM"},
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

func TestDocumentedFormsAccepted(t *testing.T) {
	ts := newServer(t)

	for i, body := range []string{
		`"location":"europe-west12"`,
		`"location":"aws-us-east-1"`,
		`"defaultTableExpirationMs":3600000`,
		`"defaultTableExpirationMs":"0"`,
		`"labels":{"k":"","ключ":"значение","a-b_1":"1-x_"}`,
		`"access":[{"role":"roles/bigquery.dataOwner","userByEmail":"a@example.com"},
			{"role":"projects/p/roles/custom","iamMember":"allUsers"},
			{"view":{"projectId":"p","datasetId":"d","tableId":"v"}}]`,
	} {
		mustDo(t, ts, http.MethodPost, datasetsPath(),
			`{"datasetReference":{"projectId":"`+wireProject+`","datasetId":"_Ds`+strconv.Itoa(i)+`"},`+body+`}`)
	}

	tables := datasetsPath() + "/_Ds0/tables"
	for _, body := range []string{
		`{"tableReference":{"projectId":"` + wireProject + `","datasetId":"_Ds0","tableId":"Übersicht-2024 final"}}`,
		`{"tableReference":{"tableId":"flex"},"schema":{"fields":[{"name":"1st col %","type":"INT64"},{"name":"_é","type":"RANGE"}]}}`,
		`{"tableReference":{"tableId":"deep"},"schema":{"fields":` + nestedRecords(15) + `}}`,
		`{"tableReference":{"tableId":"mv"},"type":"MATERIALIZED_VIEW"}`,
		`{"tableReference":{"tableId":"part"},"timePartitioning":{"type":"HOUR"},"clustering":{"fields":["a","b","c","d"]}}`,
	} {
		mustDo(t, ts, http.MethodPost, tables, body)
	}

	// Enum values are read in any case and answered in upper case.
	tbl := mustDo(t, ts, http.MethodPost, tables,
		`{"tableReference":{"tableId":"lower"},"schema":{"fields":[{"name":"a","type":"string","mode":"required"}]}}`)

	field, _ := schemaFields(t, tbl)[0].(map[string]any)
	if field["type"] != "STRING" || field["mode"] != "REQUIRED" {
		t.Fatalf("field = %v, want STRING REQUIRED", field)
	}
}
