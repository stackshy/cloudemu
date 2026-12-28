package gcs_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/storage"
	pubsubv1 "google.golang.org/api/pubsub/v1"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestTimeCreatedFollowsClock: the bucket insert response carries the
// provider's creation time, and an object notification's eventTime comes from
// the provider clock, not the wall clock.
func TestTimeCreatedFollowsClock(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2022, 6, 7, 8, 9, 10, 0, time.UTC))
	cloud := cloudemu.NewGCP(config.WithGCPProjects("p1"), config.WithClock(fc))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{Storage: cloud.GCS, PubSub: cloud.PubSub, Clock: fc}))
	t.Cleanup(ts.Close)

	resp, err := ts.Client().Post(ts.URL+"/storage/v1/b?project="+notifProject, "application/json",
		strings.NewReader(`{"name":"clock-bucket"}`))
	if err != nil {
		t.Fatal(err)
	}

	var created struct {
		TimeCreated string `json:"timeCreated"`
	}

	err = json.NewDecoder(resp.Body).Decode(&created)
	_ = resp.Body.Close()

	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("insert bucket: status %d, err %v", resp.StatusCode, err)
	}

	if want := "2022-06-07T08:09:10Z"; created.TimeCreated != want {
		t.Fatalf("insert timeCreated = %q, want %q", created.TimeCreated, want)
	}

	ctx := context.Background()

	sc, err := storage.NewClient(ctx, sdkconfig.GCP(ts.URL+"/storage/v1/", ts.Client(), "")...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sc.Close() })

	ps, err := pubsubv1.NewService(ctx, sdkconfig.GCP(ts.URL+"/", ts.Client(), "")...)
	if err != nil {
		t.Fatal(err)
	}

	e := &notifEnv{ts: ts, cloud: cloud, storage: sc, pubsub: ps}
	sub := e.createSubscription(t, "s-clock", e.createTopic(t, "t-clock"))
	b := sc.Bucket("clock-bucket")

	if _, err := b.AddNotification(ctx, &storage.Notification{
		TopicProjectID: notifProject, TopicID: "t-clock", PayloadFormat: storage.NoPayload,
		EventTypes: []string{storage.ObjectFinalizeEvent},
	}); err != nil {
		t.Fatalf("AddNotification: %v", err)
	}

	fc.Advance(time.Hour)
	uploadObject(t, b, "k.txt", "v")

	msgs := e.pullMessages(t, sub, 1)
	if len(msgs) != 1 {
		t.Fatalf("got %d messages, want 1", len(msgs))
	}

	if got, want := msgs[0].Message.Attributes["eventTime"], "2022-06-07T09:09:10Z"; got != want {
		t.Fatalf("eventTime = %q, want %q", got, want)
	}
}
