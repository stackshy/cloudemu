package cloudrun_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func servicesURL(base string) string {
	return base + "/v2/projects/" + project + "/locations/" + location + "/services"
}

// numericEnumServiceBody mirrors what the Cloud Run v2 GAPIC REST client
// (cloud.google.com/go/run/apiv2) puts on the wire: every enum field is a raw
// integer (protojson UseEnumNumbers), not its canonical name.
func numericEnumServiceBody() map[string]any {
	return map[string]any{
		"ingress":     1, // INGRESS_TRAFFIC_ALL
		"launchStage": 4, // GA
		"template": map[string]any{
			"executionEnvironment": 2,                           // EXECUTION_ENVIRONMENT_GEN2
			"vpcAccess":            map[string]any{"egress": 1}, // ALL_TRAFFIC
			"containers":           []map[string]any{{"image": "busybox"}},
		},
		"traffic": []map[string]any{{"type": 1, "percent": 100}}, // ..._LATEST
	}
}

// TestCreateServiceAcceptsNumericEnums proves the wire handler decodes the
// integer enum values the GAPIC v2 REST client sends and echoes them back as
// the canonical names every string client (Terraform, gcloud) expects.
func TestCreateServiceAcceptsNumericEnums(t *testing.T) {
	srv := newServer(t, nil)

	createOp := postJSON(t, servicesURL(srv.URL)+"?serviceId=enum-svc", numericEnumServiceBody())
	if done, _ := createOp["done"].(bool); !done {
		t.Fatalf("create op not done (numeric enums rejected?): %+v", createOp)
	}

	got, code := getJSON(t, servicesURL(srv.URL)+"/enum-svc")
	if code != http.StatusOK {
		t.Fatalf("get service code = %d body = %+v", code, got)
	}

	if got["ingress"] != "INGRESS_TRAFFIC_ALL" {
		t.Errorf("ingress = %v, want INGRESS_TRAFFIC_ALL", got["ingress"])
	}

	if got["launchStage"] != "GA" {
		t.Errorf("launchStage = %v, want GA", got["launchStage"])
	}

	tmpl, _ := got["template"].(map[string]any)
	if tmpl["executionEnvironment"] != "EXECUTION_ENVIRONMENT_GEN2" {
		t.Errorf("executionEnvironment = %v, want EXECUTION_ENVIRONMENT_GEN2", tmpl["executionEnvironment"])
	}

	vpc, _ := tmpl["vpcAccess"].(map[string]any)
	if vpc["egress"] != "ALL_TRAFFIC" {
		t.Errorf("vpcAccess.egress = %v, want ALL_TRAFFIC", vpc["egress"])
	}

	traffic, _ := got["traffic"].([]any)
	if len(traffic) != 1 {
		t.Fatalf("traffic len = %d, want 1", len(traffic))
	}

	t0, _ := traffic[0].(map[string]any)
	if t0["type"] != "TRAFFIC_TARGET_ALLOCATION_TYPE_LATEST" {
		t.Errorf("traffic[0].type = %v, want ..._LATEST", t0["type"])
	}
}

// TestUpdateServiceAcceptsNumericEnums proves the full-object round-trip the
// GAPIC client performs on UpdateService, which re-sends every field it read,
// including output-only enums (terminalCondition.state, trafficStatuses.type),
// decodes without a 400.
func TestUpdateServiceAcceptsNumericEnums(t *testing.T) {
	srv := newServer(t, nil)

	postJSON(t, servicesURL(srv.URL)+"?serviceId=enum-svc", numericEnumServiceBody())

	// A body carrying numeric output-only enums, as the client echoes on update.
	patch := map[string]any{
		"ingress":           1,
		"launchStage":       4,
		"terminalCondition": map[string]any{"type": "Ready", "state": 4}, // CONDITION_SUCCEEDED
		"trafficStatuses":   []map[string]any{{"type": 1, "percent": 100}},
		"template": map[string]any{
			"executionEnvironment": 1, // GEN1
			"containers":           []map[string]any{{"image": "busybox:v2"}},
		},
	}

	req, _ := http.NewRequest(http.MethodPatch, servicesURL(srv.URL)+"/enum-svc", encodeBody(t, patch))
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PATCH: %v", err)
	}

	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update code = %d, want 200 (numeric enums rejected?)", resp.StatusCode)
	}

	got, _ := getJSON(t, servicesURL(srv.URL)+"/enum-svc")
	tmpl, _ := got["template"].(map[string]any)
	if tmpl["executionEnvironment"] != "EXECUTION_ENVIRONMENT_GEN1" {
		t.Errorf("executionEnvironment after update = %v, want GEN1", tmpl["executionEnvironment"])
	}
}

