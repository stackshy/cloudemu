package gcs_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"cloud.google.com/go/storage"
	"google.golang.org/api/googleapi"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestBucketInUnknownProject: Cloud Storage answers 400 invalid to a bucket
// create in a project that does not exist.
func TestBucketInUnknownProject(t *testing.T) {
	ts := httptest.NewServer(gcpserver.NewFromProvider(cloudemu.NewGCP()))
	t.Cleanup(ts.Close)

	client, err := storage.NewClient(t.Context(), sdkconfig.GCP(ts.URL+"/storage/v1/", ts.Client(), "")...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })

	gap := &servetest.Gap{Issues: []string{"D3"}, Symptom: "created"}

	servetest.Expect(t, gap, "bucket in an unknown project", func() error {
		err := client.Bucket("lost-bucket").Create(t.Context(), "nope-project", nil)
		if err == nil {
			return errors.New("the bucket was created")
		}

		var ge *googleapi.Error
		if !errors.As(err, &ge) || ge.Code != http.StatusBadRequest || len(ge.Errors) != 1 || ge.Errors[0].Reason != "invalid" {
			return fmt.Errorf("got %w, want 400 invalid", err)
		}

		return nil
	})
}
