package iam_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"google.golang.org/api/googleapi"
	iamv1 "google.golang.org/api/iam/v1"
	"google.golang.org/api/iamcredentials/v1"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const concurrentPatches = 100

// newConcurrencyEnv serves GCP IAM over a fresh provider and returns both.
func newConcurrencyEnv(t *testing.T) (*iamv1.Service, iamdriver.IAM) {
	t.Helper()

	cloud := cloudemu.NewGCP(config.WithGCPProjects(testProject))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{IAM: cloud.IAM}))
	t.Cleanup(ts.Close)

	svc, err := iamv1.NewService(context.Background(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	return svc, cloud.IAM
}

// TestConcurrentServiceAccountPatches: PATCHes of displayName and description
// at once all land, and none loses the other's field or revision bump.
func TestConcurrentServiceAccountPatches(t *testing.T) {
	svc, drv := newConcurrencyEnv(t)
	sa := newSA(t, svc, "patch-race")

	var wg sync.WaitGroup

	for i := range concurrentPatches {
		wg.Go(func() {
			req := &iamv1.PatchServiceAccountRequest{ServiceAccount: &iamv1.ServiceAccount{}, UpdateMask: "displayName"}
			if i%2 == 0 {
				req.ServiceAccount.DisplayName = fmt.Sprintf("name-%d", i)
			} else {
				req.UpdateMask = "description"
				req.ServiceAccount.Description = fmt.Sprintf("desc-%d", i)
			}

			if _, err := svc.Projects.ServiceAccounts.Patch(sa.Name, req).Do(); err != nil {
				t.Errorf("patch %d: %v", i, err)
			}
		})
	}

	wg.Wait()

	got, err := svc.Projects.ServiceAccounts.Get(sa.Name).Do()
	if err != nil {
		t.Fatal(err)
	}

	if got.DisplayName == "disp" || got.Description == "desc" {
		t.Fatalf("a patch lost the other field: displayName %q, description %q", got.DisplayName, got.Description)
	}

	u, err := drv.GetUser(context.Background(), sa.Email)
	if err != nil {
		t.Fatal(err)
	}

	if rev := u.Tags[iamdriver.GCPRevisionTag]; rev != fmt.Sprint(concurrentPatches) {
		t.Fatalf("revision %s after %d patches, want %d (lost revision)", rev, concurrentPatches, concurrentPatches)
	}
}

// TestConcurrentRolePatches: role PATCHes without an etag all apply to the
// role as it stands, so every one lands and bumps the revision once.
func TestConcurrentRolePatches(t *testing.T) {
	svc, drv := newConcurrencyEnv(t)
	name := createMaskRole(t, svc, "projects/"+testProject)

	var wg sync.WaitGroup

	for i := range concurrentPatches {
		wg.Go(func() {
			if _, err := svc.Projects.Roles.Patch(name, &iamv1.Role{Title: fmt.Sprintf("t-%d", i)}).UpdateMask("title").Do(); err != nil {
				t.Errorf("patch %d: %v", i, err)
			}
		})
	}

	wg.Wait()

	r, err := drv.GetRole(scope.WithProject(context.Background(), testProject), "maskRole")
	if err != nil {
		t.Fatal(err)
	}

	want := fmt.Sprintf(`"rev":%d`, concurrentPatches)
	if !strings.Contains(r.AssumeRolePolicyDoc, want) {
		t.Fatalf("role after %d patches = %s, want %s (lost revision)", concurrentPatches, r.AssumeRolePolicyDoc, want)
	}
}

// TestConcurrentRolePatchesSameEtag: of PATCHes sent with one etag, exactly one
// lands; the others answer 409 ABORTED.
func TestConcurrentRolePatchesSameEtag(t *testing.T) {
	svc, _ := newConcurrencyEnv(t)
	name := createMaskRole(t, svc, "projects/"+testProject)

	role, err := svc.Projects.Roles.Get(name).Do()
	if err != nil {
		t.Fatal(err)
	}

	errs := make([]error, concurrentPatches)

	var wg sync.WaitGroup

	for i := range concurrentPatches {
		wg.Go(func() {
			_, errs[i] = svc.Projects.Roles.Patch(name, &iamv1.Role{Title: fmt.Sprintf("t-%d", i), Etag: role.Etag}).
				UpdateMask("title").Do()
		})
	}

	wg.Wait()

	won := 0

	for i, perr := range errs {
		var gerr *googleapi.Error

		switch {
		case perr == nil:
			won++
		case !errors.As(perr, &gerr) || gerr.Code != http.StatusConflict:
			t.Fatalf("patch %d = %v, want 409 ABORTED", i, perr)
		}
	}

	if won != 1 {
		t.Fatalf("%d patches with one etag landed, want 1", won)
	}
}

func TestConcurrentSignsShareOneSystemKey(t *testing.T) {
	env := newSignEnv(t)
	sa := newSA(t, env.iam, "sign-race")

	const n = 8

	var wg sync.WaitGroup

	ids := make([]string, n)

	for i := range n {
		wg.Go(func() {
			got, err := env.creds.Projects.ServiceAccounts.SignBlob(wildcardName(sa), &iamcredentials.SignBlobRequest{Payload: "aGk="}).Do()
			if err != nil {
				t.Errorf("signBlob: %v", err)
				return
			}

			ids[i] = got.KeyId
		})
	}

	wg.Wait()

	for _, id := range ids {
		if id != ids[0] {
			t.Fatalf("concurrent first signs used different keys: %v", ids)
		}
	}

	if keys := env.x509Keys(sa.Email); len(keys) != 1 {
		t.Fatalf("published %d keys, want 1", len(keys))
	}
}
