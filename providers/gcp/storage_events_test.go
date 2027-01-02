package gcp_test

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/gcp"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	sdrv "github.com/stackshy/cloudemu/v2/services/serverless/driver"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

const eventBucket = "bkt-a"

// newEventProvider is a provider whose bucket reports its object changes to a
// topic with one subscription.
func newEventProvider(t *testing.T) *gcp.Provider {
	t.Helper()

	p := gcp.New(config.WithProjectID("p1"))
	t.Cleanup(func() { _ = p.PubSub.Close() })

	ctx := t.Context()

	if err := p.GCS.CreateBucket(ctx, eventBucket); err != nil {
		t.Fatal(err)
	}

	if _, err := p.PubSub.CreateTopic(ctx, "changes", &mqdriver.PubSubTopicSettings{}); err != nil {
		t.Fatal(err)
	}

	if _, err := p.PubSub.CreateSubscription(ctx, "sub", &mqdriver.PubSubSubscriptionSettings{Topic: "projects/p1/topics/changes"}); err != nil {
		t.Fatal(err)
	}

	if _, err := p.GCS.CreateNotificationConfig(ctx, eventBucket, &driver.GCSNotificationConfig{
		Topic: "//pubsub.googleapis.com/projects/p1/topics/changes",
	}); err != nil {
		t.Fatal(err)
	}

	return p
}

// pullEvents returns "<event> <object>" of the waiting messages, sorted.
func pullEvents(t *testing.T, p *gcp.Provider) []string {
	t.Helper()

	msgs, err := p.PubSub.Pull(t.Context(), "sub", 100)
	if err != nil {
		t.Fatal(err)
	}

	var (
		out  []string
		acks []string
	)

	for _, m := range msgs {
		a := m.Message.Attributes
		out, acks = append(out, a["eventType"]+" "+a["objectId"]), append(acks, m.AckID)

		var body struct{ Name, Bucket, SelfLink string }
		if err := json.Unmarshal([]byte(m.Message.Data), &body); err != nil {
			t.Fatalf("payload %q: %v", m.Message.Data, err)
		}

		if want := "https://storage.googleapis.com/storage/v1/b/" + eventBucket + "/o/" + a["objectId"]; body.Name != a["objectId"] ||
			body.Bucket != eventBucket || body.SelfLink != want {
			t.Errorf("payload of %s = %+v, want selfLink %s", a["objectId"], body, want)
		}
	}

	if len(acks) > 0 {
		if _, err := p.PubSub.Acknowledge(t.Context(), "sub", acks); err != nil {
			t.Fatal(err)
		}
	}

	slices.Sort(out)

	return out
}

