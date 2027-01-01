package blobstorage_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// serveRaw drives the handler directly so the test sees the header map and
// body exactly as written, before any client canonicalises or lower-cases them.
func serveRaw(t *testing.T, h http.Handler, method, target string, hdr map[string]string, body string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(method, target, strings.NewReader(body))
	for k, v := range hdr {
		req.Header[k] = []string{v}
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code >= http.StatusBadRequest {
		t.Fatalf("%s %s: %d %s", method, target, rec.Code, rec.Body.String())
	}

	return rec
}

// Metadata names come back lower-case, as real Azure returns the usual
// all-lowercase names, in the raw response headers and the raw XML listings.
func TestMetadataNamesStayLowercase(t *testing.T) {
	h := azureserver.New(azureserver.Drivers{BlobStorage: cloudemu.NewAzure().BlobStorage})
	meta := map[string]string{"x-ms-meta-author": "me", "x-ms-meta-createdBy": "x"}

	serveRaw(t, h, http.MethodPut, "/mctr?restype=container", meta, "")

	rec := serveRaw(t, h, http.MethodGet, "/mctr?restype=container", nil, "")
	for _, name := range []string{"x-ms-meta-author", "x-ms-meta-createdby"} {
		if _, ok := rec.Result().Header[name]; !ok {
			t.Errorf("container properties: header %q missing in %v", name, rec.Result().Header)
		}
	}

	rec = serveRaw(t, h, http.MethodGet, "/?comp=list&include=metadata", nil, "")
	if body := rec.Body.String(); !strings.Contains(body, "<author>me</author>") || !strings.Contains(body, "<createdby>x</createdby>") {
		t.Errorf("list containers metadata not lower-case: %s", body)
	}

	blobHdr := map[string]string{"x-ms-blob-type": "BlockBlob", "x-ms-meta-Author": "me"}
	serveRaw(t, h, http.MethodPut, "/mctr/b.txt", blobHdr, "hi")

	rec = serveRaw(t, h, http.MethodHead, "/mctr/b.txt", nil, "")
	if _, ok := rec.Result().Header["x-ms-meta-author"]; !ok {
		t.Errorf("blob properties: x-ms-meta-author missing in %v", rec.Result().Header)
	}

	rec = serveRaw(t, h, http.MethodGet, "/mctr?restype=container&comp=list&include=metadata", nil, "")
	if body := rec.Body.String(); !strings.Contains(body, "<author>me</author>") {
		t.Errorf("list blobs metadata not lower-case: %s", body)
	}
}
