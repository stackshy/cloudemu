package gcp_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

func TestCloudBuildGetDefaultServiceAccount(t *testing.T) {
	ts := httptest.NewServer(gcpserver.NewFromProvider(cloudemu.NewGCP()))
	t.Cleanup(ts.Close)

	const path = "/v1/projects/cloudemu/locations/us-central1/defaultServiceAccount"

	resp, err := http.Get(ts.URL + path) //nolint:noctx // test helper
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

	if got.Name != "projects/cloudemu/locations/us-central1/defaultServiceAccount" {
		t.Fatalf("name = %q, want projects/cloudemu/locations/us-central1/defaultServiceAccount", got.Name)
	}

	wantEmail := "projects/cloudemu/serviceAccounts/cloudemu-compute@developer.gserviceaccount.com"
	if got.ServiceAccountEmail != wantEmail {
		t.Fatalf("serviceAccountEmail = %q, want %q", got.ServiceAccountEmail, wantEmail)
	}

	req, err := http.NewRequest(http.MethodPost, ts.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}

	postResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer postResp.Body.Close()

	if postResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", postResp.StatusCode)
	}
}
