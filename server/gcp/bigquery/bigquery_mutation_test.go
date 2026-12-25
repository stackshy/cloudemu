package bigquery_test

import (
	"net/http"
	"net/http/httptest"
	"reflect"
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
