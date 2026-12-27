package gcs_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/chaos"
	"github.com/stackshy/cloudemu/v2/server/gcp/gcs"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// plainBucket hides every optional capability of the backend it wraps.
type plainBucket struct{ storagedriver.Bucket }

// newWrappedHandler serves a GCS backend behind the chaos wrapper, with one
// bucket named "wrapped".
func newWrappedHandler(t *testing.T) (http.Handler, *chaos.Engine) {
	t.Helper()

	engine := chaos.New(config.RealClock{})
	t.Cleanup(engine.Stop)

	backend := cloudemu.NewGCP().GCS
	require.NoError(t, backend.CreateBucket(context.Background(), "wrapped"))

	return gcs.New(chaos.WrapBucket(backend, engine)), engine
}

func serveWrapped(h http.Handler, method, target, body, contentRange string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if contentRange != "" {
		req.Header.Set("Content-Range", contentRange)
	}

	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	return w
}

func TestWrappedBackendChecksBucket(t *testing.T) {
	h, _ := newWrappedHandler(t)

	for name, tc := range map[string]struct {
		method, target string
		status         int
		want           string
	}{
		"resumable start, missing bucket": {
			http.MethodPost, "/upload/storage/v1/b/nope/o?uploadType=resumable&name=x", http.StatusNotFound, "bucket nope not found",
		},
		"conditional patch, missing bucket": {
			http.MethodPatch, "/storage/v1/b/nope?ifMetagenerationMatch=5", http.StatusNotFound, "bucket nope not found",
		},
		"patch, missing bucket": {http.MethodPatch, "/storage/v1/b/nope", http.StatusNotFound, "bucket nope not found"},
		"conditional delete, missing bucket": {
			http.MethodDelete, "/storage/v1/b/nope?ifMetagenerationMatch=5", http.StatusNotFound, "bucket nope not found",
		},
		"stale patch": {
			http.MethodPatch, "/storage/v1/b/wrapped?ifMetagenerationMatch=5", http.StatusPreconditionFailed,
			"conditionNotMet: ifMetagenerationMatch",
		},
		"stale delete": {
			http.MethodDelete, "/storage/v1/b/wrapped?ifMetagenerationNotMatch=1", http.StatusPreconditionFailed,
			"conditionNotMet: ifMetagenerationNotMatch",
		},
		"current patch":   {http.MethodPatch, "/storage/v1/b/wrapped?ifMetagenerationMatch=1", http.StatusOK, `"name":"wrapped"`},
		"resumable start": {http.MethodPost, "/upload/storage/v1/b/wrapped/o?uploadType=resumable&name=x", http.StatusOK, ""},
	} {
		t.Run(name, func(t *testing.T) {
			w := serveWrapped(h, tc.method, tc.target, "{}", "")
			assert.Equal(t, tc.status, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), tc.want)
		})
	}
}

func TestWrappedBackendStalePatchChangesNothing(t *testing.T) {
	h, _ := newWrappedHandler(t)

	w := serveWrapped(h, http.MethodPatch, "/storage/v1/b/wrapped?ifMetagenerationMatch=5", `{"labels":{"stale":"yes"}}`, "")
	require.Equal(t, http.StatusPreconditionFailed, w.Code, w.Body.String())

	w = serveWrapped(h, http.MethodGet, "/storage/v1/b/wrapped", "", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), "stale")
}

func TestWrappedBackendChecksIAMPolicy(t *testing.T) {
	const conditional = `"bindings":[{"role":"roles/storage.objectViewer","members":["user:a@example.com"],` +
		`"condition":{"title":"t","expression":"true"}}]}`

	h, _ := newWrappedHandler(t)

	for name, tc := range map[string]struct {
		body   string
		status int
		want   string
	}{
		"condition without version": {
			`{` + conditional, http.StatusBadRequest,
			"The policy version is 1, but bindings with a condition need version 3 or greater.",
		},
		"condition with version 3": {`{"version":3,` + conditional, http.StatusOK, `"version":3`},
		"default version":          {`{"etag":"CAE=","bindings":[]}`, http.StatusOK, `"version":1`},
		"etag is kept":             {`{"etag":"CAE=","bindings":[]}`, http.StatusOK, `"etag":"CAE="`},
	} {
		t.Run(name, func(t *testing.T) {
			w := serveWrapped(h, http.MethodPut, "/storage/v1/b/wrapped/iam", tc.body, "")
			assert.Equal(t, tc.status, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), tc.want)
		})
	}
}

