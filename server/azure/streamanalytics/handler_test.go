package streamanalytics_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/azure/streamanalytics"
	streamanalyticssrv "github.com/stackshy/cloudemu/v2/server/azure/streamanalytics"
)

const (
	apiVer  = "?api-version=2020-03-01"
	jobBase = "/subscriptions/sub1/resourceGroups/rg1/providers/Microsoft.StreamAnalytics/streamingjobs/"
)

func newServer(t *testing.T) *httptest.Server {
	t.Helper()

	mock := streamanalytics.New(config.NewOptions())
	srv := httptest.NewServer(streamanalyticssrv.New(mock))
	t.Cleanup(srv.Close)

	return srv
}

func do(t *testing.T, srv *httptest.Server, method, path, body string) (int, []byte) {
	t.Helper()

	var rdr io.Reader
	if body != "" {
		rdr = bytes.NewBufferString(body)
	}

	req, err := http.NewRequestWithContext(context.Background(), method, srv.URL+path, rdr)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, _ := io.ReadAll(resp.Body)

	return resp.StatusCode, raw
}

const jobBody = `{
	"location": "West US",
	"tags": {"env": "dev"},
	"properties": {
		"sku": {"name": "Standard"},
		"eventsOutOfOrderPolicy": "Drop",
		"outputErrorPolicy": "Drop",
		"eventsOutOfOrderMaxDelayInSeconds": 0,
		"eventsLateArrivalMaxDelayInSeconds": 5,
		"compatibilityLevel": "1.0"
	}
}`

func createJob(t *testing.T, srv *httptest.Server) map[string]any {
	t.Helper()

	code, raw := do(t, srv, http.MethodPut, jobBase+"job1"+apiVer, jobBody)
	if code != http.StatusCreated {
		t.Fatalf("create job status = %d, body=%s", code, raw)
	}

	return decode(t, raw)
}

func decode(t *testing.T, raw []byte) map[string]any {
	t.Helper()

	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("decode: %v (%s)", err, raw)
	}

	return m
}

func props(m map[string]any) map[string]any {
	p, _ := m["properties"].(map[string]any)

	return p
}

func TestCreateGetJobByteStable(t *testing.T) {
	srv := newServer(t)
	createJob(t, srv)

	code1, raw1 := do(t, srv, http.MethodGet, jobBase+"job1"+apiVer, "")
	if code1 != http.StatusOK {
		t.Fatalf("get status = %d", code1)
	}

	_, raw2 := do(t, srv, http.MethodGet, jobBase+"job1"+apiVer, "")

	if !bytes.Equal(raw1, raw2) {
		t.Fatalf("two GETs not byte-identical:\n%s\n%s", raw1, raw2)
	}

	p := props(decode(t, raw1))
	if p["provisioningState"] != "Succeeded" || p["jobState"] != "Created" {
		t.Errorf("state fields wrong: %v", p)
	}

	if p["jobId"] == "" || p["etag"] == "" {
		t.Errorf("jobId/etag missing: %v", p)
	}
}

func TestJobIDStableAcrossPatch(t *testing.T) {
	srv := newServer(t)
	created := createJob(t, srv)
	jobID := props(created)["jobId"]
	etag := props(created)["etag"]

	code, raw := do(t, srv, http.MethodPatch, jobBase+"job1"+apiVer, `{"tags":{"env":"prod"}}`)
	if code != http.StatusOK {
		t.Fatalf("patch status = %d, %s", code, raw)
	}

	patched := decode(t, raw)
	if props(patched)["jobId"] != jobID || props(patched)["etag"] != etag {
		t.Errorf("jobId/etag drifted on patch")
	}

	tags, _ := patched["tags"].(map[string]any)
	if tags["env"] != "prod" {
		t.Errorf("tags not replaced: %v", tags)
	}
}

