package securesourcemanager_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"google.golang.org/api/googleapi"
	ssm "google.golang.org/api/securesourcemanager/v1"
)

func apiStatus(err error) int {
	var gerr *googleapi.Error
	if errors.As(err, &gerr) {
		return gerr.Code
	}

	return 0
}

// TestRepositoryMissingInstance verifies a repository create against an
// instance that does not exist is a 404 and leaves nothing behind.
func TestRepositoryMissingInstance(t *testing.T) {
	ts, project := newServer(t)
	svc := newSSMClient(t, ts.URL)
	parent := "projects/" + project + "/locations/us-central1"

	_, err := svc.Projects.Locations.Repositories.Create(parent, &ssm.Repository{
		Instance: parent + "/instances/ghost",
	}).RepositoryId("repo").Do()
	if got := apiStatus(err); got != http.StatusNotFound {
		t.Fatalf("status = %d (%v), want 404", got, err)
	}

	if _, err := svc.Projects.Locations.Repositories.Get(parent + "/repositories/repo").Do(); err == nil {
		t.Fatalf("repository exists after a failed create")
	}
}

// TestInstanceDeleteWithRepositories verifies the delete is a 400
// FAILED_PRECONDITION while repositories exist, and that force=true cascades.
func TestInstanceDeleteWithRepositories(t *testing.T) {
	ts, project := newServer(t)
	svc := newSSMClient(t, ts.URL)
	parent := "projects/" + project + "/locations/us-central1"
	instName := parent + "/instances/inst"

	if _, err := svc.Projects.Locations.Instances.Create(parent, &ssm.Instance{}).InstanceId("inst").Do(); err != nil {
		t.Fatalf("Instances.Create: %v", err)
	}

	if _, err := svc.Projects.Locations.Repositories.Create(parent, &ssm.Repository{Instance: instName}).
		RepositoryId("repo").Do(); err != nil {
		t.Fatalf("Repositories.Create: %v", err)
	}

	_, err := svc.Projects.Locations.Instances.Delete(instName).Do()
	if got := apiStatus(err); got != http.StatusBadRequest || !strings.Contains(err.Error(), "failedPrecondition") {
		t.Fatalf("delete with repositories: status %d (%v), want 400 failedPrecondition", got, err)
	}

	// The pinned client predates the force query parameter, so send it raw.
	req, err := http.NewRequestWithContext(context.Background(), http.MethodDelete, ts.URL+"/v1/"+instName+"?force=true", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("forced delete: %v", err)
	}

	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("forced delete status = %d, want 200", resp.StatusCode)
	}

	if _, err := svc.Projects.Locations.Repositories.Get(parent + "/repositories/repo").Do(); err == nil {
		t.Fatalf("repository survived a forced instance delete")
	}
}

// TestInstanceAndRepositoryIAM verifies the IAM verbs are served by this
// service (not Memorystore or Artifact Registry): policies round-trip and a
// missing resource is a 404.
func TestInstanceAndRepositoryIAM(t *testing.T) {
	ts, project := newServer(t)
	svc := newSSMClient(t, ts.URL)
	parent := "projects/" + project + "/locations/us-central1"
	instName := parent + "/instances/inst"
	repoName := parent + "/repositories/repo"

	if _, err := svc.Projects.Locations.Instances.GetIamPolicy(instName).Do(); apiStatus(err) != http.StatusNotFound {
		t.Fatalf("IAM on missing instance: %v, want 404", err)
	}

	if _, err := svc.Projects.Locations.Instances.Create(parent, &ssm.Instance{}).InstanceId("inst").Do(); err != nil {
		t.Fatalf("Instances.Create: %v", err)
	}

	if _, err := svc.Projects.Locations.Repositories.Create(parent, &ssm.Repository{Instance: instName}).
		RepositoryId("repo").Do(); err != nil {
		t.Fatalf("Repositories.Create: %v", err)
	}

	pol, err := svc.Projects.Locations.Instances.GetIamPolicy(instName).Do()
	if err != nil {
		t.Fatalf("Instances.GetIamPolicy: %v", err)
	}

	pol.Bindings = []*ssm.Binding{{Role: "roles/securesourcemanager.instanceViewer", Members: []string{"user:a@example.com"}}}

	if _, err := svc.Projects.Locations.Instances.SetIamPolicy(instName, &ssm.SetIamPolicyRequest{Policy: pol}).Do(); err != nil {
		t.Fatalf("Instances.SetIamPolicy: %v", err)
	}

	got, err := svc.Projects.Locations.Instances.GetIamPolicy(instName).Do()
	if err != nil || len(got.Bindings) != 1 || got.Bindings[0].Role != pol.Bindings[0].Role {
		t.Fatalf("instance policy not round-tripped: %+v %v", got, err)
	}

	rpol, err := svc.Projects.Locations.Repositories.GetIamPolicy(repoName).Do()
	if err != nil {
		t.Fatalf("Repositories.GetIamPolicy: %v", err)
	}

	if len(rpol.Bindings) != 0 {
		t.Fatalf("repository policy leaked the instance policy: %+v", rpol)
	}

	rpol.Bindings = []*ssm.Binding{{Role: "roles/securesourcemanager.repoReader", Members: []string{"user:b@example.com"}}}

	if _, err := svc.Projects.Locations.Repositories.SetIamPolicy(repoName, &ssm.SetIamPolicyRequest{Policy: rpol}).Do(); err != nil {
		t.Fatalf("Repositories.SetIamPolicy: %v", err)
	}

	perms, err := svc.Projects.Locations.Repositories.TestIamPermissions(repoName,
		&ssm.TestIamPermissionsRequest{Permissions: []string{"securesourcemanager.repositories.get"}}).Do()
	if err != nil || len(perms.Permissions) != 1 {
		t.Fatalf("TestIamPermissions: %+v %v", perms, err)
	}
}