// TestDeleteServiceReturnsDeletedResource proves the delete LRO inlines the
// removed Service in its response, as real Cloud Run does and the GAPIC
// DeleteServiceOperation.Wait requires.
func TestDeleteServiceReturnsDeletedResource(t *testing.T) {
	srv := newServer(t, nil)

	postJSON(t, servicesURL(srv.URL)+"?serviceId=del-svc",
		map[string]any{"template": map[string]any{"containers": []map[string]any{{"image": "busybox"}}}})

	req, _ := http.NewRequest(http.MethodDelete, servicesURL(srv.URL)+"/del-svc", nil)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("DELETE: %v", err)
	}

	delOp := decode(t, resp)
	if done, _ := delOp["done"].(bool); !done {
		t.Fatalf("delete op not done: %+v", delOp)
	}

	respObj, _ := delOp["response"].(map[string]any)
	if respObj["@type"] != "type.googleapis.com/google.cloud.run.v2.Service" {
		t.Fatalf("delete response @type = %v, want Service", respObj["@type"])
	}

	wantName := "projects/" + project + "/locations/" + location + "/services/del-svc"
	if respObj["name"] != wantName {
		t.Errorf("deleted service name = %v, want %v", respObj["name"], wantName)
	}
}

// TestSuccessConditionOmitsReason proves a successful terminalCondition carries
// no reason. Real Cloud Run leaves reason unset on CONDITION_SUCCEEDED (reason
// is a typed enum, and no value names "Ready").
func TestSuccessConditionOmitsReason(t *testing.T) {
	srv := newServer(t, nil)

	postJSON(t, servicesURL(srv.URL)+"?serviceId=cond-svc",
		map[string]any{"template": map[string]any{"containers": []map[string]any{{"image": "busybox"}}}})

	got, _ := getJSON(t, servicesURL(srv.URL)+"/cond-svc")

	tc, _ := got["terminalCondition"].(map[string]any)
	if tc["state"] != "CONDITION_SUCCEEDED" {
		t.Fatalf("terminalCondition.state = %v, want CONDITION_SUCCEEDED", tc["state"])
	}

	if _, ok := tc["reason"]; ok {
		t.Errorf("terminalCondition unexpectedly carries reason = %v", tc["reason"])
	}
}

// TestInvalidEnumValuesRejected pins GCP-135: a value outside a documented enum
// is a 400 that names the field and the value, on create and on patch, and
// nothing is stored.
func TestInvalidEnumValuesRejected(t *testing.T) {
	_, url := newRunWithURL(t)
	base := url + "/v2/" + parent

	const (
		image    = `"containers":[{"image":"img"}]`
		template = `"template":{` + image + `}`
		jobTmpl  = `"template":{"template":{` + image + `}}`
	)

	for path, body := range map[string]string{
		"/services?serviceId=web": `{` + template + `}`,
		"/jobs?jobId=batch":       `{` + jobTmpl + `}`,
	} {
		if code, out := rawCall(t, http.MethodPost, base+path, body); code != http.StatusOK {
			t.Fatalf("create %s = %d %s", path, code, out)
		}
	}

	type badValue struct{ field, body string }

	services := []badValue{
		{"service.ingress", `{"ingress":"NOPE",` + template + `}`},
		{"service.launch_stage", `{"launchStage":"NOPE",` + template + `}`},
		{"service.traffic[0].type", `{"traffic":[{"type":"NOPE","percent":100}],` + template + `}`},
		{"service.template.execution_environment", `{"template":{"executionEnvironment":"NOPE",` + image + `}}`},
		{"service.template.vpc_access.egress", `{"template":{"vpcAccess":{"egress":"NOPE"},` + image + `}}`},
	}
	jobs := []badValue{
		{"job.launch_stage", `{"launchStage":"NOPE",` + jobTmpl + `}`},
		{"job.template.template.execution_environment", `{"template":{"template":{"executionEnvironment":"NOPE",` + image + `}}}`},
		{"job.template.template.vpc_access.egress", `{"template":{"template":{"vpcAccess":{"egress":"NOPE"},` + image + `}}}`},
	}

	for _, set := range []struct {
		create, item string
		values       []badValue
	}{
		{"/services?serviceId=bad", "/services/web", services},
		{"/jobs?jobId=bad", "/jobs/batch", jobs},
	} {
		for _, v := range set.values {
			for method, path := range map[string]string{http.MethodPost: set.create, http.MethodPatch: set.item} {
				code, out := rawCall(t, method, base+path, v.body)
				if code != http.StatusBadRequest || !strings.Contains(out, "Invalid value at '"+v.field+"'") ||
					!strings.Contains(out, "NOPE") {
					t.Errorf("%s %s with a bad %s = %d %s", method, path, v.field, code, out)
				}
			}
		}
	}

	for _, path := range []string{"/services/bad", "/jobs/bad"} {
		if code, _ := rawCall(t, http.MethodGet, base+path, ""); code != http.StatusNotFound {
			t.Errorf("GET %s after rejected creates = %d, want 404", path, code)
		}
	}
}