func TestStartStopViaWire(t *testing.T) {
	srv := newServer(t)
	createJob(t, srv)

	code, raw := do(t, srv, http.MethodPost, jobBase+"job1/start"+apiVer, `{"outputStartMode":"JobStartTime"}`)
	if code != http.StatusOK {
		t.Fatalf("start status = %d, %s", code, raw)
	}

	if props(decode(t, raw))["jobState"] != "Running" {
		t.Fatalf("jobState after start = %v", props(decode(t, raw))["jobState"])
	}

	// Start again → 409.
	code, _ = do(t, srv, http.MethodPost, jobBase+"job1/start"+apiVer, `{"outputStartMode":"JobStartTime"}`)
	if code != http.StatusConflict {
		t.Errorf("double start status = %d, want 409", code)
	}

	code, raw = do(t, srv, http.MethodPost, jobBase+"job1/stop"+apiVer, "")
	if code != http.StatusOK {
		t.Fatalf("stop status = %d, %s", code, raw)
	}

	if props(decode(t, raw))["jobState"] != "Stopped" {
		t.Errorf("jobState after stop = %v", props(decode(t, raw))["jobState"])
	}

	// Stop again → 409.
	code, _ = do(t, srv, http.MethodPost, jobBase+"job1/stop"+apiVer, "")
	if code != http.StatusConflict {
		t.Errorf("double stop status = %d, want 409", code)
	}
}

func TestChildLifecycleAndEmbedding(t *testing.T) {
	srv := newServer(t)
	createJob(t, srv)

	transformation := `{"properties":{"streamingUnits":3,"query":"SELECT * INTO o FROM i"}}`
	code, _ := do(t, srv, http.MethodPut, jobBase+"job1/transformations/main"+apiVer, transformation)
	if code != http.StatusCreated {
		t.Fatalf("create transformation = %d", code)
	}

	input := `{"properties":{"type":"Stream","datasource":{"type":"Microsoft.ServiceBus/EventHub",` +
		`"properties":{"eventHubName":"eh"}},"serialization":{"type":"Json"}}}`
	code, raw := do(t, srv, http.MethodPut, jobBase+"job1/inputs/in1"+apiVer, input)
	if code != http.StatusCreated {
		t.Fatalf("create input = %d, %s", code, raw)
	}

	inProps := props(decode(t, raw))
	if inProps["etag"] == "" {
		t.Errorf("input etag missing")
	}

	ds, _ := inProps["datasource"].(map[string]any)
	if ds["type"] != "Microsoft.ServiceBus/EventHub" {
		t.Errorf("datasource discriminator lost: %v", inProps["datasource"])
	}

	output := `{"properties":{"datasource":{"type":"Microsoft.Storage/Blob","properties":{"container":"c"}}}}`
	if code, _ = do(t, srv, http.MethodPut, jobBase+"job1/outputs/out1"+apiVer, output); code != http.StatusCreated {
		t.Fatalf("create output = %d", code)
	}

	// GET job with $expand → embedded transformation + inputs + outputs.
	_, raw = do(t, srv, http.MethodGet, jobBase+"job1"+apiVer+"&$expand=transformation,inputs,outputs", "")
	p := props(decode(t, raw))

	if p["transformation"] == nil {
		t.Errorf("transformation not embedded")
	}

	inputs, _ := p["inputs"].([]any)
	outputs, _ := p["outputs"].([]any)
	if len(inputs) != 1 || len(outputs) != 1 {
		t.Errorf("embedded inputs/outputs wrong: %d/%d", len(inputs), len(outputs))
	}
}

func TestInputTestAction(t *testing.T) {
	srv := newServer(t)
	createJob(t, srv)

	code, _ := do(t, srv, http.MethodPut, jobBase+"job1/inputs/in1"+apiVer,
		`{"properties":{"type":"Stream","datasource":{"type":"Microsoft.Storage/Blob"}}}`)
	if code != http.StatusCreated {
		t.Fatalf("create input = %d", code)
	}

	code, raw := do(t, srv, http.MethodPost, jobBase+"job1/inputs/in1/test"+apiVer, "")
	if code != http.StatusOK {
		t.Fatalf("test status = %d, %s", code, raw)
	}

	if decode(t, raw)["status"] != "TestSucceeded" {
		t.Errorf("test result = %v", decode(t, raw)["status"])
	}
}

