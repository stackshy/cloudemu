package securesourcemanager_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"google.golang.org/api/googleapi"
	ssm "google.golang.org/api/securesourcemanager/v1"
)

func apiCode(err error) int {
	if e, ok := err.(*googleapi.Error); ok { //nolint:errorlint // direct type from SDK
		return e.Code
	}

	return 0
}

func setupRepo(t *testing.T, svc *ssm.Service, parent string) string {
	t.Helper()

	if _, err := svc.Projects.Locations.Instances.Create(parent, &ssm.Instance{}).InstanceId("inst").Do(); err != nil {
		t.Fatalf("instance: %v", err)
	}

	if _, err := svc.Projects.Locations.Repositories.Create(parent, &ssm.Repository{
		Instance: parent + "/instances/inst",
	}).RepositoryId("repo").Do(); err != nil {
		t.Fatalf("repository: %v", err)
	}

	return parent + "/repositories/repo"
}

func TestSDKBranchRuleLifecycle(t *testing.T) {
	ts, project := newServer(t)
	svc := newSSMClient(t, ts.URL)
	ctx := context.Background()
	parent := "projects/" + project + "/locations/us-central1"
	repo := setupRepo(t, svc, parent)
	br := svc.Projects.Locations.Repositories.BranchRules

	op, err := br.Create(repo, &ssm.BranchRule{
		IncludePattern: ".*", RequirePullRequest: true, MinimumApprovalsCount: 2,
		RequiredStatusChecks: []*ssm.Check{{Context: "ci"}},
	}).BranchRuleId("main").Context(ctx).Do()
	if err != nil || !op.Done {
		t.Fatalf("create: %v done=%v", err, op != nil && op.Done)
	}

	got, err := br.Get(repo + "/branchRules/main").Do()
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	if got.Name != repo+"/branchRules/main" || got.Uid == "" || got.Etag == "" || got.CreateTime == "" ||
		!got.RequirePullRequest || got.MinimumApprovalsCount != 2 || len(got.RequiredStatusChecks) != 1 {
		t.Fatalf("get = %+v", got)
	}

	again, _ := br.Get(repo + "/branchRules/main").Do()
	if again.Etag != got.Etag || again.Uid != got.Uid {
		t.Fatalf("computed fields unstable")
	}

	// Patch with the current etag in the body (what Terraform sends).
	if _, err := br.Patch(got.Name, &ssm.BranchRule{Disabled: true, Etag: got.Etag}).UpdateMask("disabled").Do(); err != nil {
		t.Fatalf("patch: %v", err)
	}

	upd, _ := br.Get(got.Name).Do()
	if !upd.Disabled || upd.Etag == got.Etag || !upd.RequirePullRequest {
		t.Fatalf("after patch = %+v", upd)
	}

	// Stale etag -> 409.
	_, err = br.Patch(got.Name, &ssm.BranchRule{Disabled: false, Etag: got.Etag}).UpdateMask("disabled").Do()
	if apiCode(err) != http.StatusConflict {
		t.Fatalf("stale etag err = %v", err)
	}

	// Errors.
	if _, err = br.Create(repo, &ssm.BranchRule{}).BranchRuleId("main").Do(); apiCode(err) != http.StatusConflict {
		t.Fatalf("dup err = %v", err)
	}

	if _, err = br.Create(repo, &ssm.BranchRule{}).Do(); apiCode(err) != http.StatusBadRequest {
		t.Fatalf("missing id err = %v", err)
	}

	if _, err = br.Create(repo, &ssm.BranchRule{RequiredStatusChecks: []*ssm.Check{{}}}).BranchRuleId("x").Do(); apiCode(err) != http.StatusBadRequest {
		t.Fatalf("empty check context err = %v", err)
	}

	if _, err = br.Create(parent+"/repositories/ghost", &ssm.BranchRule{}).BranchRuleId("x").Do(); apiCode(err) != http.StatusNotFound {
		t.Fatalf("missing repo err = %v", err)
	}

	if _, err = br.Delete(repo + "/branchRules/none").Do(); apiCode(err) != http.StatusNotFound {
		t.Fatalf("delete missing err = %v", err)
	}

	if _, err = br.Delete(repo + "/branchRules/none").AllowMissing(true).Do(); err != nil {
		t.Fatalf("allowMissing: %v", err)
	}

	if _, err = br.Delete(got.Name).Do(); err != nil {
		t.Fatalf("delete: %v", err)
	}

	if _, err = br.Get(got.Name).Do(); apiCode(err) != http.StatusNotFound {
		t.Fatalf("get after delete err = %v", err)
	}
}

func TestSDKBranchRuleListPaging(t *testing.T) {
	ts, project := newServer(t)
	svc := newSSMClient(t, ts.URL)
	parent := "projects/" + project + "/locations/us-central1"
	repo := setupRepo(t, svc, parent)
	br := svc.Projects.Locations.Repositories.BranchRules

	for i := range 5 {
		if _, err := br.Create(repo, &ssm.BranchRule{}).BranchRuleId(fmt.Sprintf("r%d", i)).Do(); err != nil {
			t.Fatal(err)
		}
	}

	var names []string

	pages := 0

	err := br.List(repo).PageSize(2).Pages(context.Background(), func(r *ssm.ListBranchRulesResponse) error {
		pages++

		for _, b := range r.BranchRules {
			names = append(names, b.Name)
		}

		return nil
	})
	if err != nil || pages != 3 || len(names) != 5 {
		t.Fatalf("pages=%d names=%v err=%v", pages, names, err)
	}

	if _, err := br.List(parent + "/repositories/ghost").Do(); apiCode(err) != http.StatusNotFound {
		t.Fatalf("list missing repo err = %v", err)
	}
}

func TestSDKBranchRuleDeletedWithRepository(t *testing.T) {
	ts, project := newServer(t)
	svc := newSSMClient(t, ts.URL)
	parent := "projects/" + project + "/locations/us-central1"
	repo := setupRepo(t, svc, parent)

	if _, err := svc.Projects.Locations.Repositories.BranchRules.Create(repo, &ssm.BranchRule{}).BranchRuleId("b").Do(); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.Projects.Locations.Repositories.Delete(repo).Do(); err != nil {
		t.Fatal(err)
	}

	_, err := svc.Projects.Locations.Repositories.BranchRules.Get(repo + "/branchRules/b").Do()
	if apiCode(err) != http.StatusNotFound {
		t.Fatalf("rule after repo delete err = %v", err)
	}
}

func TestBranchRuleIAMVerbNotRouted(t *testing.T) {
	ts, project := newServer(t)
	svc := newSSMClient(t, ts.URL)
	parent := "projects/" + project + "/locations/us-central1"
	repo := setupRepo(t, svc, parent)

	resp, err := http.Post(ts.URL+"/v1/"+repo+"/branchRules/x:getIamPolicy", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}

	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}
