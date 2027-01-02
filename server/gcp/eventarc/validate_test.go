package eventarc_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	eventarc "google.golang.org/api/eventarc/v1"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpprovider "github.com/stackshy/cloudemu/v2/providers/gcp"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	crdriver "github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
	sdrv "github.com/stackshy/cloudemu/v2/services/serverless/driver"
	wfdriver "github.com/stackshy/cloudemu/v2/services/workflows/driver"
)

// newFullEventarcService boots a server with Eventarc, Cloud Functions and
// Cloud Run all wired (mirroring DriversFrom / the standalone binary), so
// destination-existence validation is exercised end-to-end.
func newFullEventarcService(t *testing.T) (*eventarc.Service, *gcpprovider.Provider) {
	t.Helper()

	cloud := cloudemu.NewGCP(config.WithGCPProjects(testProject))
	srv := gcpserver.New(gcpserver.DriversFrom(cloud))

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	svc, err := eventarc.NewService(context.Background(),
		option.WithEndpoint(ts.URL),
		option.WithoutAuthentication(),
	)
	if err != nil {
		t.Fatalf("eventarc.NewService: %v", err)
	}

	return svc, cloud
}

func wantGoogleAPIError(t *testing.T, err error, code int, contains string) {
	t.Helper()

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) || gerr.Code != code {
		t.Fatalf("got %v, want a %d googleapi.Error", err, code)
	}

	if contains != "" && !strings.Contains(gerr.Message, contains) {
		t.Fatalf("error message = %q, want it to contain %q", gerr.Message, contains)
	}
}

// TestSDKEventarcMissingTypeFilter: an eventFilters set with no "type" filter
// is a 400 INVALID_ARGUMENT, mirroring real Eventarc's admission check.
func TestSDKEventarcMissingTypeFilter(t *testing.T) {
	svc := newEventarcService(t)
	ctx := context.Background()

	trigger := &eventarc.Trigger{
		EventFilters: []*eventarc.EventFilter{{Attribute: "source", Value: "my.app"}},
		Destination:  &eventarc.Destination{CloudRun: &eventarc.CloudRun{Service: "svc"}},
	}

	_, err := svc.Projects.Locations.Triggers.Create(parent(), trigger).TriggerId("no-type").Context(ctx).Do()
	wantGoogleAPIError(t, err, 400, "type")
}

// TestSDKEventarcUncatalogedEventTypeAccepted: Eventarc's event-type catalog
// is open-ended: Firebase events, future Google-added types, and (for
// channel/third-party triggers) arbitrary provider-defined strings with no
// fixed Google list. A well-formed "type" filter naming a type CloudEmu
// doesn't special-case must be accepted, not rejected as "unknown"; rejecting
// it would false-reject real Terraform/SDK configs.
func TestSDKEventarcUncatalogedEventTypeAccepted(t *testing.T) {
	svc := newEventarcService(t)
	ctx := context.Background()

	trigger := &eventarc.Trigger{
		EventFilters: []*eventarc.EventFilter{{Attribute: "type", Value: "google.firebase.auth.user.v1.created"}},
		Destination:  &eventarc.Destination{CloudRun: &eventarc.CloudRun{Service: "svc"}},
	}

	if _, err := svc.Projects.Locations.Triggers.Create(parent(), trigger).
		TriggerId("uncataloged-type").Context(ctx).Do(); err != nil {
		t.Fatalf("Create with an uncataloged-but-well-formed event type: %v", err)
	}
}

// TestSDKEventarcAuditLogRequiresServiceAndMethod: an audit-log trigger
// (google.cloud.audit.log.v1.written) is rejected unless it also carries
// serviceName and methodName filters pinning it to one API method; with both
// present, it is created successfully.
func TestSDKEventarcAuditLogRequiresServiceAndMethod(t *testing.T) {
	svc := newEventarcService(t)
	ctx := context.Background()

	dest := &eventarc.Destination{CloudRun: &eventarc.CloudRun{Service: "svc"}}

	cases := []struct {
		name    string
		filters []*eventarc.EventFilter
		wantErr bool
	}{
		{
			name:    "missing both",
			filters: []*eventarc.EventFilter{{Attribute: "type", Value: "google.cloud.audit.log.v1.written"}},
			wantErr: true,
		},
		{
			name: "missing methodName",
			filters: []*eventarc.EventFilter{
				{Attribute: "type", Value: "google.cloud.audit.log.v1.written"},
				{Attribute: "serviceName", Value: "storage.googleapis.com"},
			},
			wantErr: true,
		},
		{
			name: "both present",
			filters: []*eventarc.EventFilter{
				{Attribute: "type", Value: "google.cloud.audit.log.v1.written"},
				{Attribute: "serviceName", Value: "storage.googleapis.com"},
				{Attribute: "methodName", Value: "storage.objects.create"},
			},
			wantErr: false,
		},
	}

	for i, c := range cases {
		trigger := &eventarc.Trigger{EventFilters: c.filters, Destination: dest}

		_, err := svc.Projects.Locations.Triggers.Create(parent(), trigger).
			TriggerId("audit-" + string(rune('a'+i))).Context(ctx).Do()

		if c.wantErr {
			wantGoogleAPIError(t, err, 400, "")
		} else if err != nil {
			t.Fatalf("%s: Create: %v", c.name, err)
		}
	}
}

