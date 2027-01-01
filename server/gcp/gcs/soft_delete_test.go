package gcs_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"cloud.google.com/go/storage"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/iterator"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// newParityClient serves a fresh GCP emulator and returns a real storage client
// and the server URL.
func newParityClient(t *testing.T) (*storage.Client, string) {
	t.Helper()

	cloudP := cloudemu.NewGCP(config.WithGCPProjects("p1"))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{Storage: cloudP.GCS}))
	t.Cleanup(ts.Close)

	client, err := storage.NewClient(context.Background(),
		option.WithEndpoint(ts.URL+"/storage/v1/"), option.WithoutAuthentication(), option.WithHTTPClient(ts.Client()))
	if err != nil {
		t.Fatalf("storage.NewClient: %v", err)
	}

	t.Cleanup(func() { _ = client.Close() })

	return client, ts.URL
}

func parityBucket(t *testing.T, c *storage.Client, name string, attrs *storage.BucketAttrs) *storage.BucketHandle {
	t.Helper()

	b := c.Bucket(name)
	if err := b.Create(context.Background(), "p1", attrs); err != nil {
		t.Fatalf("create %s: %v", name, err)
	}

	return b
}

func write(t *testing.T, o *storage.ObjectHandle, data string) *storage.ObjectAttrs {
	t.Helper()

	w := o.NewWriter(context.Background())
	_, _ = io.WriteString(w, data)

	if err := w.Close(); err != nil {
		t.Fatalf("write %s: %v", o.ObjectName(), err)
	}

	return w.Attrs()
}

func wantAPIError(t *testing.T, err error, code int, reason string) {
	t.Helper()

	var apiErr *googleapi.Error
	if !errors.As(err, &apiErr) {
		t.Fatalf("got %v, want HTTP %d %s", err, code, reason)
	}

	if apiErr.Code != code {
		t.Fatalf("code = %d (%s), want %d %s", apiErr.Code, apiErr.Message, code, reason)
	}

	if reason != "" && (len(apiErr.Errors) == 0 || apiErr.Errors[0].Reason != reason) {
		t.Fatalf("errors = %+v, want reason %s", apiErr.Errors, reason)
	}
}

func TestSDKSoftDeleteAndRestore(t *testing.T) {
	ctx := context.Background()
	c, _ := newParityClient(t)
	b := parityBucket(t, c, "soft-bkt", nil)

	attrs, err := b.Attrs(ctx)
	if err != nil {
		t.Fatal(err)
	}

	if attrs.SoftDeletePolicy == nil || attrs.SoftDeletePolicy.RetentionDuration != 7*24*time.Hour {
		t.Fatalf("default soft delete policy = %+v, want 7 days", attrs.SoftDeletePolicy)
	}

	o := b.Object("a.txt")
	first := write(t, o, "one")
	write(t, o, "two") // overwrite soft-deletes generation one

	if err := o.Delete(ctx); err != nil {
		t.Fatal(err)
	}

	var gens []int64

	it := b.Objects(ctx, &storage.Query{SoftDeleted: true})

	for {
		a, err := it.Next()
		if errors.Is(err, iterator.Done) {
			break
		}

		if err != nil {
			t.Fatal(err)
		}

		if a.SoftDeleteTime.IsZero() || a.HardDeleteTime.Sub(a.SoftDeleteTime) != 7*24*time.Hour {
			t.Fatalf("soft delete times = %v %v", a.SoftDeleteTime, a.HardDeleteTime)
		}

		gens = append(gens, a.Generation)
	}

	if len(gens) != 2 {
		t.Fatalf("soft-deleted generations = %v, want 2", gens)
	}

	if _, err := o.Generation(first.Generation).SoftDeleted().Attrs(ctx); err != nil {
		t.Fatalf("get soft-deleted: %v", err)
	}

	restored, err := o.Generation(first.Generation).Restore(ctx, &storage.RestoreOptions{})
	if err != nil {
		t.Fatalf("restore: %v", err)
	}

	if restored.Generation == first.Generation || restored.Size != 3 {
		t.Fatalf("restored = gen %d size %d", restored.Generation, restored.Size)
	}

	_, err = o.Generation(restored.Generation).Restore(ctx, &storage.RestoreOptions{})
	wantAPIError(t, err, http.StatusPreconditionFailed, "objectNotSoftDeleted")

	if _, err := b.Update(ctx, storage.BucketAttrsToUpdate{
		SoftDeletePolicy: &storage.SoftDeletePolicy{RetentionDuration: 0},
	}); err != nil {
		t.Fatal(err)
	}

	// Soft-deleted before the policy was disabled: still restorable.
	if _, err := o.Generation(first.Generation).Restore(ctx, &storage.RestoreOptions{}); err != nil {
		t.Fatalf("restore after disabling: %v", err)
	}

	_, err = o.Generation(first.Generation+999).Restore(ctx, &storage.RestoreOptions{})
	wantAPIError(t, err, http.StatusPreconditionFailed, "softDeletePolicyNotSet")

	_, err = b.Update(ctx, storage.BucketAttrsToUpdate{
		SoftDeletePolicy: &storage.SoftDeletePolicy{RetentionDuration: time.Hour},
	})
	wantAPIError(t, err, http.StatusBadRequest, "invalid")
}

func TestSDKObjectRetention(t *testing.T) {
	ctx := context.Background()
	c, _ := newParityClient(t)

	b := c.Bucket("lock-bkt").SetObjectRetention(true)
	if err := b.Create(ctx, "p1", nil); err != nil {
		t.Fatal(err)
	}

	attrs, err := b.Attrs(ctx)
	if err != nil || attrs.ObjectRetentionMode != "Enabled" {
		t.Fatalf("ObjectRetentionMode = %q %v", attrs.ObjectRetentionMode, err)
	}

	o := b.Object("k")
	write(t, o, "data")

	until := time.Now().Add(time.Hour).UTC().Truncate(time.Second)

	got, err := o.Update(ctx, storage.ObjectAttrsToUpdate{
		Retention: &storage.ObjectRetention{Mode: "Unlocked", RetainUntil: until},
	})
	if err != nil {
		t.Fatal(err)
	}

	if got.Retention == nil || !got.Retention.RetainUntil.Equal(until) || got.RetentionExpirationTime.IsZero() {
		t.Fatalf("retention = %+v expiration %v", got.Retention, got.RetentionExpirationTime)
	}

	wantAPIError(t, o.Delete(ctx), http.StatusForbidden, "retentionPolicyNotMet")

	_, err = o.Update(ctx, storage.ObjectAttrsToUpdate{Retention: &storage.ObjectRetention{}})
	wantAPIError(t, err, http.StatusForbidden, "forbidden")

	if _, err := o.OverrideUnlockedRetention(true).Update(ctx,
		storage.ObjectAttrsToUpdate{Retention: &storage.ObjectRetention{}}); err != nil {
		t.Fatalf("remove with override: %v", err)
	}

	if err := o.Delete(ctx); err != nil {
		t.Fatalf("delete after removal: %v", err)
	}

	plain := parityBucket(t, c, "plain-bkt", nil).Object("k")
	write(t, plain, "data")
	_, err = plain.Update(ctx, storage.ObjectAttrsToUpdate{
		Retention: &storage.ObjectRetention{Mode: "Unlocked", RetainUntil: until},
	})
	wantAPIError(t, err, http.StatusBadRequest, "invalid")
}
