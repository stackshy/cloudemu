package blobstorage_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/pageblob"
)

// TestSDKSetTagsPreservesContent proves the data-corruption bug is gone: Set
// Blob Tags stores tags and leaves the blob body untouched (the old
// fall-through wrote the tags XML over the blob content).
func TestSDKSetTagsPreservesContent(t *testing.T) {
	e := newBlobEnv(t)
	ctx := context.Background()

	body := []byte("original-value")
	if _, err := e.svc.UploadBuffer(ctx, "ctr1", "k1", body, nil); err != nil {
		t.Fatalf("UploadBuffer: %v", err)
	}

	bc := e.blob(t, "/ctr1/k1")

	if _, err := bc.SetTags(ctx, map[string]string{"env": "prod", "team": "payments"}, nil); err != nil {
		t.Fatalf("SetTags: %v", err)
	}

	if got := e.download(t, "k1"); got != string(body) {
		t.Fatalf("blob body corrupted by SetTags: got %q, want %q", got, body)
	}
}

// TestSDKSetAndGetTagsRoundTrip proves SetTags/GetTags round-trip the tag set.
func TestSDKSetAndGetTagsRoundTrip(t *testing.T) {
	e := newBlobEnv(t)
	ctx := context.Background()

	if _, err := e.svc.UploadBuffer(ctx, "ctr1", "k1", []byte("payload"), nil); err != nil {
		t.Fatalf("UploadBuffer: %v", err)
	}

	bc := e.blob(t, "/ctr1/k1")

	want := map[string]string{"env": "prod", "team": "payments"}
	if _, err := bc.SetTags(ctx, want, nil); err != nil {
		t.Fatalf("SetTags: %v", err)
	}

	resp, err := bc.GetTags(ctx, nil)
	if err != nil {
		t.Fatalf("GetTags: %v", err)
	}

	got := map[string]string{}
	for _, tag := range resp.BlobTagSet {
		if tag.Key != nil && tag.Value != nil {
			got[*tag.Key] = *tag.Value
		}
	}

	if len(got) != len(want) {
		t.Fatalf("tag count = %d, want %d (%v)", len(got), len(want), got)
	}

	for k, v := range want {
		if got[k] != v {
			t.Errorf("tag %q = %q, want %q", k, got[k], v)
		}
	}
}

// TestSetTagsEmptyClearsTags proves an empty tag set clears the blob's tags
// without touching its body.
func TestSetTagsEmptyClearsTags(t *testing.T) {
	e := newBlobEnv(t)
	ctx := context.Background()

	if _, err := e.svc.UploadBuffer(ctx, "ctr1", "k1", []byte("keep-me"), nil); err != nil {
		t.Fatalf("UploadBuffer: %v", err)
	}

	bc := e.blob(t, "/ctr1/k1")

	if _, err := bc.SetTags(ctx, map[string]string{"env": "prod"}, nil); err != nil {
		t.Fatalf("SetTags: %v", err)
	}

	if _, err := bc.SetTags(ctx, map[string]string{}, nil); err != nil {
		t.Fatalf("SetTags (clear): %v", err)
	}

	resp, err := bc.GetTags(ctx, nil)
	if err != nil {
		t.Fatalf("GetTags: %v", err)
	}

	if len(resp.BlobTagSet) != 0 {
		t.Errorf("tags not cleared: %v", resp.BlobTagSet)
	}

	if got := e.download(t, "k1"); got != "keep-me" {
		t.Errorf("blob body altered by tag clear: got %q, want keep-me", got)
	}
}

// TestUnknownCompFailsClosed proves a blob PUT with an unrecognized comp value
// is rejected (fail-closed) and does NOT overwrite the blob body: the
// architectural root fix that prevents the tags/page corruption class.
func TestUnknownCompFailsClosed(t *testing.T) {
	e := newBlobEnv(t)
	ctx := context.Background()

	if _, err := e.svc.UploadBuffer(ctx, "ctr1", "k1", []byte("do-not-corrupt"), nil); err != nil {
		t.Fatalf("UploadBuffer: %v", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPut,
		e.base+"/ctr1/k1?comp=totallybogus", bytes.NewReader([]byte("<Bogus/>")))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}

	req.Header.Set("x-ms-version", "2023-11-03")

	resp, err := e.tr.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 400 {
		t.Fatalf("unknown comp PUT returned %d, want a 4xx/5xx failure", resp.StatusCode)
	}

	if got := e.download(t, "k1"); got != "do-not-corrupt" {
		t.Fatalf("unknown comp PUT corrupted the blob body: got %q, want do-not-corrupt", got)
	}
}

// TestPageBlobCreateSucceeds proves the page-blob create path is wired (page
// blobs are now modeled) rather than failing closed. The full page-write and
// Get Page Ranges lifecycle lives in blob_pageblob_test.go.
func TestPageBlobCreateSucceeds(t *testing.T) {
	e := newBlobEnv(t)
	ctx := context.Background()

	pc, err := pageblob.NewClientWithNoCredential(e.base+"/ctr1/page1", &pageblob.ClientOptions{ClientOptions: e.clientOpts()})
	if err != nil {
		t.Fatalf("pageblob.NewClient: %v", err)
	}

	const pageSize = 512
	if _, err := pc.Create(ctx, pageSize, nil); err != nil {
		t.Fatalf("page-blob Create: %v", err)
	}
}

// TestSDKSetTagsRefusesInvalidTags proves Azure's limits reach the client as a
// 400 and leave the stored tags alone.
func TestSDKSetTagsRefusesInvalidTags(t *testing.T) {
	e := newBlobEnv(t)
	ctx := context.Background()

	if _, err := e.svc.UploadBuffer(ctx, "ctr1", "k1", []byte("payload"), nil); err != nil {
		t.Fatalf("UploadBuffer: %v", err)
	}

	bc := e.blob(t, "/ctr1/k1")

	if _, err := bc.SetTags(ctx, map[string]string{"env": "prod"}, nil); err != nil {
		t.Fatalf("SetTags: %v", err)
	}

	eleven := map[string]string{}
	for _, k := range strings.Split("abcdefghijk", "") {
		eleven[k] = "v"
	}

	for _, bad := range []map[string]string{eleven, {"bad#key": "v"}} {
		_, err := bc.SetTags(ctx, bad, nil)

		var respErr *azcore.ResponseError
		if !errors.As(err, &respErr) || respErr.StatusCode != http.StatusBadRequest {
			t.Fatalf("SetTags(%v): err = %v, want status 400", bad, err)
		}
	}

	resp, err := bc.GetTags(ctx, nil)
	if err != nil {
		t.Fatalf("GetTags: %v", err)
	}

	if len(resp.BlobTagSet) != 1 || *resp.BlobTagSet[0].Key != "env" {
		t.Fatalf("tags after refused calls = %v, want only env", resp.BlobTagSet)
	}
}