// TestWrappedBackendChecksLifecycle covers the lifecycle checks behind the chaos
// wrapper, and the decoding on a backend without any checks.
func TestWrappedBackendChecksLifecycle(t *testing.T) {
	const rule = `{"lifecycle":{"rule":[{"action":{"type":"Delete"},"condition":`

	wrapped, _ := newWrappedHandler(t)

	backend := cloudemu.NewGCP().GCS
	require.NoError(t, backend.CreateBucket(context.Background(), "wrapped"))

	plain := gcs.New(plainBucket{backend})

	for name, tc := range map[string]struct {
		h         http.Handler
		condition string
		status    int
		want      string
	}{
		"wrapped, unknown condition": {wrapped, `{"bogusCond":1}`, http.StatusBadRequest, "bogusCond"},
		"wrapped, valid":             {wrapped, `{"age":30}`, http.StatusOK, `"condition":{"age":30}`},
		"plain, wrong type":          {plain, `{"age":"old"}`, http.StatusBadRequest, "age"},
		"plain, valid":               {plain, `{"age":30}`, http.StatusOK, `"condition":{"age":30}`},
	} {
		t.Run(name, func(t *testing.T) {
			w := serveWrapped(tc.h, http.MethodPatch, "/storage/v1/b/wrapped", rule+tc.condition+`}]}}`, "")
			assert.Equal(t, tc.status, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), tc.want)
		})
	}
}

