package gcp_test

import (
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/gcp"
	assetdriver "github.com/stackshy/cloudemu/v2/services/cloudasset/driver"
	rundriver "github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	fndriver "github.com/stackshy/cloudemu/v2/services/serverless/driver"
	sndriver "github.com/stackshy/cloudemu/v2/services/servicenetworking/driver"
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

	const network = "projects/p/global/networks/n"
	if _, err := p.ServiceNetworking.Connect(t.Context(), sndriver.ConnectionConfig{
		Service: "servicenetworking.googleapis.com", Network: network,
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := p.CloudAsset.ExportAssets(t.Context(), &assetdriver.ExportRequest{Parent: "projects/p"}); err != nil {
		t.Fatal(err)
	}

	for service, target := range map[string]string{
		assetdriver.OperationService:      "projects/p",
		sndriver.OperationService:         network,
		rundriver.OperationService:        parent + "/services/web",
		fndriver.FunctionOperationService: parent + "/functions/f",
	} {
		ops, err := p.Operations.ListOperations(t.Context(), "projects/p", opdriver.Filter{Service: service, ParentPrefix: true})
		if err != nil || len(ops) != 1 || ops[0].Target != target || ops[0].Kind != opdriver.KindLRO {
			t.Errorf("%s operations = %+v, %v; want one on %s", service, ops, err, target)
		}
	}
}
