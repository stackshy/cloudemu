package pubsub_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"google.golang.org/api/googleapi"
	"google.golang.org/api/pubsub/v1"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestTopicInUnknownProject: Pub/Sub answers 404 NOT_FOUND to a topic create in
// a project that does not exist.
func TestTopicInUnknownProject(t *testing.T) {
	ts := httptest.NewServer(gcpserver.NewFromProvider(cloudemu.NewGCP()))
	t.Cleanup(ts.Close)

	svc, err := pubsub.NewService(t.Context(), sdkconfig.GCP(ts.URL+"/", ts.Client(), "")...)
	if err != nil {
		t.Fatal(err)
	}

	gap := &servetest.Gap{Issues: []string{"D3"}, Symptom: "created"}

	servetest.Expect(t, gap, "topic in an unknown project", func() error {
		_, err := svc.Projects.Topics.Create("projects/nope-project/topics/lost-topic", &pubsub.Topic{}).Context(t.Context()).Do()
		if err == nil {
			return errors.New("the topic was created")
		}

		var ge *googleapi.Error
		if !errors.As(err, &ge) || ge.Code != http.StatusNotFound {
			return fmt.Errorf("got %w, want 404", err)
		}

		return nil
	})
}
