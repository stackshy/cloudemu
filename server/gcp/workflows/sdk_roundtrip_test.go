package workflows_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
	workflows "google.golang.org/api/workflows/v1"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

func newSDKClient(t *testing.T) (*workflows.Service, string) {
	t.Helper()

	return newSDKClientWithClock(t, nil)
}

func newSDKClientWithClock(t *testing.T, clock *config.FakeClock) (*workflows.Service, string) {
	t.Helper()

	opts := []config.Option{}
	if clock != nil {
		opts = append(opts, config.WithClock(clock))
	}

	cloud := cloudemu.NewGCP(opts...)
	srv := gcpserver.NewFromProvider(cloud)

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	svc, err := workflows.NewService(context.Background(),
		option.WithEndpoint(ts.URL),
		option.WithoutAuthentication(),
	)
	if err != nil {
		t.Fatalf("workflows.NewService: %v", err)
	}

	return svc, "mock-project"
}

// TestSDKWorkflowLifecycle drives the real google.golang.org/api workflows client
// end to end: create (LRO must complete, not hang), get (computed fields stable),
// patch, and delete.
func TestSDKWorkflowLifecycle(t *testing.T) {
	svc, project := newSDKClient(t)
	ctx := context.Background()
	location := "us-central1"
	parent := "projects/" + project + "/locations/" + location
	name := parent + "/workflows/wf"

	want := &workflows.Workflow{
		Description:    "greeter",
		SourceContents: "main:\n  steps:\n    - a:\n        return: hi",
		ServiceAccount: "sa@mock-project.iam.gserviceaccount.com",
		CallLogLevel:   "LOG_ALL_CALLS",
		Labels:         map[string]string{"team": "platform"},
		UserEnvVars:    map[string]string{"ENV": "test"},
	}

	op, err := svc.Projects.Locations.Workflows.Create(parent, want).WorkflowId("wf").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Workflows.Create: %v", err)
	}

	if !op.Done {
		t.Fatalf("create operation not done (would hang a Terraform apply)")
	}

	polled, err := svc.Projects.Locations.Operations.Get(op.Name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Operations.Get: %v", err)
	}

	if !polled.Done {
		t.Fatalf("polled operation not done")
	}

	got, err := svc.Projects.Locations.Workflows.Get(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Workflows.Get: %v", err)
	}

	if got.Name != name || got.State != "ACTIVE" || got.RevisionId == "" {
		t.Fatalf("unexpected workflow: %+v", got)
	}

	if got.Description != want.Description || got.SourceContents != want.SourceContents ||
		got.ServiceAccount != want.ServiceAccount || got.CallLogLevel != want.CallLogLevel ||
		got.Labels["team"] != "platform" || got.UserEnvVars["ENV"] != "test" {
		t.Fatalf("body round-trip mismatch: %+v", got)
	}

	if got.CreateTime == "" || got.UpdateTime == "" || got.RevisionCreateTime == "" {
		t.Fatalf("computed timestamps missing: %+v", got)
	}

	// Second Get -> byte-stable computed fields (no Terraform drift).
	got2, err := svc.Projects.Locations.Workflows.Get(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Workflows.Get(2): %v", err)
	}

	if got2.RevisionId != got.RevisionId || got2.CreateTime != got.CreateTime ||
		got2.UpdateTime != got.UpdateTime || got2.State != got.State {
		t.Fatalf("computed fields drifted across reads: %+v vs %+v", got2, got)
	}

	// Delete completes as a done LRO.
	delOp, err := svc.Projects.Locations.Workflows.Delete(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Workflows.Delete: %v", err)
	}

	if !delOp.Done {
		t.Fatalf("delete operation not done")
	}

	if _, err := svc.Projects.Locations.Workflows.Get(name).Context(ctx).Do(); err == nil {
		t.Fatalf("Get after delete succeeded, want 404")
	}
}

