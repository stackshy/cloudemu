package s3

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// crudQueryKeys are the query keys S3 bucket CRUD takes: the ListObjects and
// ListObjectsV2 request parameters of the S3 API reference, the SDK's x-id,
// and the query authentication keys of a presigned URL (SigV4 and SigV2).
var crudQueryKeys = []string{
	"list-type", "prefix", "delimiter", "max-keys", "continuation-token", "start-after", "encoding-type",
	"fetch-owner", "marker", "x-id",
	"X-Amz-Algorithm", "X-Amz-Credential", "X-Amz-Date", "X-Amz-Expires", "X-Amz-SignedHeaders",
	"X-Amz-Signature", "X-Amz-Security-Token",
	"AWSAccessKeyId", "Signature", "Expires",
}

// TestClassifyBucketCRUDQueryKeys: a bucket GET, PUT or DELETE reaches
// ListObjects, CreateBucket or DeleteBucket with any allowlisted key, and the
// allowlist is exactly the documented set.
func TestClassifyBucketCRUDQueryKeys(t *testing.T) {
	var got []string
	for k := range bucketCRUDQueryKeys {
		got = append(got, k)
	}

	slices.Sort(got)

	want := slices.Clone(crudQueryKeys)
	slices.Sort(want)

	if !slices.Equal(got, want) {
		t.Fatalf("bucketCRUDQueryKeys = %v, want %v", got, want)
	}

	methods := map[string]opID{
		http.MethodGet: opListObjects, http.MethodPut: opCreateBucket, http.MethodDelete: opDeleteBucket, http.MethodHead: opHeadBucket,
	}

	for _, key := range crudQueryKeys {
		for method, want := range methods {
			req := httptest.NewRequest(method, "/b?"+key+"=v", http.NoBody)
			if op, _ := classify(req); op != want {
				t.Errorf("%s /b?%s=v: classify = %s, want %s", method, key, op, want)
			}
		}
	}

	all := "/b?" + strings.Join(crudQueryKeys, "=v&") + "=v"
	if op, _ := classify(httptest.NewRequest(http.MethodGet, all, http.NoBody)); op != opListObjects {
		t.Errorf("GET with every allowlisted key: classify = %s, want %s", op, opListObjects)
	}
}

// TestClassifyUnknownBucketSubresource: a bucket GET, PUT, DELETE or POST with
// a key no bucket operation takes names a sub-resource the handler does not
// serve. It answers 501 NotImplemented and never reaches bucket CRUD, alone or
// next to allowlisted keys.
func TestClassifyUnknownBucketSubresource(t *testing.T) {
	targets := []string{"/b?inventory&id=x", "/b?abac", "/b?frobnicate=1", "/b?list-type=2&analytics", "/b?prefix=a&x-id=Frob&inventory"}

	for _, target := range targets {
		for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete, http.MethodPost} {
			if op, _ := classify(httptest.NewRequest(method, target, http.NoBody)); op != opNotImplemented {
				t.Errorf("%s %s: classify = %s, want %s", method, target, op, opNotImplemented)
			}
		}

		// HeadBucket has no side effect and no body to confuse a client.
		if op, _ := classify(httptest.NewRequest(http.MethodHead, target, http.NoBody)); op != opHeadBucket {
			t.Errorf("HEAD %s: classify = %s, want %s", target, op, opHeadBucket)
		}
	}

	// CreateBucketMetadataTableConfiguration is a POST sub-resource this
	// handler does not serve; a bare POST is no bucket operation at all.
	if op, _ := classify(httptest.NewRequest(http.MethodPost, "/b?metadataTable", http.NoBody)); op != opNotImplemented {
		t.Errorf("POST /b?metadataTable: classify = %s, want %s", op, opNotImplemented)
	}

	for _, target := range []string{"/b", "/b?x-id=Frob"} {
		if op, _ := classify(httptest.NewRequest(http.MethodPost, target, http.NoBody)); op != opNotAllowed {
			t.Errorf("POST %s: classify = %s, want %s", target, op, opNotAllowed)
		}
	}
}

// TestUnknownBucketSubresourceAnswer pins the S3 answer for a sub-resource the
// handler does not serve: 501 NotImplemented in S3 XML, before the driver is
// called.
func TestUnknownBucketSubresourceAnswer(t *testing.T) {
	rec := httptest.NewRecorder()
	New(nil).ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/b?analytics&id=x", http.NoBody))

	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("status = %d, want 501: %s", rec.Code, rec.Body)
	}

	body := rec.Body.String()
	for _, want := range []string{"<Code>NotImplemented</Code>", "<Message>" + msgNotImplemented + "</Message>"} {
		if !strings.Contains(body, want) {
			t.Errorf("body %s does not contain %s", body, want)
		}
	}
}
