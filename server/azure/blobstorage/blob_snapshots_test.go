package blobstorage_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/blob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/bloberror"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/blockblob"

	"github.com/stackshy/cloudemu/v2"
	blobprovider "github.com/stackshy/cloudemu/v2/providers/azure/blobstorage"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// recordEnv has the blob "b" with the content "live". Its snapshot and its
// first version hold "old", with the metadata k=old.
type recordEnv struct {
	*blobEnv
	live, snapshot, version *blob.Client
	current                 string
}

func newRecordEnv(t *testing.T) *recordEnv {
	t.Helper()

	ctx := context.Background()
	cloud := cloudemu.NewAzure()

	if err := cloud.BlobStorage.SetBlobServiceProperties(ctx, blobprovider.AccountName,
		storagedriver.BlobServiceProperties{IsVersioningEnabled: true}); err != nil {
		t.Fatal(err)
	}

	e := &recordEnv{blobEnv: envFor(t, cloud)}

	if _, err := e.svc.CreateContainer(ctx, "ctr1", nil); err != nil {
		t.Fatal(err)
	}

	bb := e.svc.ServiceClient().NewContainerClient("ctr1").NewBlockBlobClient("b")

	first, err := bb.UploadBuffer(ctx, []byte("old"), &blockblob.UploadBufferOptions{Metadata: map[string]*string{"k": to.Ptr("old")}})
	if err != nil {
		t.Fatal(err)
	}

	snap, err := bb.CreateSnapshot(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}

	second, err := bb.UploadBuffer(ctx, []byte("live"), nil)
	if err != nil {
		t.Fatal(err)
	}

	e.live, e.current = bb.BlobClient(), *second.VersionID

	if e.snapshot, err = e.live.WithSnapshot(*snap.Snapshot); err != nil {
		t.Fatal(err)
	}

	if e.version, err = e.live.WithVersionID(*first.VersionID); err != nil {
		t.Fatal(err)
	}

	return e
}

// content returns what c reads, or the error code.
func content(t *testing.T, c *blob.Client) string {
	t.Helper()

	resp, err := c.DownloadStream(context.Background(), nil)
	if err != nil {
		return respErr(t, err).ErrorCode
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}

	return string(data)
}

// metadataValue returns a value of metadata, whose keys arrive as header names.
func metadataValue(metadata map[string]*string, key string) string {
	for k, v := range metadata {
		if strings.EqualFold(k, key) && v != nil {
			return *v
		}
	}

	return ""
}

func respErr(t *testing.T, err error) *azcore.ResponseError {
	t.Helper()

	var re *azcore.ResponseError
	if !errors.As(err, &re) {
		t.Errorf("err = %v, want an error response", err)

		return &azcore.ResponseError{}
	}

	return re
}

// TestSDKCopyFromSnapshotAndVersion copies one record of a blob: the copy has
// its content and metadata, also over the blob itself.
func TestSDKCopyFromSnapshotAndVersion(t *testing.T) {
	ctx := context.Background()
	e := newRecordEnv(t)

	for name, src := range map[string]*blob.Client{"snapshot": e.snapshot, "version": e.version} {
		dst := e.svc.ServiceClient().NewContainerClient("ctr1").NewBlobClient("copy-of-" + name)
		if _, err := dst.StartCopyFromURL(ctx, src.URL(), nil); err != nil {
			t.Fatalf("copy of the %s: %v", name, err)
		}

		if got := content(t, dst); got != "old" {
			t.Errorf("the copy of the %s holds %q, want old", name, got)
		}

		props, err := dst.GetProperties(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}

		if v := metadataValue(props.Metadata, "k"); v != "old" {
			t.Errorf("the copy of the %s has the metadata k=%q, want old", name, v)
		}

		if _, err := dst.StartCopyFromURL(ctx, src.URL(), &blob.StartCopyFromURLOptions{
			Metadata: map[string]*string{"k": to.Ptr("mine")},
		}); err != nil {
			t.Fatalf("copy of the %s with metadata: %v", name, err)
		}

		if got := content(t, dst); got != "old" {
			t.Errorf("the copy of the %s with metadata holds %q, want old", name, got)
		}
	}

	if _, err := e.live.StartCopyFromURL(ctx, e.snapshot.URL(), nil); err != nil {
		t.Fatalf("promote the snapshot: %v", err)
	}

	if got := content(t, e.live); got != "old" {
		t.Errorf("the blob holds %q after the snapshot was copied over it, want old", got)
	}

	const none = "2020-01-01T00:00:00.0000000Z"

	for _, query := range []string{"?snapshot=" + none, "?versionid=" + none} {
		_, err := e.live.StartCopyFromURL(ctx, e.live.URL()+query, nil)
		if re := respErr(t, err); re.StatusCode != http.StatusNotFound || re.ErrorCode != "BlobNotFound" {
			t.Errorf("copy from %s: %d %s, want 404 BlobNotFound", query, re.StatusCode, re.ErrorCode)
		}
	}
}

