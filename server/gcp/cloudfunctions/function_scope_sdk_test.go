package cloudfunctions_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	cloudfunctions "google.golang.org/api/cloudfunctions/v1"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/persist"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

const (
	westParent  = "projects/demo/locations/europe-west1"
	otherParent = "projects/otherproj/locations/us-central1"
)

func httpFunction(name string) *cloudfunctions.CloudFunction {
	return &cloudfunctions.CloudFunction{
		SourceRepository: gen1Source(),
		Name:             name, Runtime: "nodejs22", EntryPoint: "h", HttpsTrigger: &cloudfunctions.HttpsTrigger{},
	}
}

// TestSDKGen1FunctionsAreScopedToProjectAndLocation checks that one function id
// names another function in another project or location, for every v1 method.
func TestSDKGen1FunctionsAreScopedToProjectAndLocation(t *testing.T) {
	cloud := cloudemu.NewGCP()
	_, _, ts := serveFunctionsAndRun(t, cloud)
	fns := v1Client(t, ts.URL).Projects.Locations.Functions
	parents := []string{runParent, westParent, otherParent}

	for _, parent := range parents {
		name := parent + "/functions/fn"

		fn := httpFunction(name)
		fn.Description = parent

		if _, err := fns.Create(parent, fn).Do(); err != nil {
			t.Fatalf("create in %s: %v", parent, err)
		}

		cloud.CloudFunctions.RegisterHandler(name, func(context.Context, []byte) ([]byte, error) { return []byte(parent), nil })
	}

	_, err := fns.Create(westParent, httpFunction(westParent+"/functions/fn")).Do()
	wantAPIError(t, err, http.StatusConflict)

	for _, parent := range parents {
		got, err := fns.Get(parent + "/functions/fn").Do()
		if err != nil || got.Name != parent+"/functions/fn" || got.Description != parent {
			t.Errorf("get in %s = %+v, %v", parent, got, err)
		}

		out, err := fns.Call(parent+"/functions/fn", &cloudfunctions.CallFunctionRequest{Data: "{}"}).Do()
		if err != nil || out.Result != parent {
			t.Errorf("call in %s = %+v, %v", parent, out, err)
		}
	}

	all, err := fns.List("projects/demo/locations/-").Do()
	if err != nil || len(all.Functions) != 2 || all.Functions[0].Name != westParent+"/functions/fn" ||
		all.Functions[1].Name != runParent+"/functions/fn" {
		t.Errorf("list across locations = %+v, %v", all, err)
	}

	missing := "projects/otherproj/locations/asia-east1/functions/fn"

	for method, call := range map[string]func() error{
		"get":    func() error { _, err := fns.Get(missing).Do(); return err },
		"delete": func() error { _, err := fns.Delete(missing).Do(); return err },
		"call":   func() error { _, err := fns.Call(missing, &cloudfunctions.CallFunctionRequest{}).Do(); return err },
		"patch": func() error {
			_, err := fns.Patch(missing, httpFunction(missing)).UpdateMask("runtime").Do()
			return err
		},
		"getIamPolicy": func() error {
			_, err := fns.GetIamPolicy(missing).Do()
			return err
		},
		"setIamPolicy": func() error {
			_, err := fns.SetIamPolicy(missing, &cloudfunctions.SetIamPolicyRequest{Policy: &cloudfunctions.Policy{}}).Do()
			return err
		},
		"testIamPermissions": func() error {
			_, err := fns.TestIamPermissions(missing, &cloudfunctions.TestIamPermissionsRequest{}).Do()
			return err
		},
	} {
		t.Run(method, func(t *testing.T) { wantAPIError(t, call(), http.StatusNotFound) })
	}

	if _, err := fns.Patch(westParent+"/functions/fn", &cloudfunctions.CloudFunction{Runtime: "python312"}).
		UpdateMask("runtime").Do(); err != nil {
		t.Fatalf("patch: %v", err)
	}

	if got, err := fns.Get(runParent + "/functions/fn").Do(); err != nil || got.Runtime != "nodejs22" {
		t.Errorf("the other location's function after a patch = %+v, %v", got, err)
	}

	if _, err := fns.Delete(westParent + "/functions/fn").Do(); err != nil {
		t.Fatalf("delete: %v", err)
	}

	if _, err := fns.Get(runParent + "/functions/fn").Do(); err != nil {
		t.Errorf("the other location's function after a delete: %v", err)
	}
}