func TestDeleteChildThenJob(t *testing.T) {
	srv := newServer(t)
	createJob(t, srv)

	if code, _ := do(t, srv, http.MethodPut, jobBase+"job1/inputs/in1"+apiVer,
		`{"properties":{"type":"Stream","datasource":{"type":"Microsoft.Storage/Blob"}}}`); code != http.StatusCreated {
		t.Fatalf("create input")
	}

	if code, _ := do(t, srv, http.MethodDelete, jobBase+"job1/inputs/in1"+apiVer, ""); code != http.StatusOK {
		t.Errorf("delete input status != 200")
	}

	if code, _ := do(t, srv, http.MethodDelete, jobBase+"job1/inputs/in1"+apiVer, ""); code != http.StatusNoContent {
		t.Errorf("idempotent delete status != 204")
	}

	if code, _ := do(t, srv, http.MethodDelete, jobBase+"job1"+apiVer, ""); code != http.StatusOK {
		t.Errorf("delete job status != 200")
	}

	if code, _ := do(t, srv, http.MethodGet, jobBase+"job1"+apiVer, ""); code != http.StatusNotFound {
		t.Errorf("get after delete status = %d, want 404", code)
	}
}

func TestChildUnderMissingJobParentNotFound(t *testing.T) {
	srv := newServer(t)

	code, _ := do(t, srv, http.MethodPut, jobBase+"ghost/inputs/in1"+apiVer, `{"properties":{"type":"Stream","datasource":{"type":"Microsoft.Storage/Blob"}}}`)
	if code != http.StatusNotFound {
		t.Errorf("child under missing job status = %d, want 404", code)
	}
}

func TestCreateCompleteJobMaterializesChildren(t *testing.T) {
	srv := newServer(t)

	complete := `{
		"location": "West US",
		"properties": {
			"sku": {"name": "Standard"},
			"transformation": {"name": "t1", "properties": {"streamingUnits": 1, "query": "SELECT 1"}},
			"inputs": [{"name": "in1", "properties": {"type": "Stream", "datasource": {"type": "Microsoft.Storage/Blob"}}}],
			"outputs": [{"name": "out1", "properties": {"datasource": {"type": "Microsoft.Storage/Blob"}}}]
		}
	}`

	code, _ := do(t, srv, http.MethodPut, jobBase+"jobc"+apiVer, complete)
	if code != http.StatusCreated {
		t.Fatalf("create-complete status = %d", code)
	}

	code, raw := do(t, srv, http.MethodGet, jobBase+"jobc/inputs/in1"+apiVer, "")
	if code != http.StatusOK {
		t.Errorf("embedded input not persisted: %d, %s", code, raw)
	}
}

