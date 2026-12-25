package bigquery_test

import (
	"net/http"
	"net/http/httptest"
	"reflect"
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