// TestSDKRevisionBump proves the drift-critical behavior over the wire: a patch
// that changes only description keeps revisionId stable; a patch that changes
// sourceContents mints a new stable revisionId.
func TestSDKRevisionBump(t *testing.T) {
	svc, project := newSDKClient(t)
	ctx := context.Background()
	parent := "projects/" + project + "/locations/us-central1"
	name := parent + "/workflows/rev"

	if _, err := svc.Projects.Locations.Workflows.Create(parent, &workflows.Workflow{
		SourceContents: "SOURCE-A",
		ServiceAccount: "sa@mock-project.iam.gserviceaccount.com",
	}).WorkflowId("rev").Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	base, err := svc.Projects.Locations.Workflows.Get(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get(base): %v", err)
	}

	// Patch description only -> revisionId UNCHANGED.
	if _, err := svc.Projects.Locations.Workflows.Patch(name, &workflows.Workflow{Description: "updated"}).
		UpdateMask("description").Context(ctx).Do(); err != nil {
		t.Fatalf("Patch(description): %v", err)
	}

	afterDesc, err := svc.Projects.Locations.Workflows.Get(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get(afterDesc): %v", err)
	}

	if afterDesc.RevisionId != base.RevisionId {
		t.Fatalf("description patch bumped revisionId: %q -> %q", base.RevisionId, afterDesc.RevisionId)
	}

	if afterDesc.CreateTime != base.CreateTime {
		t.Fatalf("createTime changed on description patch")
	}

	// Patch sourceContents -> revisionId CHANGES.
	if _, err := svc.Projects.Locations.Workflows.Patch(name, &workflows.Workflow{SourceContents: "SOURCE-B"}).
		UpdateMask("sourceContents").Context(ctx).Do(); err != nil {
		t.Fatalf("Patch(sourceContents): %v", err)
	}

	afterSrc, err := svc.Projects.Locations.Workflows.Get(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get(afterSrc): %v", err)
	}

	if afterSrc.RevisionId == base.RevisionId {
		t.Fatalf("sourceContents patch did not bump revisionId (still %q)", base.RevisionId)
	}

	if afterSrc.CreateTime != base.CreateTime {
		t.Fatalf("createTime changed on source patch: %q -> %q", base.CreateTime, afterSrc.CreateTime)
	}

	// New revisionId is itself stable across a re-read.
	afterSrc2, err := svc.Projects.Locations.Workflows.Get(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get(afterSrc2): %v", err)
	}

	if afterSrc2.RevisionId != afterSrc.RevisionId {
		t.Fatalf("new revisionId not stable: %q -> %q", afterSrc.RevisionId, afterSrc2.RevisionId)
	}
}