// TestSDKGen2FunctionsAreScopedToProjectAndLocation is the 2nd gen counterpart.
// Both generations share the names of a location.
func TestSDKGen2FunctionsAreScopedToProjectAndLocation(t *testing.T) {
	cloud := cloudemu.NewGCP()
	v2, runs, ts := serveFunctionsAndRun(t, cloud)
	v1 := v1Client(t, ts.URL).Projects.Locations.Functions
	fns := v2.Projects.Locations.Functions

	for _, parent := range []string{runParent, westParent} {
		if _, err := fns.Create(parent, gen2Body()).FunctionId("fn").Do(); err != nil {
			t.Fatalf("create in %s: %v", parent, err)
		}
	}

	_, err := v1.Create(runParent, httpFunction(runParent+"/functions/fn")).Do()
	wantAPIError(t, err, http.StatusConflict)

	if _, err := v1.Create(otherParent, httpFunction(otherParent+"/functions/fn")).Do(); err != nil {
		t.Fatalf("1st gen function of the same id in another project: %v", err)
	}

	for _, name := range []string{
		runParent + "/functions/fn", "projects/demo/locations/asia-east1/functions/fn", "projects/none/locations/asia-east1/functions/fn",
	} {
		_, err := v1.Get(name).Do()
		wantAPIError(t, err, http.StatusNotFound)
	}

	got, err := fns.Get(westParent + "/functions/fn").Do()
	if err != nil {
		t.Fatalf("get in %s: %v", westParent, err)
	}

	cloud.CloudFunctions.RegisterHandler(westParent+"/functions/fn", func(context.Context, []byte) ([]byte, error) {
		return []byte("west"), nil
	})

	if out := callURL(t, ts, got.ServiceConfig.Uri); out != "west" {
		t.Errorf("request to the uri of the west function = %q", out)
	}

	if _, err := fns.Patch(westParent+"/functions/fn", got).UpdateMask("description").Do(); err != nil {
		t.Errorf("patch: %v", err)
	}

	if _, err := fns.Delete(westParent + "/functions/fn").Do(); err != nil {
		t.Fatalf("delete: %v", err)
	}

	if _, err := fns.Get(runParent + "/functions/fn").Do(); err != nil {
		t.Errorf("the other location's function after a delete: %v", err)
	}

	if _, err := runs.Projects.Locations.Services.Get(runParent + "/services/fn").Do(); err != nil {
		t.Errorf("the other location's service after a delete: %v", err)
	}
}

// callURL sends a request to the address of a function on ts.
func callURL(t *testing.T, ts *httptest.Server, uri string) string {
	t.Helper()

	req, err := http.NewRequest(http.MethodPost, ts.URL, strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}

	req.Host = strings.TrimPrefix(uri, "https://")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("call %s: %v", uri, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}

	return string(body)
}

