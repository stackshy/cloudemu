package gcs_test

import (
	"fmt"
	"net/http/httptest"
	"testing"

	storagev1 "google.golang.org/api/storage/v1"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestProjectServiceAccount reads the Cloud Storage service account of a
// project. Its address has the project number that a bucket reports.
func TestProjectServiceAccount(t *testing.T) {
	cloud := cloudemu.NewGCP()
	ts := httptest.NewServer(gcpserver.NewFromProvider(cloud))
	t.Cleanup(ts.Close)

	svc, err := storagev1.NewService(t.Context(), sdkconfig.GCP(ts.URL+"/storage/v1/", ts.Client(), "")...)
	if err != nil {
		t.Fatal(err)
	}

	project := cloud.ProjectID

	bucket, err := svc.Buckets.Insert(project, &storagev1.Bucket{Name: "numbered"}).Do()
	if err != nil {
		t.Fatalf("create a bucket: %v", err)
	}

	account, err := svc.Projects.ServiceAccount.Get(project).Do()
	if err != nil {
		t.Fatalf("get the service account: %v", err)
	}

	want := fmt.Sprintf("service-%d@gs-project-accounts.iam.gserviceaccount.com", bucket.ProjectNumber)
	if account.Kind != "storage#serviceAccount" || account.EmailAddress != want {
		t.Errorf("service account = %q %q, want storage#serviceAccount %q", account.Kind, account.EmailAddress, want)
	}

	account, err = svc.Projects.ServiceAccount.Get(project).Fields("email_address").Do()
	if err != nil {
		t.Fatalf("get only the address: %v", err)
	}

	if account.Kind != "" || account.EmailAddress != want {
		t.Errorf("selected fields = %q %q, want only the address %q", account.Kind, account.EmailAddress, want)
	}
}

// TestServiceAccountOfAnotherProject: each project has its own number, and a
// project that does not exist has no service account.
func TestServiceAccountOfAnotherProject(t *testing.T) {
	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	ts := httptest.NewServer(gcpserver.NewFromProvider(cloud))
	t.Cleanup(ts.Close)

	svc, err := storagev1.NewService(t.Context(), sdkconfig.GCP(ts.URL+"/storage/v1/", ts.Client(), "")...)
	if err != nil {
		t.Fatal(err)
	}

	want := "service-" + cloud.ResourceManager.NumberForID("demo") + "@gs-project-accounts.iam.gserviceaccount.com"

	account, err := svc.Projects.ServiceAccount.Get("demo").Do()
	if err != nil || account.EmailAddress != want {
		t.Errorf("service account of demo = %+v, %v, want %q", account, err, want)
	}

	if _, err := svc.Projects.ServiceAccount.Get("ghost-project").Do(); err == nil {
		t.Error("service account of a missing project: no error")
	}
}
