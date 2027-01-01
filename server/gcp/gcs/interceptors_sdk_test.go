package gcs_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"cloud.google.com/go/storage"
	"google.golang.org/api/googleapi"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/inject"
	"github.com/stackshy/cloudemu/v2/features/recorder"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestSDKInterceptorsOnProvider: an error injected on the provider reaches the
// SDK, and the recorder on the same provider holds the call with that error.
func TestSDKInterceptorsOnProvider(t *testing.T) {
	rec, inj := recorder.New(config.RealClock{}), inject.NewInjector()
	cloud := cloudemu.NewGCP(config.WithGCPProjects("p1"), config.WithInterceptors(rec, inj))

	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{Storage: cloud.GCS}))
	t.Cleanup(ts.Close)

	client, err := storage.NewClient(t.Context(), sdkconfig.GCP(ts.URL+"/storage/v1/", ts.Client(), "")...)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = client.Close() })
	client.SetRetry(storage.WithPolicy(storage.RetryNever))

	bucket := client.Bucket("intercepted")
	injected := cerrors.New(cerrors.FailedPrecondition, "injected")

	if err := bucket.Create(t.Context(), "p1", nil); err != nil {
		t.Fatal(err)
	}

	w := bucket.Object("k").NewWriter(t.Context())
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	inj.Set(inject.Rule{Native: "gcs", Operation: "DeleteObjectGCS"}, injected, inject.NewCountdown(1))

	var ge *googleapi.Error
	if err := bucket.Object("k").Delete(t.Context()); !errors.As(err, &ge) || ge.Code != http.StatusConflict {
		t.Fatalf("Delete with the error injected: %v, want 409", err)
	}

	if err := bucket.Object("k").Delete(t.Context()); err != nil {
		t.Fatalf("Delete after the injected error: %v", err)
	}

	calls := rec.CallsFor("storage", "DeleteObjectGCS")
	if len(calls) != 2 || !errors.Is(calls[0].Error, injected) || calls[1].Error != nil {
		t.Fatalf("recorded DeleteObjectGCS calls = %+v, want the injected error, then a success", calls)
	}
}

// TestGCSValidationInterceptors checks that validation, object ACL and
// retention lock operations are recorded and can have failures injected.
func TestGCSValidationInterceptors(t *testing.T) {
	rec, inj := recorder.New(config.RealClock{}), inject.NewInjector()
	backend := cloudemu.NewGCP(config.WithInterceptors(rec, inj)).GCS
	ctx := t.Context()
	injected := cerrors.New(cerrors.Unavailable, "injected")

	for name, call := range map[string]func() error{
		"ValidateStorageClassGCS": func() error { return backend.ValidateStorageClassGCS(ctx, "STANDARD") },
		"ValidateEncryptionGCS":   func() error { return backend.ValidateEncryptionGCS(ctx, nil) },
		"ListObjectACLGCS": func() error {
			_, err := backend.ListObjectACLGCS(ctx, "bucket", "obj", 1)
			return err
		},
		"GetObjectACLGCS": func() error {
			_, err := backend.GetObjectACLGCS(ctx, "bucket", "obj", "allUsers", 1)
			return err
		},
		"SetObjectACLGCS": func() error {
			_, err := backend.SetObjectACLGCS(ctx, "bucket", "obj", "insert", 1, nil)
			return err
		},
		"DeleteObjectACLGCS": func() error { return backend.DeleteObjectACLGCS(ctx, "bucket", "obj", "allUsers", 1) },
		"LockBucketRetentionPolicyIfGCS": func() error {
			return backend.LockBucketRetentionPolicyIfGCS(ctx, "bucket", nil)
		},
	} {
		inj.Set(inject.Rule{Native: "gcs", Operation: name}, injected, inject.NewCountdown(1))
		if err := call(); !errors.Is(err, injected) {
			t.Errorf("%s returned %v, want injected failure", name, err)
		}

		calls := rec.CallsFor("storage", name)
		if len(calls) != 1 || !errors.Is(calls[0].Error, injected) {
			t.Errorf("recorded %s calls = %+v", name, calls)
		}
	}
}