// TestSDKDeleteSnapshot removes one snapshot and leaves the blob and its
// versions alone.
func TestSDKDeleteSnapshot(t *testing.T) {
	ctx := context.Background()
	e := newRecordEnv(t)

	for _, option := range []blob.DeleteSnapshotsOptionType{blob.DeleteSnapshotsOptionTypeInclude, blob.DeleteSnapshotsOptionTypeOnly} {
		_, err := e.snapshot.Delete(ctx, &blob.DeleteOptions{DeleteSnapshots: &option})
		if re := respErr(t, err); re.StatusCode != http.StatusBadRequest || re.ErrorCode != "InvalidOperation" {
			t.Errorf("delete a snapshot with x-ms-delete-snapshots: %s: %d %s, want 400 InvalidOperation", option, re.StatusCode, re.ErrorCode)
		}
	}

	_, err := e.snapshot.Delete(ctx, &blob.DeleteOptions{AccessConditions: &blob.AccessConditions{
		ModifiedAccessConditions: &blob.ModifiedAccessConditions{IfMatch: to.Ptr(azcore.ETag(`"0x0"`))},
	}})
	if !bloberror.HasCode(err, bloberror.ConditionNotMet) {
		t.Errorf("delete a snapshot with another ETag: %v, want ConditionNotMet", err)
	}

	if live, snap := content(t, e.live), content(t, e.snapshot); live != "live" || snap != "old" {
		t.Fatalf("after the refused deletes: blob %q, snapshot %q", live, snap)
	}

	if _, err := e.snapshot.Delete(ctx, nil); err != nil {
		t.Fatalf("delete the snapshot: %v", err)
	}

	if live, snap, ver := content(t, e.live), content(t, e.snapshot), content(t, e.version); live != "live" || snap != "BlobNotFound" || ver != "old" {
		t.Errorf("after the delete: blob %q, snapshot %q, version %q", live, snap, ver)
	}

	_, err = e.snapshot.Delete(ctx, nil)
	if re := respErr(t, err); re.StatusCode != http.StatusNotFound || re.ErrorCode != "BlobNotFound" {
		t.Errorf("delete a missing snapshot: %d %s, want 404 BlobNotFound", re.StatusCode, re.ErrorCode)
	}

	if _, err := e.version.Delete(ctx, nil); err != nil {
		t.Fatalf("delete the version: %v", err)
	}

	if live, ver := content(t, e.live), content(t, e.version); live != "live" || ver != "BlobNotFound" {
		t.Errorf("after the delete of the version: blob %q, version %q", live, ver)
	}
}

// TestSDKSnapshotNeverMeansLive: no operation with a snapshot or an earlier
// version answers with the live blob or changes it.
func TestSDKSnapshotNeverMeansLive(t *testing.T) {
	ctx := context.Background()
	e := newRecordEnv(t)

	props, err := e.snapshot.GetProperties(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}

	if *props.ContentLength != int64(len("old")) || metadataValue(props.Metadata, "k") != "old" {
		t.Errorf("the properties of the snapshot: %d bytes, metadata %v", *props.ContentLength, props.Metadata)
	}

	for name, c := range map[string]*blob.Client{"snapshot": e.snapshot, "version": e.version} {
		_, err := c.SetMetadata(ctx, map[string]*string{"k": to.Ptr("new")}, nil)
		if re := respErr(t, err); re.StatusCode != http.StatusBadRequest {
			t.Errorf("set metadata of a %s: %d %s, want 400", name, re.StatusCode, re.ErrorCode)
		}

		_, err = c.SetTier(ctx, blob.AccessTierCool, nil)
		if re := respErr(t, err); re.StatusCode != http.StatusNotImplemented {
			t.Errorf("set the tier of a %s: %d %s, want 501", name, re.StatusCode, re.ErrorCode)
		}
	}

	if status := e.put(t, e.snapshot.URL(), "overwritten"); status != http.StatusBadRequest {
		t.Errorf("Put Blob on a snapshot: %d, want 400", status)
	}

	both := strings.Replace(e.snapshot.URL(), "?", "?versionid="+e.current+"&", 1)
	if status := e.put(t, both, "overwritten"); status != http.StatusBadRequest {
		t.Errorf("a snapshot and a version: %d, want 400", status)
	}

	current, err := e.live.WithVersionID(e.current)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := current.SetTags(ctx, map[string]string{"a": "b"}, nil); err != nil {
		t.Errorf("tags of the current version: %v", err)
	}

	live, err := e.live.GetProperties(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}

	if content(t, e.live) != "live" || live.AccessTier != nil || len(live.Metadata) != 0 {
		t.Errorf("the blob changed: tier %v, metadata %v", live.AccessTier, live.Metadata)
	}
}

// put sends a Put Blob to target.
func (e *blobEnv) put(t *testing.T, target, body string) int {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPut, target, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}

	req.Header.Set("X-Ms-Blob-Type", "BlockBlob")

	resp, err := e.tr.Do(req)
	if err != nil {
		t.Fatal(err)
	}

	resp.Body.Close()

	return resp.StatusCode
}
