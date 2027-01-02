package gcs_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"cloud.google.com/go/storage"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/googleapi"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/inject"
	"github.com/stackshy/cloudemu/v2/features/recorder"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	gcsprovider "github.com/stackshy/cloudemu/v2/providers/gcp/gcs"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	"github.com/stackshy/cloudemu/v2/server/gcp/gcs"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"

	"github.com/stretchr/testify/assert"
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
		"ListACLGCS": func() error {
			_, err := backend.ListObjectACLGCS(ctx, "bucket", "obj", 1)
			return err
		},
		"GetACLGCS": func() error {
			_, err := backend.GetObjectACLGCS(ctx, "bucket", "obj", "allUsers", 1)
			return err
		},
		"SetACLGCS": func() error {
			_, err := backend.SetObjectACLGCS(ctx, "bucket", "obj", "insert", 1, nil)
			return err
		},
		"DeleteACLGCS": func() error { return backend.DeleteObjectACLGCS(ctx, "bucket", "obj", "allUsers", 1) },
		"LockBucketRetentionPolicyGCS": func() error {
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

// Existing rules must still reach requests that now pass extra selectors to the driver.
func TestGCSRecordedOperationNames(t *testing.T) {
	const bucket = "/storage/v1/b/intercepted"
	const acl = bucket + "/o/k/acl"
	const entry = acl + "/allUsers?generation=1"

	for _, tc := range []struct {
		op, method, path, body string
	}{
		{"BucketIAMPolicy", http.MethodGet, bucket + "/iam?optionsRequestedPolicyVersion=3", ""},
		{"LockBucketRetentionPolicyGCS", http.MethodPost, bucket + "/lockRetentionPolicy?ifMetagenerationMatch=1", ""},
		{"SetBucketExtrasGCS", http.MethodPut, bucket, "{}"},
		{"HeadObject", http.MethodHead, "/intercepted/k?generation=1", ""},
		{"HeadObjectGCS", http.MethodGet, bucket + "/o/k?generation=1", ""},
		{"ListACLGCS", http.MethodGet, acl + "?generation=1", ""},
		{"GetACLGCS", http.MethodGet, entry, ""},
		{"SetACLGCS", http.MethodPut, entry, `{"role":"READER"}`},
		{"DeleteACLGCS", http.MethodDelete, entry, ""},
	} {
		t.Run(tc.op, func(t *testing.T) {
			rec, inj := recorder.New(config.RealClock{}), inject.NewInjector()
			backend := cloudemu.NewGCP(config.WithInterceptors(rec, inj)).GCS
			require.NoError(t, backend.CreateBucket(t.Context(), "intercepted"))
			injected := cerrors.New(cerrors.PermissionDenied, "injected")
			inj.Set(inject.Rule{Native: "gcs", Operation: tc.op}, injected, inject.NewCountdown(1))

			w := serveWrapped(gcs.New(backend), tc.method, tc.path, tc.body, "")
			require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
			calls := rec.CallsFor("storage", tc.op)
			require.Len(t, calls, 1)
			require.ErrorIs(t, calls[0].Error, injected)
		})
	}
}

func TestGCSResumableOperationNames(t *testing.T) {
	rec, inj := recorder.New(config.RealClock{}), inject.NewInjector()
	backend := cloudemu.NewGCP(config.WithInterceptors(rec, inj)).GCS
	require.NoError(t, backend.CreateBucket(t.Context(), "intercepted"))
	h := gcs.New(backend)
	w := serveWrapped(h, http.MethodPost, "/upload/storage/v1/b/intercepted/o?uploadType=resumable&name=k", "{}", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	session := w.Header().Get("Location")
	require.NotEmpty(t, session)

	const appendOp, takeOp = "AppendResumableUpload", "TakeResumableUpload"
	injected := cerrors.New(cerrors.PermissionDenied, "injected")
	for _, op := range []string{appendOp, takeOp} {
		inj.Set(inject.Rule{Native: "gcs", Operation: op}, injected, inject.NewCountdown(1))
	}

	put := func(body, contentRange string, status int) {
		t.Helper()
		w := serveWrapped(h, http.MethodPut, session, body, contentRange)
		require.Equal(t, status, w.Code, w.Body.String())
	}

	put("ab", "bytes 0-1/3", http.StatusForbidden)
	put("ab", "bytes 0-1/3", http.StatusPermanentRedirect)
	require.Zero(t, rec.CallCountFor("storage", takeOp))
	put("c", "bytes 2-2/3", http.StatusForbidden)
	_, err := backend.HeadObject(t.Context(), "intercepted", "k")
	require.True(t, cerrors.IsNotFound(err))

	put("c", "bytes 2-2/3", http.StatusOK)
	w = serveWrapped(h, http.MethodGet, "/intercepted/k", "", "")
	require.Equal(t, "abc", w.Body.String())
	require.Equal(t, 4, rec.CallCountFor("storage", appendOp))
	require.Equal(t, 2, rec.CallCountFor("storage", takeOp))
}

// TestGCSListingCarriesACLs: a full-projection listing gets the ACLs from the
// listing call itself, so there is no second lookup that could fail, and leaves
// them out under uniform bucket-level access.
func TestGCSListingCarriesACLs(t *testing.T) {
	ctx := context.Background()
	inj := inject.NewInjector()
	backend := cloudemu.NewGCP(config.WithInterceptors(inj)).GCS
	require.NoError(t, backend.CreateBucket(ctx, "acls"))
	require.NoError(t, backend.PutObject(ctx, "acls", "k", []byte("x"), "", nil))

	h := gcs.New(backend)
	list := "/storage/v1/b/acls/o?projection=full"
	inj.Set(inject.Rule{Native: "gcs", Operation: "ListACLGCS"}, errors.New("injected"), inject.Always{})

	w := serveWrapped(h, http.MethodGet, list, "", "")
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"acl"`)

	on := true
	require.NoError(t, backend.SetBucketIAMConfigGCS(ctx, "acls", &on, ""))

	w = serveWrapped(h, http.MethodGet, list, "", "")
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), `"acl"`)
}

// removeAfterList is a backend that runs remove once a listing has selected its
// page, as a concurrent request could.
type removeAfterList struct {
	*gcsprovider.API

	remove func()
}

func (b *removeAfterList) ListObjects(ctx context.Context, bucket string,
	opts storagedriver.ListOptions) (*storagedriver.ListResult, error) {
	res, err := b.API.ListObjects(ctx, bucket, opts)
	b.remove()

	return res, err
}

func (b *removeAfterList) ListSoftDeletedGCS(ctx context.Context, bucket string,
	opts *storagedriver.ListOptions) (*storagedriver.ListResult, error) {
	res, err := b.API.ListSoftDeletedGCS(ctx, bucket, opts)
	b.remove()

	return res, err
}

// TestGCSListingKeepsACLOfRemovedGeneration: a generation removed right after
// the page was selected is still listed with its ACL.
func TestGCSListingKeepsACLOfRemovedGeneration(t *testing.T) {
	ctx := context.Background()
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	backend := cloudemu.NewGCP(config.WithClock(clock)).GCS

	for bucket, softDelete := range map[string]int64{"live": 0, "soft": 7 * 24 * 60 * 60} {
		require.NoError(t, backend.CreateBucket(ctx, bucket))
		require.NoError(t, backend.SetBucketSoftDeletePolicyGCS(ctx, bucket, softDelete))
		require.NoError(t, backend.PutObject(ctx, bucket, "k", []byte("x"), "", nil))
	}

	require.NoError(t, backend.DeleteObject(ctx, "soft", "k"))

	tests := []struct {
		name, target string
		remove       func()
	}{
		{
			name:   "live",
			target: "/storage/v1/b/live/o?projection=full",
			remove: func() { require.NoError(t, backend.DeleteObject(ctx, "live", "k")) },
		},
		{
			name:   "soft-deleted",
			target: "/storage/v1/b/soft/o?projection=full&softDeleted=true",
			remove: func() {
				clock.Advance(8 * 24 * time.Hour)

				_, err := backend.ListSoftDeletedGCS(ctx, "soft", &storagedriver.ListOptions{})
				require.NoError(t, err)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := gcs.New(&removeAfterList{API: backend, remove: tc.remove})

			w := serveWrapped(h, http.MethodGet, tc.target, "", "")
			assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), `"name":"k"`)
			assert.Contains(t, w.Body.String(), `"acl"`)
		})
	}
}

// TestGCSBucketCreateAndPatchState: a rejected location leaves no bucket even
// when a delete would fail, and a retention patch advances the metageneration
// once.
func TestGCSBucketCreateAndPatchState(t *testing.T) {
	ctx := context.Background()
	inj := inject.NewInjector()
	backend := cloudemu.NewGCP(config.WithGCPProjects("p1"), config.WithInterceptors(inj)).GCS
	h := gcs.New(backend)
	inj.Set(inject.Rule{Native: "gcs", Operation: "DeleteBucket"}, errors.New("injected"), inject.NewCountdown(1))

	w := serveWrapped(h, http.MethodPost, "/storage/v1/b?project=p1", `{"name":"placed","location":"mars-1"}`, "")
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	_, err := backend.GetBucketGCS(ctx, "placed")
	assert.True(t, cerrors.IsNotFound(err), "got %v", err)

	// A policy set at create is recorded under the same name as a later change.
	inj.Set(inject.Rule{Native: "gcs", Operation: "SetBucketRetentionPolicyGCS"}, errors.New("injected"), inject.NewCountdown(1))
	w = serveWrapped(h, http.MethodPost, "/storage/v1/b?project=p1",
		`{"name":"faulted","retentionPolicy":{"retentionPeriod":"10"}}`, "")
	assert.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())

	w = serveWrapped(h, http.MethodPost, "/storage/v1/b?project=p1",
		`{"name":"kept","retentionPolicy":{"retentionPeriod":"10"}}`, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"metageneration":"1"`)

	w = serveWrapped(h, http.MethodPatch, "/storage/v1/b/kept", `{"retentionPolicy":{"retentionPeriod":"20"}}`, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"metageneration":"2"`)
}