func TestWrappedBackendChecksUploadChunks(t *testing.T) {
	h, _ := newWrappedHandler(t)

	w := serveWrapped(h, http.MethodPost, "/upload/storage/v1/b/wrapped/o?uploadType=resumable&name=obj", "{}", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	session := w.Header().Get("Location")
	require.NotEmpty(t, session)

	for _, step := range []struct {
		name, body, contentRange string
		status                   int
		want                     string
	}{
		{"short chunk", "abc", "bytes 0-4/5", http.StatusBadRequest, "There were 3 byte(s) in the request body."},
		{"first chunk", "abc", "bytes 0-2/*", http.StatusPermanentRedirect, ""},
		{"total below held", "", "bytes */2", http.StatusBadRequest, "The upload already holds 3 byte(s)"},
		{"last chunk", "de", "bytes 3-4/5", http.StatusOK, `"size":"5"`},
	} {
		w = serveWrapped(h, http.MethodPut, session, step.body, step.contentRange)
		require.Equal(t, step.status, w.Code, "%s: %s", step.name, w.Body.String())
		assert.Contains(t, w.Body.String(), step.want, step.name)
	}

	w = serveWrapped(h, http.MethodGet, "/storage/v1/b/wrapped/o/obj?alt=media", "", "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "abcde", w.Body.String())
}

// TestWrappedBackendKeepsFaults checks that the checks passed through the chaos
// wrapper do not open a way around the injected faults.
func TestWrappedBackendKeepsFaults(t *testing.T) {
	h, engine := newWrappedHandler(t)

	const (
		upload = "/upload/storage/v1/b/wrapped/o?uploadType=media&name=obj"
		start  = "/upload/storage/v1/b/wrapped/o?uploadType=resumable&name=obj"
		read   = "/storage/v1/b/wrapped/o/obj?alt=media"
		bucket = "/storage/v1/b/wrapped"
	)

	w := serveWrapped(h, http.MethodPost, upload, "before", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	outage := engine.Apply(chaos.ServiceOutage("storage", time.Hour))

	for _, req := range [][3]string{
		{http.MethodPost, upload, "during"},
		{http.MethodGet, read, ""},
		{http.MethodPost, start, "{}"},
		{http.MethodPatch, bucket, `{"labels":{"during":"yes"}}`},
	} {
		w = serveWrapped(h, req[0], req[1], req[2], "")
		assert.Equal(t, http.StatusInternalServerError, w.Code, "%s %s: %s", req[0], req[1], w.Body.String())
		assert.Contains(t, w.Body.String(), "service unavailable (chaos)", "%s %s", req[0], req[1])
	}

	outage.Stop()

	w = serveWrapped(h, http.MethodGet, read, "", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "before", w.Body.String())

	w = serveWrapped(h, http.MethodGet, bucket, "", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), "during")
}

// TestPlainBackendMissingBucket covers a backend with none of the optional
// capabilities: a missing bucket is still a 404.
func TestPlainBackendMissingBucket(t *testing.T) {
	backend := cloudemu.NewGCP().GCS
	require.NoError(t, backend.CreateBucket(context.Background(), "plain"))

	h := gcs.New(plainBucket{backend})

	for bucket, status := range map[string]int{"nope": http.StatusNotFound, "plain": http.StatusOK} {
		w := serveWrapped(h, http.MethodPost, "/upload/storage/v1/b/"+bucket+"/o?uploadType=resumable&name=x", "{}", "")
		assert.Equal(t, status, w.Code, w.Body.String())

		w = serveWrapped(h, http.MethodPatch, "/storage/v1/b/"+bucket, "{}", "")
		assert.Equal(t, status, w.Code, w.Body.String())
	}
}

// TestPlainBackendResumableUpload uploads to a backend that checks no chunks: a
// range past the held bytes stores nothing, and a request without a
// Content-Range completes the object.
func TestPlainBackendResumableUpload(t *testing.T) {
	backend := cloudemu.NewGCP().GCS
	require.NoError(t, backend.CreateBucket(context.Background(), "plain"))

	h := gcs.New(plainBucket{backend})

	w := serveWrapped(h, http.MethodPost, "/upload/storage/v1/b/plain/o?uploadType=resumable&name=obj", "{}", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	session := w.Header().Get("Location")

	w = serveWrapped(h, http.MethodPut, session, "", "bytes 5-9/10")
	require.Equal(t, http.StatusPermanentRedirect, w.Code, w.Body.String())
	assert.Empty(t, w.Header().Get("Range"))

	w = serveWrapped(h, http.MethodPut, session, "hello", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	w = serveWrapped(h, http.MethodGet, "/storage/v1/b/plain/o/obj?alt=media", "", "")
	assert.Equal(t, "hello", w.Body.String())
}

// vanishingBucket is a GCS backend whose buckets are deleted right after they
// are listed, as by a second client.
type vanishingBucket struct {
	storagedriver.Bucket
	storagedriver.GCSExtensions
}

func (b vanishingBucket) ListBuckets(ctx context.Context) ([]storagedriver.BucketInfo, error) {
	buckets, err := b.Bucket.ListBuckets(ctx)
	if err != nil {
		return nil, err
	}

	for _, bucket := range buckets {
		if err := b.DeleteBucket(ctx, bucket.Name); err != nil {
			return nil, err
		}
	}

	return buckets, nil
}

// TestGetIAMPolicyBucketDeletedDuringRequest covers a bucket that is deleted
// between the lookup of the bucket and the read of its policy.
func TestGetIAMPolicyBucketDeletedDuringRequest(t *testing.T) {
	backend := cloudemu.NewGCP().GCS
	require.NoError(t, backend.CreateBucket(context.Background(), "gone"))

	h := gcs.New(vanishingBucket{Bucket: backend, GCSExtensions: backend})

	w := serveWrapped(h, http.MethodGet, "/storage/v1/b/gone/iam", "", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.JSONEq(t, `{"kind":"storage#policy","resourceId":"projects/_/buckets/gone","version":1,"bindings":[],"etag":"CAE="}`,
		w.Body.String())

	w = serveWrapped(h, http.MethodGet, "/storage/v1/b/gone/iam", "", "")
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
}