// TestLibraryObjectChangesPublishEvents: every way the Go API changes an object
// sends the events the JSON API sends.
func TestLibraryObjectChangesPublishEvents(t *testing.T) {
	put := func(ctx context.Context, p *gcp.Provider, key string) error {
		return p.GCS.PutObject(ctx, eventBucket, key, []byte("v"), "text/plain", nil)
	}
	versioned := func(ctx context.Context, p *gcp.Provider) error {
		return p.GCS.SetBucketVersioning(ctx, eventBucket, true)
	}

	tests := []struct {
		name   string
		setup  func(ctx context.Context, p *gcp.Provider) error
		change func(ctx context.Context, p *gcp.Provider) error
		want   []string
	}{
		{name: "put", change: func(ctx context.Context, p *gcp.Provider) error { return put(ctx, p, "k") }, want: []string{"OBJECT_FINALIZE k"}},
		{
			name:   "overwrite",
			setup:  func(ctx context.Context, p *gcp.Provider) error { return put(ctx, p, "k") },
			change: func(ctx context.Context, p *gcp.Provider) error { return put(ctx, p, "k") },
			want:   []string{"OBJECT_DELETE k", "OBJECT_FINALIZE k"},
		},
		{
			name: "overwrite versioned",
			setup: func(ctx context.Context, p *gcp.Provider) error {
				if err := versioned(ctx, p); err != nil {
					return err
				}

				return put(ctx, p, "k")
			},
			change: func(ctx context.Context, p *gcp.Provider) error { return put(ctx, p, "k") },
			want:   []string{"OBJECT_ARCHIVE k", "OBJECT_FINALIZE k"},
		},
		{
			name:  "copy",
			setup: func(ctx context.Context, p *gcp.Provider) error { return put(ctx, p, "k") },
			change: func(ctx context.Context, p *gcp.Provider) error {
				return p.GCS.CopyObject(ctx, eventBucket, "c", driver.CopySource{Bucket: eventBucket, Key: "k"})
			},
			want: []string{"OBJECT_FINALIZE c"},
		},
		{
			name: "multipart",
			change: func(ctx context.Context, p *gcp.Provider) error {
				up, err := p.GCS.CreateMultipartUpload(ctx, eventBucket, "m", "text/plain")
				if err != nil {
					return err
				}

				part, err := p.GCS.UploadPart(ctx, eventBucket, "m", up.UploadID, 1, []byte("v"))
				if err != nil {
					return err
				}

				return p.GCS.CompleteMultipartUpload(ctx, eventBucket, "m", up.UploadID, []driver.UploadPart{*part})
			},
			want: []string{"OBJECT_FINALIZE m"},
		},
		{
			name:  "metadata",
			setup: func(ctx context.Context, p *gcp.Provider) error { return put(ctx, p, "k") },
			change: func(ctx context.Context, p *gcp.Provider) error {
				kind := "text/html"
				_, err := p.GCS.UpdateObjectGCS(ctx, eventBucket, "k", driver.GCSObjectUpdate{ContentType: &kind}, driver.GCSPrecondition{})

				return err
			},
			want: []string{"OBJECT_METADATA_UPDATE k"},
		},
		{
			name:   "delete",
			setup:  func(ctx context.Context, p *gcp.Provider) error { return put(ctx, p, "k") },
			change: func(ctx context.Context, p *gcp.Provider) error { return p.GCS.DeleteObject(ctx, eventBucket, "k") },
			want:   []string{"OBJECT_DELETE k"},
		},
		{
			name: "delete versioned",
			setup: func(ctx context.Context, p *gcp.Provider) error {
				if err := versioned(ctx, p); err != nil {
					return err
				}

				return put(ctx, p, "k")
			},
			change: func(ctx context.Context, p *gcp.Provider) error { return p.GCS.DeleteObject(ctx, eventBucket, "k") },
			want:   []string{"OBJECT_ARCHIVE k"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := newEventProvider(t)

			if tc.setup != nil {
				if err := tc.setup(t.Context(), p); err != nil {
					t.Fatal(err)
				}

				pullEvents(t, p)
			}

			if err := tc.change(t.Context(), p); err != nil {
				t.Fatal(err)
			}

			if got := pullEvents(t, p); !slices.Equal(got, tc.want) {
				t.Errorf("events = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestLibraryObjectWriteInvokesFunction: a library write reaches a 2nd gen
// function with a storage trigger on the bucket.
func TestLibraryObjectWriteInvokesFunction(t *testing.T) {
	p := newEventProvider(t)

	const finalized = "google.cloud.storage.object.v1.finalized"

	var got []string

	p.CloudFunctions.RegisterHandler("on-write", func(_ context.Context, payload []byte) ([]byte, error) {
		var ev struct{ Type, Subject string }
		if err := json.Unmarshal(payload, &ev); err != nil {
			return nil, err
		}

		got = append(got, ev.Type+" "+ev.Subject)

		return nil, nil
	})

	if _, err := p.CloudFunctions.CreateGen2Function(t.Context(), "projects/p1/locations/us-central1/functions/on-write", sdrv.Gen2Function{
		BuildConfig: &sdrv.Gen2BuildConfig{
			Runtime: "go126", EntryPoint: "F", Source: &sdrv.Gen2Source{RepoSource: &sdrv.Gen2RepoSource{RepoName: "r"}},
		},
		EventTrigger: &sdrv.Gen2EventTrigger{
			EventType: finalized, EventFilters: []sdrv.Gen2EventFilter{{Attribute: "bucket", Value: eventBucket}},
		},
	}); err != nil {
		t.Fatal(err)
	}

	if err := p.GCS.PutObject(t.Context(), eventBucket, "k", []byte("v"), "text/plain", nil); err != nil {
		t.Fatal(err)
	}

	if want := []string{finalized + " objects/k"}; !slices.Equal(got, want) {
		t.Errorf("invocations = %v, want %v", got, want)
	}
}