// TestSDKListRevisions drives the real client's :listRevisions custom method:
// newest-first ordering, per-revision contents, pagination and 404.
func TestSDKListRevisions(t *testing.T) {
	svc, project := newSDKClient(t)
	ctx := context.Background()
	parent := "projects/" + project + "/locations/us-central1"
	name := parent + "/workflows/revs"

	if _, err := svc.Projects.Locations.Workflows.Create(parent, &workflows.Workflow{
		SourceContents: "SOURCE-A",
		ServiceAccount: "sa@mock-project.iam.gserviceaccount.com",
	}).WorkflowId("revs").Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	base, err := svc.Projects.Locations.Workflows.Get(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get(base): %v", err)
	}

	// A description-only patch must not add a revision.
	if _, err := svc.Projects.Locations.Workflows.Patch(name, &workflows.Workflow{Description: "updated"}).
		UpdateMask("description").Context(ctx).Do(); err != nil {
		t.Fatalf("Patch(description): %v", err)
	}

	if _, err := svc.Projects.Locations.Workflows.Patch(name, &workflows.Workflow{SourceContents: "SOURCE-B"}).
		UpdateMask("sourceContents").Context(ctx).Do(); err != nil {
		t.Fatalf("Patch(sourceContents): %v", err)
	}

	current, err := svc.Projects.Locations.Workflows.Get(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get(current): %v", err)
	}

	got, err := svc.Projects.Locations.Workflows.ListRevisions(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("ListRevisions: %v", err)
	}

	if len(got.Workflows) != 2 {
		t.Fatalf("ListRevisions returned %d revisions, want 2", len(got.Workflows))
	}

	newest, oldest := got.Workflows[0], got.Workflows[1]

	if newest.Name != name || oldest.Name != name {
		t.Fatalf("revision names = [%q %q], want %q", newest.Name, oldest.Name, name)
	}

	if newest.RevisionId != current.RevisionId {
		t.Fatalf("newest revisionId = %q, want current %q", newest.RevisionId, current.RevisionId)
	}

	if oldest.RevisionId != base.RevisionId {
		t.Fatalf("oldest revisionId = %q, want original %q", oldest.RevisionId, base.RevisionId)
	}

	if newest.SourceContents != "SOURCE-B" || oldest.SourceContents != "SOURCE-A" {
		t.Fatalf("revision source contents = [%q %q], want [SOURCE-B SOURCE-A]",
			newest.SourceContents, oldest.SourceContents)
	}

	if newest.RevisionCreateTime == "" || oldest.RevisionCreateTime == "" {
		t.Fatalf("revision timestamps missing: %+v", got.Workflows)
	}

	// Pagination: one revision per page, newest first, then no more pages.
	page1, err := svc.Projects.Locations.Workflows.ListRevisions(name).PageSize(1).Context(ctx).Do()
	if err != nil {
		t.Fatalf("ListRevisions(page 1): %v", err)
	}

	if len(page1.Workflows) != 1 || page1.NextPageToken == "" {
		t.Fatalf("page 1 = %d revisions, token %q; want 1 and a token",
			len(page1.Workflows), page1.NextPageToken)
	}

	if page1.Workflows[0].RevisionId != current.RevisionId {
		t.Fatalf("page 1 revision = %q, want newest %q", page1.Workflows[0].RevisionId, current.RevisionId)
	}

	page2, err := svc.Projects.Locations.Workflows.ListRevisions(name).
		PageSize(1).PageToken(page1.NextPageToken).Context(ctx).Do()
	if err != nil {
		t.Fatalf("ListRevisions(page 2): %v", err)
	}

	if len(page2.Workflows) != 1 || page2.NextPageToken != "" {
		t.Fatalf("page 2 = %d revisions, token %q; want 1 and no token",
			len(page2.Workflows), page2.NextPageToken)
	}

	if page2.Workflows[0].RevisionId != base.RevisionId {
		t.Fatalf("page 2 revision = %q, want original %q", page2.Workflows[0].RevisionId, base.RevisionId)
	}

	// Missing workflow -> 404, not an empty list.
	_, err = svc.Projects.Locations.Workflows.ListRevisions(parent + "/workflows/missing").Context(ctx).Do()

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) || gerr.Code != 404 {
		t.Fatalf("ListRevisions(missing) err = %v, want 404", err)
	}
}

// TestSDKGetRevisionByID drives GET with ?revisionId=: it returns that old
// revision with the current workflow-wide fields, and an unknown id is 404.
func TestSDKGetRevisionByID(t *testing.T) {
	svc, project := newSDKClient(t)
	ctx := context.Background()
	parent := "projects/" + project + "/locations/us-central1"
	name := parent + "/workflows/byrev"

	if _, err := svc.Projects.Locations.Workflows.Create(parent, &workflows.Workflow{
		Description:    "v1",
		SourceContents: "SOURCE-A",
		ServiceAccount: "sa@mock-project.iam.gserviceaccount.com",
	}).WorkflowId("byrev").Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	base, err := svc.Projects.Locations.Workflows.Get(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get(base): %v", err)
	}

	if _, err := svc.Projects.Locations.Workflows.Patch(name, &workflows.Workflow{SourceContents: "SOURCE-B"}).
		UpdateMask("sourceContents").Context(ctx).Do(); err != nil {
		t.Fatalf("Patch(sourceContents): %v", err)
	}

	if _, err := svc.Projects.Locations.Workflows.Patch(name, &workflows.Workflow{Description: "v2"}).
		UpdateMask("description").Context(ctx).Do(); err != nil {
		t.Fatalf("Patch(description): %v", err)
	}

	old, err := svc.Projects.Locations.Workflows.Get(name).RevisionId(base.RevisionId).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get(revisionId=%s): %v", base.RevisionId, err)
	}

	if old.RevisionId != base.RevisionId {
		t.Fatalf("old revisionId = %q, want %q", old.RevisionId, base.RevisionId)
	}

	if old.SourceContents != "SOURCE-A" {
		t.Fatalf("old sourceContents = %q, want SOURCE-A", old.SourceContents)
	}

	if old.Description != "v2" {
		t.Fatalf("old description = %q, want current workflow-wide v2", old.Description)
	}

	_, err = svc.Projects.Locations.Workflows.Get(name).RevisionId("000999-zzz").Context(ctx).Do()

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) || gerr.Code != 404 {
		t.Fatalf("Get(unknown revision) err = %v, want 404", err)
	}
}