// TestUnspecifiedEnumsMeanUnset covers the UNSPECIFIED value of each enum, by
// name and by number: it is valid and reads back as the default.
func TestUnspecifiedEnumsMeanUnset(t *testing.T) {
	_, url := newRunWithURL(t)
	base := url + "/v2/" + parent

	for id, body := range map[string]string{
		"names": `{"ingress":"INGRESS_TRAFFIC_UNSPECIFIED","launchStage":"LAUNCH_STAGE_UNSPECIFIED",` +
			`"traffic":[{"type":"TRAFFIC_TARGET_ALLOCATION_TYPE_UNSPECIFIED","percent":100}],` +
			`"template":{"executionEnvironment":"EXECUTION_ENVIRONMENT_UNSPECIFIED",` +
			`"vpcAccess":{"connector":"c","egress":"VPC_EGRESS_UNSPECIFIED"},"containers":[{"image":"img"}]}}`,
		"numbers": `{"ingress":0,"launchStage":0,"traffic":[{"type":0,"percent":100}],"template":{"executionEnvironment":0,` +
			`"vpcAccess":{"connector":"c","egress":0},"containers":[{"image":"img"}]}}`,
	} {
		if code, out := rawCall(t, http.MethodPost, base+"/services?serviceId="+id, body); code != http.StatusOK {
			t.Errorf("create with unspecified %s = %d %s", id, code, out)
			continue
		}

		_, out := rawCall(t, http.MethodGet, base+"/services/"+id, "")
		if strings.Contains(out, "UNSPECIFIED") || !strings.Contains(out, `"ingress":"INGRESS_TRAFFIC_ALL"`) ||
			!strings.Contains(out, `"launchStage":"GA"`) {
			t.Errorf("service with unspecified %s = %s, want the defaults", id, out)
		}
	}
}

// TestJobLaunchStageRoundTrips checks that a job keeps the launch stage it was
// created and patched with.
func TestJobLaunchStageRoundTrips(t *testing.T) {
	svc := newRun(t, nil)
	ctx := context.Background()
	jobs := svc.Projects.Locations.Jobs

	for _, stage := range []string{"BETA", "ALPHA", ""} {
		job := jobWith(1, 0, "busybox")
		job.LaunchStage = stage

		if _, err := jobs.Patch(parent+"/jobs/batch", job).AllowMissing(true).Context(ctx).Do(); err != nil {
			t.Fatalf("patch with launch stage %q: %v", stage, err)
		}

		want := stage
		if want == "" {
			want = "GA"
		}

		if got, err := jobs.Get(parent + "/jobs/batch").Context(ctx).Do(); err != nil || got.LaunchStage != want {
			t.Errorf("launch stage = %+v err=%v, want %s", got, err, want)
		}
	}
}

// TestV1EgressAll covers the deprecated value "all" that gcloud still sends for
// --vpc-egress=all; it means all-traffic.
func TestV1EgressAll(t *testing.T) {
	v2, url := newRunWithURL(t)
	ctx := context.Background()

	svc := knSpec("img:v1")
	svc.Spec.Template.Metadata.Annotations["run.googleapis.com/vpc-access-connector"] = "c"
	svc.Spec.Template.Metadata.Annotations["run.googleapis.com/vpc-access-egress"] = "all"

	if _, err := v1Client(t, url).Namespaces.Services.Create("namespaces/"+project, svc).Context(ctx).Do(); err != nil {
		t.Fatal(err)
	}

	got, err := v2.Projects.Locations.Services.Get(parent + "/services/kn").Context(ctx).Do()
	if err != nil || got.Template.VpcAccess.Egress != "ALL_TRAFFIC" {
		t.Fatalf("service = %+v err=%v, want egress ALL_TRAFFIC", got, err)
	}
}

func TestFractionalEnumIsRefused(t *testing.T) {
	_, url := newRunWithURL(t)
	body := `{"ingress":-0.5,"template":{"containers":[{"image":"i"}]}}`

	if code, got := rawCall(t, http.MethodPost, url+"/v2/"+parent+"/services?serviceId=web", body); code != http.StatusBadRequest {
		t.Fatalf("create = %d %s, want 400", code, got)
	}
}
