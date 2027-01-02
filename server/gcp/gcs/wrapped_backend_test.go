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

// newWrappedHandler serves a GCS backend behind the chaos interceptor, with one
// bucket named "wrapped".
func newWrappedHandler(t *testing.T) (http.Handler, *chaos.Engine) {
	t.Helper()

	engine := chaos.New(config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)))
	t.Cleanup(engine.Stop)

	backend := cloudemu.NewGCP(config.WithInterceptors(engine)).GCS
	require.NoError(t, backend.CreateBucket(context.Background(), "wrapped"))

	return gcs.New(backend), engine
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
	for name, tc := range map[string]struct {
		method, target string
		status         int
		want           string
	}{
		"resumable start, missing bucket": {
			http.MethodPost, "/upload/storage/v1/b/nope/o?uploadType=resumable&name=x", http.StatusNotFound, "bucket nope not found",
		},
		"conditional patch, missing bucket": {
			http.MethodPatch, "/storage/v1/b/nope?ifMetagenerationMatch=5", http.StatusNotFound, `bucket \"nope\" not found`,
		},
		"patch, missing bucket": {http.MethodPatch, "/storage/v1/b/nope", http.StatusNotFound, `bucket \"nope\" not found`},
		"conditional delete, missing bucket": {
			http.MethodDelete, "/storage/v1/b/nope?ifMetagenerationMatch=5", http.StatusNotFound, `bucket \"nope\" not found`,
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
			h, _ := newWrappedHandler(t)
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
		"default version":          {`{"bindings":[]}`, http.StatusOK, `"version":1`},
		"etag is minted":           {`{"bindings":[]}`, http.StatusOK, `"etag":`},
	} {
		t.Run(name, func(t *testing.T) {
			h, _ := newWrappedHandler(t)
			uniform := serveWrapped(h, http.MethodPatch, "/storage/v1/b/wrapped",
				`{"iamConfiguration":{"uniformBucketLevelAccess":{"enabled":true}}}`, "")
			require.Equal(t, http.StatusOK, uniform.Code, uniform.Body.String())

			w := serveWrapped(h, http.MethodPut, "/storage/v1/b/wrapped/iam", tc.body, "")
			assert.Equal(t, tc.status, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), tc.want)
		})
	}
}

// TestWrappedBackendChecksLifecycle covers the lifecycle checks behind the chaos
// wrapper, and the capability gate on a plain backend.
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
		"plain, wrong type":          {plain, `{"age":"old"}`, http.StatusNotImplemented, "does not serve Cloud Storage"},
		"plain, valid":               {plain, `{"age":30}`, http.StatusNotImplemented, "does not serve Cloud Storage"},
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
		assert.Equal(t, http.StatusServiceUnavailable, w.Code, "%s %s: %s", req[0], req[1], w.Body.String())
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

// TestPlainBackendMissingBucket checks the GCS capability gate even for missing buckets.
func TestPlainBackendMissingBucket(t *testing.T) {
	h := gcs.New(plainBucket{cloudemu.NewGCP().GCS})
	for _, path := range []string{"/upload/storage/v1/b/nope/o?uploadType=resumable&name=x", "/storage/v1/b/nope"} {
		w := serveWrapped(h, http.MethodPost, path, "{}", "")
		assert.Equal(t, http.StatusNotImplemented, w.Code, w.Body.String())
	}
}

// A gap must not close a session. A request without Content-Range completes it.
func TestWrappedBackendResumableUpload(t *testing.T) {
	h, _ := newWrappedHandler(t)
	w := serveWrapped(h, http.MethodPost, "/upload/storage/v1/b/wrapped/o?uploadType=resumable&name=obj", "{}", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	session := w.Header().Get("Location")
	w = serveWrapped(h, http.MethodPut, session, "world", "bytes 5-9/10")
	require.Equal(t, http.StatusPermanentRedirect, w.Code, w.Body.String())
	assert.Empty(t, w.Header().Get("Range"))
	w = serveWrapped(h, http.MethodPut, session, "hello", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = serveWrapped(h, http.MethodGet, "/storage/v1/b/wrapped/o/obj?alt=media", "", "")
	assert.Equal(t, "hello", w.Body.String())
}

// vanishingBucket is a GCS backend whose buckets are deleted right after they
// are read, as by a second client.
type vanishingBucket struct {
	storagedriver.Bucket
	storagedriver.GCSExtensions
}

func (b vanishingBucket) GetBucketGCS(ctx context.Context, name string) (*storagedriver.BucketInfo, error) {
	info, err := b.GCSExtensions.GetBucketGCS(ctx, name)
	if err != nil {
		return nil, err
	}
	return info, b.DeleteBucket(ctx, name)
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