// TestSDKEventarcDestinationCloudRunNotFound: a trigger routing to a Cloud
// Run service that doesn't exist is a 404 NOT_FOUND, not a silently-stored
// dead route; once the service exists, the identical Create succeeds.
func TestSDKEventarcDestinationCloudRunNotFound(t *testing.T) {
	svc, cloud := newFullEventarcService(t)
	ctx := context.Background()

	trigger := &eventarc.Trigger{
		EventFilters: []*eventarc.EventFilter{{Attribute: "type", Value: "google.cloud.storage.object.v1.finalized"}, {Attribute: "bucket", Value: "b"}},
		Destination:  &eventarc.Destination{CloudRun: &eventarc.CloudRun{Service: "ghost-run", Region: testLocation}},
	}

	_, err := svc.Projects.Locations.Triggers.Create(parent(), trigger).TriggerId("dest-run").Context(ctx).Do()
	wantGoogleAPIError(t, err, 404, "ghost-run")

	if _, err := cloud.CloudRun.CreateService(ctx, crdriver.ServiceConfig{
		Name: "ghost-run", Project: testProject, Location: testLocation,
		Containers: []crdriver.Container{{Image: "us-docker.pkg.dev/cloudrun/container/hello"}},
	}); err != nil {
		t.Fatalf("CloudRun.CreateService: %v", err)
	}

	if _, err := svc.Projects.Locations.Triggers.Create(parent(), trigger).TriggerId("dest-run").Context(ctx).Do(); err != nil {
		t.Fatalf("Create after the destination exists: %v", err)
	}
}

// TestSDKEventarcDestinationCloudFunctionNotFound is the Cloud Function analog
// of TestSDKEventarcDestinationCloudRunNotFound.
func TestSDKEventarcDestinationCloudFunctionNotFound(t *testing.T) {
	svc, cloud := newFullEventarcService(t)
	ctx := context.Background()

	trigger := &eventarc.Trigger{
		EventFilters: []*eventarc.EventFilter{{Attribute: "type", Value: "google.cloud.storage.object.v1.finalized"}, {Attribute: "bucket", Value: "b"}},
		Destination:  &eventarc.Destination{CloudFunction: "ghost-fn"},
	}

	_, err := svc.Projects.Locations.Triggers.Create(parent(), trigger).TriggerId("dest-fn").Context(ctx).Do()
	wantGoogleAPIError(t, err, 404, "ghost-fn")

	if _, err := cloud.CloudFunctions.CreateFunction(ctx, sdrv.FunctionConfig{Name: "ghost-fn", Runtime: "go121"}); err != nil {
		t.Fatalf("CloudFunctions.CreateFunction: %v", err)
	}

	if _, err := svc.Projects.Locations.Triggers.Create(parent(), trigger).TriggerId("dest-fn").Context(ctx).Do(); err != nil {
		t.Fatalf("Create after the destination exists: %v", err)
	}
}

