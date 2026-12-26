package gcp_test

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/gcp"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	rundriver "github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	fndriver "github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// TestFactoryBuildsOperations: the factory gives the registry the provider's
// clock, and its records are read through the operations API.
func TestFactoryBuildsOperations(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC))
	p := gcp.New(config.WithClock(clock))

	const (
		parent = "projects/p/locations/l"
		name   = parent + "/operations/op-1"
	)

	if _, err := p.Operations.Record(opdriver.Start{Name: name, Kind: opdriver.KindLRO, Parent: parent}); err != nil {
		t.Fatal(err)
	}

	op, err := p.Operations.GetOperation(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}

	if !op.Created.Equal(clock.Now()) {
		t.Errorf("Created = %v, want the provider clock's %v", op.Created, clock.Now())
	}
}

// TestFactoryRecordsMarkedOperations: a marked method called through the
// factory's API leaves its record.
func TestFactoryRecordsMarkedOperations(t *testing.T) {
	const parent = "projects/p/locations/us-central1"

	p := gcp.New(config.WithContainerEngine(nil))

	if _, err := p.CloudRun.CreateService(t.Context(), rundriver.ServiceConfig{
		Name: "web", Project: "p", Location: "us-central1", Containers: []rundriver.Container{{Image: "img"}},
	}); err != nil {
		t.Fatal(err)
	}

	if err := p.CloudFunctions.WriteFunctionDocument(t.Context(), fndriver.FunctionDocumentWrite{
		Generation: fndriver.FunctionGen2, Name: parent + "/functions/f", Verb: "create", Document: []byte(`{}`),
	}); err != nil {
		t.Fatal(err)
	}

	for service, target := range map[string]string{
		rundriver.OperationService:        parent + "/services/web",
		fndriver.FunctionOperationService: parent + "/functions/f",
	} {
		ops, err := p.Operations.ListOperations(t.Context(), parent, opdriver.Filter{Service: service})
		if err != nil || len(ops) != 1 || ops[0].Target != target || ops[0].Kind != opdriver.KindLRO {
			t.Errorf("%s operations = %+v, %v; want one on %s", service, ops, err, target)
		}
	}
}

// TestGCPOperationCapPerParent: the registry keeps the newest 1,000 operations
// of a parent, so a poll of the one before them is 404.
func TestGCPOperationCapPerParent(t *testing.T) {
	const (
		parent = "projects/p/locations/l"
		limit  = 1000
	)

	clock := config.NewFakeClock(time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC))
	p := gcp.New(config.WithClock(clock))
	srv := gcpserver.NewFromProvider(p)

	record := func(parent string, n int) string {
		name := parent + "/operations/op-" + strconv.Itoa(n)
		if _, err := p.Operations.Record(opdriver.Start{Name: name, Kind: opdriver.KindLRO, Parent: parent}); err != nil {
			t.Fatal(err)
		}

		clock.Advance(time.Second)

		return name
	}
	poll := func(name string, want int) {
		t.Helper()

		w := httptest.NewRecorder()
		srv.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/"+name, http.NoBody))

		if w.Code != want {
			t.Errorf("GET %s = %d %s, want %d", name, w.Code, w.Body, want)
		}
	}

	other := record("projects/p/locations/other", 1)

	first := record(parent, 1)
	for n := 2; n <= limit; n++ {
		record(parent, n)
	}

	poll(first, http.StatusOK)

	last := record(parent, limit+1)

	poll(first, http.StatusNotFound)
	poll(parent+"/operations/op-2", http.StatusOK)
	poll(last, http.StatusOK)
	poll(other, http.StatusOK)
}