// TestSDKHistoricalRevisionWorkflowWideFields proves historical GET and
// revision listing expose the workflow-wide updateTime and description while
// keeping revision-scoped sourceContents and userEnvVars.
func TestSDKHistoricalRevisionWorkflowWideFields(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	svc, project := newSDKClientWithClock(t, clock)
	ctx := context.Background()
	parent := "projects/" + project + "/locations/us-central1"
	name := parent + "/workflows/hist"

	if _, err := svc.Projects.Locations.Workflows.Create(parent, &workflows.Workflow{
		Description:    "v1",
		SourceContents: "SOURCE-A",
		ServiceAccount: "sa@mock-project.iam.gserviceaccount.com",
		UserEnvVars:    map[string]string{"MODE": "old"},
	}).WorkflowId("hist").Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	base, err := svc.Projects.Locations.Workflows.Get(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get(base): %v", err)
	}

	clock.Advance(time.Hour)

	if _, err := svc.Projects.Locations.Workflows.Patch(name, &workflows.Workflow{
		SourceContents: "SOURCE-B",
		UserEnvVars:    map[string]string{"MODE": "new"},
	}).UpdateMask("sourceContents,userEnvVars").Context(ctx).Do(); err != nil {
		t.Fatalf("Patch(sourceContents,userEnvVars): %v", err)
	}

	clock.Advance(time.Hour)

	if _, err := svc.Projects.Locations.Workflows.Patch(name, &workflows.Workflow{Description: "v2"}).
		UpdateMask("description").Context(ctx).Do(); err != nil {
		t.Fatalf("Patch(description): %v", err)
	}

	current, err := svc.Projects.Locations.Workflows.Get(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get(current): %v", err)
	}

	old, err := svc.Projects.Locations.Workflows.Get(name).RevisionId(base.RevisionId).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get(revisionId=%s): %v", base.RevisionId, err)
	}

	if old.SourceContents != "SOURCE-A" || old.UserEnvVars["MODE"] != "old" {
		t.Fatalf("old revision contents = %q / %v, want SOURCE-A / MODE=old", old.SourceContents, old.UserEnvVars)
	}

	if old.Description != "v2" || old.UpdateTime != current.UpdateTime {
		t.Fatalf("old revision workflow-wide fields = %q / %q, want v2 / %q",
			old.Description, old.UpdateTime, current.UpdateTime)
	}

	if old.RevisionCreateTime != base.RevisionCreateTime {
		t.Fatalf("old revisionCreateTime = %q, want %q", old.RevisionCreateTime, base.RevisionCreateTime)
	}

	revs, err := svc.Projects.Locations.Workflows.ListRevisions(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("ListRevisions: %v", err)
	}

	if len(revs.Workflows) != 2 {
		t.Fatalf("ListRevisions returned %d revisions, want 2", len(revs.Workflows))
	}

	listed := revs.Workflows[1]
	if listed.SourceContents != "SOURCE-A" || listed.UserEnvVars["MODE"] != "old" {
		t.Fatalf("listed old revision = %q / %v, want SOURCE-A / MODE=old", listed.SourceContents, listed.UserEnvVars)
	}

	if listed.Description != "v2" || listed.UpdateTime != current.UpdateTime {
		t.Fatalf("listed old workflow-wide fields = %q / %q, want v2 / %q",
			listed.Description, listed.UpdateTime, current.UpdateTime)
	}
}

// TestSharedPollerDoesNotStealSiblingOps guards the shared operations space: a
// poll for an operation name that was never created 404s (rather than a handler
// fabricating a done success), which is what keeps composer/scheduler/clouddeploy
// operations from being shadowed.
func TestSharedPollerDoesNotStealSiblingOps(t *testing.T) {
	svc, project := newSDKClient(t)
	ctx := context.Background()

	unknown := "projects/" + project + "/locations/us-central1/operations/never-created-xyz"

	_, err := svc.Projects.Locations.Operations.Get(unknown).Context(ctx).Do()
	if err == nil {
		t.Fatalf("poll of unknown operation succeeded, want 404")
	}

	if gerr, ok := err.(*googleapi.Error); ok && gerr.Code != 404 {
		t.Fatalf("unknown operation poll code = %d, want 404", gerr.Code)
	}
}