// TestSDKEventarcPatchValidation: patching eventFilters or destination goes
// through the same validation as Create: a well-formed but uncataloged
// event type is accepted (and takes effect), while a patch routing to a
// destination that doesn't exist is rejected and leaves the stored trigger
// unchanged.
func TestSDKEventarcPatchValidation(t *testing.T) {
	svc, cloud := newFullEventarcService(t)
	ctx := context.Background()

	if _, err := cloud.CloudRun.CreateService(ctx, crdriver.ServiceConfig{
		Name: "live", Project: testProject, Location: testLocation,
		Containers: []crdriver.Container{{Image: "us-docker.pkg.dev/cloudrun/container/hello"}},
	}); err != nil {
		t.Fatalf("CloudRun.CreateService: %v", err)
	}

	trigger := &eventarc.Trigger{
		EventFilters: []*eventarc.EventFilter{{Attribute: "type", Value: "google.cloud.storage.object.v1.finalized"}, {Attribute: "bucket", Value: "b"}},
		Destination:  &eventarc.Destination{CloudRun: &eventarc.CloudRun{Service: "live", Region: testLocation}},
	}

	if _, err := svc.Projects.Locations.Triggers.Create(parent(), trigger).
		TriggerId("patch-validate").Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	name := parent() + "/triggers/patch-validate"

	// A patch naming a well-formed but uncataloged event type is accepted,
	// not rejected as "unknown". Eventarc's event-type space is open-ended.
	uncataloged := &eventarc.Trigger{
		EventFilters: []*eventarc.EventFilter{{Attribute: "type", Value: "example.provider.event.v1"}},
	}

	if _, err := svc.Projects.Locations.Triggers.Patch(name, uncataloged).
		UpdateMask("eventFilters").Context(ctx).Do(); err != nil {
		t.Fatalf("Patch(uncataloged type): %v", err)
	}

	afterFilters, err := svc.Projects.Locations.Triggers.Get(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get (after eventFilters patch): %v", err)
	}

	if len(afterFilters.EventFilters) != 1 || afterFilters.EventFilters[0].Value != "example.provider.event.v1" {
		t.Fatalf("eventFilters = %+v, want the uncataloged type to have taken effect", afterFilters.EventFilters)
	}

	// A patch routing to a nonexistent Cloud Run service is rejected.
	badDest := &eventarc.Trigger{
		Destination: &eventarc.Destination{CloudRun: &eventarc.CloudRun{Service: "ghost", Region: testLocation}},
	}

	_, err = svc.Projects.Locations.Triggers.Patch(name, badDest).
		UpdateMask("destination").Context(ctx).Do()
	wantGoogleAPIError(t, err, 404, "")

	// The rejected destination patch left the trigger's destination as created.
	got, err := svc.Projects.Locations.Triggers.Get(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.Destination == nil || got.Destination.CloudRun == nil || got.Destination.CloudRun.Service != "live" {
		t.Fatalf("destination = %+v, want the original service \"live\" unchanged", got.Destination)
	}
}

func TestSDKEventarcDestinationWorkflow(t *testing.T) {
	svc, cloud := newFullEventarcService(t)
	ctx := context.Background()
	wf := parent() + "/workflows/wf"

	trigger := &eventarc.Trigger{
		EventFilters: []*eventarc.EventFilter{{Attribute: "type", Value: "google.cloud.storage.object.v1.finalized"}, {Attribute: "bucket", Value: "b"}},
		Destination:  &eventarc.Destination{Workflow: wf},
	}

	_, err := svc.Projects.Locations.Triggers.Create(parent(), trigger).TriggerId("dest-wf").Context(ctx).Do()
	wantGoogleAPIError(t, err, 404, wf)

	if _, _, err := cloud.Workflows.CreateWorkflow(ctx, &wfdriver.Config{
		Project: testProject, Location: testLocation, ID: "wf",
		Fields: map[string]json.RawMessage{"sourceContents": json.RawMessage(`"main:\n  steps: []"`)},
	}); err != nil {
		t.Fatalf("CreateWorkflow: %v", err)
	}

	if _, err := svc.Projects.Locations.Triggers.Create(parent(), trigger).TriggerId("dest-wf").Context(ctx).Do(); err != nil {
		t.Fatalf("Create after the workflow exists: %v", err)
	}

	trigger.Destination.Workflow = "wf"
	_, err = svc.Projects.Locations.Triggers.Create(parent(), trigger).TriggerId("dest-wf-short").Context(ctx).Do()
	wantGoogleAPIError(t, err, 400, "destination.workflow")
}

func TestSDKEventarcFilterOperator(t *testing.T) {
	svc := newEventarcService(t)
	ctx := context.Background()
	dest := &eventarc.Destination{CloudRun: &eventarc.CloudRun{Service: "svc"}}

	for _, filters := range [][]*eventarc.EventFilter{
		{{Attribute: "type", Value: "t", Operator: "match-path-pattern"}},
		{{Attribute: "type", Value: "t"}, {Attribute: "document", Value: "users/*", Operator: "prefix"}},
	} {
		_, err := svc.Projects.Locations.Triggers.Create(parent(), &eventarc.Trigger{EventFilters: filters, Destination: dest}).
			TriggerId("op").Context(ctx).Do()
		wantGoogleAPIError(t, err, 400, "operator")
	}

	if _, err := svc.Projects.Locations.Triggers.Create(parent(), &eventarc.Trigger{
		EventFilters: []*eventarc.EventFilter{
			{Attribute: "type", Value: "google.cloud.firestore.document.v1.written"},
			{Attribute: "database", Value: "(default)"},
			{Attribute: "document", Value: "users/{id}", Operator: "match-path-pattern"},
		},
		Destination: dest,
	}).TriggerId("op").Context(ctx).Do(); err != nil {
		t.Fatalf("Create with a path pattern: %v", err)
	}
}