func TestListJobs(t *testing.T) {
	srv := newServer(t)
	createJob(t, srv)

	code, raw := do(t, srv, http.MethodGet,
		"/subscriptions/sub1/resourceGroups/rg1/providers/Microsoft.StreamAnalytics/streamingjobs"+apiVer, "")
	if code != http.StatusOK {
		t.Fatalf("list status = %d", code)
	}

	var out struct {
		Value []map[string]any `json:"value"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode list: %v", err)
	}

	if len(out.Value) != 1 {
		t.Errorf("list count = %d, want 1", len(out.Value))
	}
}

func TestBrokenInputIsBadRequest(t *testing.T) {
	srv := newServer(t)
	createJob(t, srv)

	for path, message := range map[string]string{
		"job1/inputs/c1":  `input type must be Stream or Reference, not ""`,
		"job1/outputs/c1": "output requires a datasource with a type",
	} {
		code, raw := do(t, srv, http.MethodPut, jobBase+path+apiVer, `{}`)
		armErr, _ := decode(t, raw)["error"].(map[string]any)

		if code != http.StatusBadRequest || armErr["code"] != "InvalidParameter" || armErr["message"] != message {
			t.Errorf("PUT %s without properties = %d %s, want 400 InvalidParameter %q", path, code, raw, message)
		}

		if code, _ := do(t, srv, http.MethodGet, jobBase+path+apiVer, ""); code != http.StatusNotFound {
			t.Errorf("GET %s after the refusal = %d, want 404", path, code)
		}
	}
}

// A job with one broken child is refused as a whole.
func TestRefusedJobChangesNothing(t *testing.T) {
	srv := newServer(t)

	const good = `{"name":"good","properties":{"type":"Stream","datasource":{"type":"Microsoft.Storage/Blob"}}}`

	job := func(tag, inputs string) string {
		return `{"location":"West US","tags":{"v":"` + tag + `"},"properties":{"sku":{"name":"Standard"},"inputs":[` + inputs + `]}}`
	}

	for _, broken := range []string{`{"name":"bad"}`, `{"properties":{}}`} {
		if code, raw := do(t, srv, http.MethodPut, jobBase+"new"+apiVer, job("1", good+","+broken)); code != http.StatusBadRequest {
			t.Errorf("PUT of a new job with %s = %d, want 400: %s", broken, code, raw)
		}

		if code, _ := do(t, srv, http.MethodGet, jobBase+"new"+apiVer, ""); code != http.StatusNotFound {
			t.Errorf("the refused job was created: GET = %d, want 404", code)
		}
	}

	if code, raw := do(t, srv, http.MethodPut, jobBase+"old"+apiVer, job("1", good)); code != http.StatusCreated {
		t.Fatalf("create job = %d, %s", code, raw)
	}

	if code, raw := do(t, srv, http.MethodPut, jobBase+"old"+apiVer, job("2", `{"name":"bad"}`)); code != http.StatusBadRequest {
		t.Errorf("PUT of an existing job with a broken input = %d, want 400: %s", code, raw)
	}

	_, raw := do(t, srv, http.MethodGet, jobBase+"old"+apiVer, "")
	if tags, _ := decode(t, raw)["tags"].(map[string]any); tags["v"] != "1" {
		t.Errorf("tags after a refused PUT = %v, want v=1", tags)
	}

	// An input that exists may be sent without its properties.
	if code, raw := do(t, srv, http.MethodPut, jobBase+"old"+apiVer, job("3", `{"name":"good"}`)); code != http.StatusOK {
		t.Errorf("PUT with the name of an existing input = %d, want 200: %s", code, raw)
	}
}

// A PATCH keeps what it leaves out or sets to null, also inside the datasource.
func TestPatchInputKeepsOtherProperties(t *testing.T) {
	const stored = `{"type":"Stream","serialization":{"type":"Json"},` +
		`"datasource":{"type":"Microsoft.Storage/Blob","properties":{"container":"old","pathPattern":"p"}}}`

	for name, tc := range map[string]struct{ patch, want string }{
		"nested": {
			`{"datasource":{"properties":{"container":"new"}}}`,
			`{"type":"Stream","serialization":{"type":"Json"},` +
				`"datasource":{"type":"Microsoft.Storage/Blob","properties":{"container":"new","pathPattern":"p"}}}`,
		},
		"null":          {`{"type":null,"datasource":{"properties":{"container":null}}}`, stored},
		"no properties": {`null`, stored},
		"other type": {
			`{"datasource":{"type":"Microsoft.EventHub/EventHub","properties":{"eventHubName":"eh"}}}`,
			`{"type":"Stream","serialization":{"type":"Json"},` +
				`"datasource":{"type":"Microsoft.EventHub/EventHub","properties":{"eventHubName":"eh"}}}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv := newServer(t)
			createJob(t, srv)

			in1 := jobBase + "job1/inputs/in1" + apiVer

			if code, raw := do(t, srv, http.MethodPut, in1, `{"properties":`+stored+`}`); code != http.StatusCreated {
				t.Fatalf("create input = %d, %s", code, raw)
			}

			if code, raw := do(t, srv, http.MethodPatch, in1, `{"properties":`+tc.patch+`}`); code != http.StatusOK {
				t.Fatalf("patch input = %d, %s", code, raw)
			}

			_, raw := do(t, srv, http.MethodGet, in1, "")
			got := props(decode(t, raw))
			delete(got, "etag")

			if want := decode(t, []byte(tc.want)); !reflect.DeepEqual(got, want) {
				t.Errorf("properties after PATCH = %v, want %v", got, want)
			}
		})
	}
}
