package gcp_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	rmdriver "github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
)

func TestCloudBuildGetDefaultServiceAccount(t *testing.T) {
	cloud := cloudemu.NewGCP(config.WithGCPProjects("cloudemu"))
	ts := httptest.NewServer(gcpserver.NewFromProvider(cloud))
	t.Cleanup(ts.Close)

	created, err := cloud.ResourceManager.CreateProject(context.Background(), &rmdriver.CreateProjectInput{ID: "build-sa-test"})
	if err != nil {
		t.Fatalf("Create project: %v", err)
	}

	seeded, err := cloud.ResourceManager.GetProject(context.Background(), "cloudemu")
	if err != nil {
		t.Fatalf("Get project: %v", err)
	}

	// The account is named after the project number. A request that names the
	// project by its number is read as one for its ID.
	for project, number := range map[string]string{
		"cloudemu":     seeded.Number,
		created.ID:     created.Number,
		created.Number: created.Number,
	} {
		t.Run(project, func(t *testing.T) {
			path := "/v1/projects/" + project + "/locations/us-central1/defaultServiceAccount"

			resp, err := ts.Client().Get(ts.URL + path) //nolint:noctx // test helper
			if err != nil {
				t.Fatalf("GET %s: %v", path, err)
			}
			defer resp.Body.Close()

			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.StatusCode)
			}

			var got struct {
				Name                string `json:"name"`
				ServiceAccountEmail string `json:"serviceAccountEmail"`
			}

			if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
				t.Fatalf("decode: %v", err)
			}

			id := project
			if project == created.Number {
				id = created.ID
			}

			if want := "projects/" + id + "/locations/us-central1/defaultServiceAccount"; got.Name != want {
				t.Errorf("name = %q, want %q", got.Name, want)
			}

			want := "projects/" + id + "/serviceAccounts/" + number + "-compute@developer.gserviceaccount.com"
			if got.ServiceAccountEmail != want {
				t.Errorf("serviceAccountEmail = %q, want %q", got.ServiceAccountEmail, want)
			}
		})
	}

	postResp, err := ts.Client().Post( //nolint:noctx // test helper
		ts.URL+"/v1/projects/cloudemu/locations/us-central1/defaultServiceAccount", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer postResp.Body.Close()

	if postResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", postResp.StatusCode)
	}
}
