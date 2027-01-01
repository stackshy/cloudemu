package resourcemanager_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	crm1 "google.golang.org/api/cloudresourcemanager/v1"
	crm3 "google.golang.org/api/cloudresourcemanager/v3"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
)

func newV3(t *testing.T) (*crm3.Service, *crm1.Service) {
	t.Helper()

	ts := httptest.NewServer(gcpserver.NewFromProvider(cloudemu.NewGCP()))
	t.Cleanup(ts.Close)

	s3, err := crm3.NewService(context.Background(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	s1, err := crm1.NewService(context.Background(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	return s3, s1
}

func apiCode(err error) int {
	var ge *googleapi.Error
	if errors.As(err, &ge) {
		return ge.Code
	}

	return 0
}

func TestSDKV3ProjectLifecycle(t *testing.T) {
	s3, _ := newV3(t)
	ctx := context.Background()

	op, err := s3.Projects.Create(&crm3.Project{
		ProjectId: "emu-proj-one", DisplayName: "Emu One", Parent: "organizations/1234",
		Labels: map[string]string{"env": "dev"},
	}).Context(ctx).Do()
	if err != nil || !op.Done {
		t.Fatalf("create = %+v, %v", op, err)
	}

	got, err := s3.Projects.Get("projects/emu-proj-one").Context(ctx).Do()
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	if got.State != "ACTIVE" || got.DisplayName != "Emu One" || got.Parent != "organizations/1234" || got.Labels["env"] != "dev" {
		t.Fatalf("get = %+v", got)
	}

	if got.Name == "projects/emu-proj-one" || got.Name == "" {
		t.Fatalf("v3 name must use the project number, got %q", got.Name)
	}

	if _, err = s3.Projects.Create(&crm3.Project{ProjectId: "emu-proj-one"}).Context(ctx).Do(); apiCode(err) != 409 {
		t.Fatalf("duplicate create code = %d, want 409 (%v)", apiCode(err), err)
	}

	if _, err = s3.Projects.Create(&crm3.Project{ProjectId: "Bad_ID"}).Context(ctx).Do(); apiCode(err) != 400 {
		t.Fatalf("invalid id code = %d, want 400", apiCode(err))
	}

	if _, err = s3.Projects.Patch("projects/emu-proj-one", &crm3.Project{Labels: map[string]string{"env": "prod"}}).
		UpdateMask("labels").Context(ctx).Do(); err != nil {
		t.Fatalf("patch: %v", err)
	}

	got, _ = s3.Projects.Get("projects/emu-proj-one").Context(ctx).Do()
	if got.Labels["env"] != "prod" || got.DisplayName != "Emu One" {
		t.Fatalf("after patch = %+v", got)
	}

	if _, err = s3.Projects.Move("projects/emu-proj-one", &crm3.MoveProjectRequest{DestinationParent: "folders/99"}).
		Context(ctx).Do(); err != nil {
		t.Fatalf("move: %v", err)
	}

	list, err := s3.Projects.List().Parent("folders/99").Context(ctx).Do()
	if err != nil || len(list.Projects) != 1 {
		t.Fatalf("list(folder) = %+v, %v", list, err)
	}

	if _, err = s3.Projects.List().Context(ctx).Do(); apiCode(err) != 400 {
		t.Fatalf("list without parent code = %d, want 400", apiCode(err))
	}

	found, err := s3.Projects.Search().Query("labels.env:prod").Context(ctx).Do()
	if err != nil || len(found.Projects) != 1 {
		t.Fatalf("search = %+v, %v", found, err)
	}

	if _, err = s3.Projects.Delete("projects/emu-proj-one").Context(ctx).Do(); err != nil {
		t.Fatalf("delete: %v", err)
	}

	got, _ = s3.Projects.Get("projects/emu-proj-one").Context(ctx).Do()
	if got.State != "DELETE_REQUESTED" || got.DeleteTime == "" {
		t.Fatalf("after delete = %+v", got)
	}

	if _, err = s3.Projects.Create(&crm3.Project{ProjectId: "emu-proj-one"}).Context(ctx).Do(); apiCode(err) != 409 {
		t.Fatalf("recreate of deleted id code = %d, want 409", apiCode(err))
	}

	if _, err = s3.Projects.Undelete("projects/emu-proj-one", &crm3.UndeleteProjectRequest{}).Context(ctx).Do(); err != nil {
		t.Fatalf("undelete: %v", err)
	}

	got, _ = s3.Projects.Get("projects/emu-proj-one").Context(ctx).Do()
	if got.State != "ACTIVE" {
		t.Fatalf("after undelete = %+v", got)
	}
}

func TestSDKV3OperationPoll(t *testing.T) {
	s3, _ := newV3(t)
	ctx := context.Background()

	op, err := s3.Projects.Create(&crm3.Project{ProjectId: "emu-op-proj"}).Context(ctx).Do()
	if err != nil {
		t.Fatal(err)
	}

	polled, err := s3.Operations.Get(op.Name).Context(ctx).Do()
	if err != nil || !polled.Done || len(polled.Response) == 0 {
		t.Fatalf("poll = %+v, %v", polled, err)
	}

	if _, err = s3.Operations.Get("operations/cp.0").Context(ctx).Do(); apiCode(err) != 404 {
		t.Fatalf("unknown op code = %d, want 404", apiCode(err))
	}
}

func TestSDKV1ProjectLifecycle(t *testing.T) {
	_, s1 := newV3(t)
	ctx := context.Background()

	op, err := s1.Projects.Create(&crm1.Project{
		ProjectId: "emu-v1-proj", Name: "Emu V1", Parent: &crm1.ResourceId{Type: "organization", Id: "1234"},
	}).Context(ctx).Do()
	if err != nil || !op.Done {
		t.Fatalf("create = %+v, %v", op, err)
	}

	polled, err := s1.Operations.Get(op.Name).Context(ctx).Do()
	if err != nil || !polled.Done {
		t.Fatalf("poll = %+v, %v", polled, err)
	}

	p, err := s1.Projects.Get("emu-v1-proj").Context(ctx).Do()
	if err != nil || p.LifecycleState != "ACTIVE" || p.ProjectNumber == 0 || p.ProjectNumber == 123456789012 {
		t.Fatalf("get = %+v, %v", p, err)
	}

	if _, err = s1.Projects.Create(&crm1.Project{ProjectId: "emu-v1-proj"}).Context(ctx).Do(); apiCode(err) != 409 {
		t.Fatalf("duplicate create code = %d, want 409", apiCode(err))
	}

	if _, err = s1.Projects.Update("emu-v1-proj", &crm1.Project{ProjectId: "emu-v1-proj", Name: "Emu V1", Labels: map[string]string{"a": "b"}}).
		Context(ctx).Do(); err != nil {
		t.Fatalf("update: %v", err)
	}

	anc, err := s1.Projects.GetAncestry("emu-v1-proj", &crm1.GetAncestryRequest{}).Context(ctx).Do()
	if err != nil || len(anc.Ancestor) != 2 {
		t.Fatalf("ancestry = %+v, %v", anc, err)
	}

	list, err := s1.Projects.List().Filter("labels.a:b").Context(ctx).Do()
	if err != nil || len(list.Projects) != 1 {
		t.Fatalf("list = %+v, %v", list, err)
	}

	if _, err = s1.Projects.Delete("emu-v1-proj").Context(ctx).Do(); err != nil {
		t.Fatalf("delete: %v", err)
	}

	p, _ = s1.Projects.Get("emu-v1-proj").Context(ctx).Do()
	if p.LifecycleState != "DELETE_REQUESTED" {
		t.Fatalf("after delete = %+v", p)
	}
}

// TestUnknownProjectIsRefused: like real GCP, the answer does not tell a project
// that does not exist from one the caller may not see.
func TestUnknownProjectIsRefused(t *testing.T) {
	_, s1 := newV3(t)

	_, err := s1.Projects.Get("never-created").Context(t.Context()).Do()

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) || gerr.Code != http.StatusForbidden {
		t.Fatalf("get of an unknown project = %v, want 403", err)
	}
}