// TestEventsReachTheFunctionOfTheirTrigger checks that of two functions with one
// id, only the one whose trigger names the topic runs.
func TestEventsReachTheFunctionOfTheirTrigger(t *testing.T) {
	cloud := cloudemu.NewGCP()
	ts := httptest.NewServer(gcpserver.NewFromProvider(cloud))
	t.Cleanup(ts.Close)

	fns := v1Client(t, ts.URL).Projects.Locations.Functions

	var ran []string

	for parent, topic := range map[string]string{runParent: "here", westParent: "there"} {
		name := parent + "/functions/fn"

		if _, err := fns.Create(parent, &cloudfunctions.CloudFunction{
			SourceRepository: gen1Source(),
			Name:             name, Runtime: "nodejs22", EntryPoint: "h",
			EventTrigger: &cloudfunctions.EventTrigger{
				EventType: "google.pubsub.topic.publish", Resource: "projects/demo/topics/" + topic,
			},
		}).Do(); err != nil {
			t.Fatalf("create: %v", err)
		}

		cloud.CloudFunctions.RegisterHandler(name, func(context.Context, []byte) ([]byte, error) {
			ran = append(ran, name)
			return nil, nil
		})
	}

	topic := ts.URL + "/v1/projects/demo/topics/there"
	if code, reply := send(t, http.MethodPut, topic, "{}"); code != http.StatusOK {
		t.Fatalf("create topic = %d %s", code, reply)
	}

	if code, reply := send(t, http.MethodPost, topic+":publish", `{"messages":[{"data":"aGk="}]}`); code != http.StatusOK {
		t.Fatalf("publish = %d %s", code, reply)
	}

	if want := []string{westParent + "/functions/fn"}; !slices.Equal(ran, want) {
		t.Errorf("ran = %v, want %v", ran, want)
	}
}

// TestScopedFunctionsSurviveRestore checks both a snapshot of same-named
// functions and one written when functions were keyed by their id alone.
func TestScopedFunctionsSurviveRestore(t *testing.T) {
	ctx := context.Background()
	src := cloudemu.NewGCP()
	_, _, ts := serveFunctionsAndRun(t, src)
	fns := v1Client(t, ts.URL).Projects.Locations.Functions

	for _, parent := range []string{runParent, westParent} {
		if _, err := fns.Create(parent, httpFunction(parent+"/functions/fn")).Do(); err != nil {
			t.Fatalf("create in %s: %v", parent, err)
		}
	}

	snap, err := persist.ExportAll(ctx, map[string]persist.Services{"gcp": src.SnapshotServices()}, persist.Options{})
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	dst := cloudemu.NewGCP()
	if err := persist.RestoreAll(ctx, &snap, map[string]persist.Services{"gcp": dst.SnapshotServices()}); err != nil {
		t.Fatalf("restore: %v", err)
	}

	_, _, ts = serveFunctionsAndRun(t, dst)

	list, err := v1Client(t, ts.URL).Projects.Locations.Functions.List("projects/demo/locations/-").Do()
	if err != nil || len(list.Functions) != 2 {
		t.Fatalf("list after restore = %+v, %v", list, err)
	}

	old := cloudemu.NewGCP()

	state, err := json.Marshal(map[string]any{
		"funcs": map[string]any{"fn": map[string]any{
			"info": map[string]any{"Name": "fn", "ARN": "projects/mock-project/functions/fn", "Runtime": "nodejs22"},
		}},
		"documents": json.RawMessage(legacyDocuments(t, westParent+"/functions/fn")),
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := old.CloudFunctions.Restore(ctx, state); err != nil {
		t.Fatalf("restore of an old snapshot: %v", err)
	}

	_, _, ts = serveFunctionsAndRun(t, old)
	fns = v1Client(t, ts.URL).Projects.Locations.Functions

	got, err := fns.Get(westParent + "/functions/fn").Do()
	if err != nil || got.Runtime != "nodejs22" || got.Description != "kept" {
		t.Errorf("function of an old snapshot = %+v, %v", got, err)
	}

	_, err = fns.Get(runParent + "/functions/fn").Do()
	wantAPIError(t, err, http.StatusNotFound)
}

// legacyDocuments is the document part of a snapshot holding the metadata of
// one 1st gen function.
func legacyDocuments(t *testing.T, name string) []byte {
	t.Helper()

	cloud := cloudemu.NewGCP()
	cloud.CloudFunctions.PutDocument("gen1/"+name, json.RawMessage(`{"name":"`+name+`","description":"kept"}`))

	raw, err := cloud.CloudFunctions.Snapshot(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}

	var snap struct {
		Documents json.RawMessage `json:"documents"`
	}
	if err := json.Unmarshal(raw, &snap); err != nil || !strings.Contains(string(snap.Documents), name) {
		t.Fatalf("documents = %s, %v", snap.Documents, err)
	}

	return snap.Documents
}
