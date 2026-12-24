package blobstorage_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/blob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/bloberror"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/container"

	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// A blob operation on a container that does not exist is ContainerNotFound;
// BlobNotFound is only for a missing blob in an existing container.
func TestSDKMissingContainerIsContainerNotFound(t *testing.T) {
	ctx := context.Background()
	client := newSoftDeleteClient(t, storagedriver.BlobServiceProperties{})

	_, err := client.DownloadStream(ctx, "nocontainer", "b", nil)
	if !bloberror.HasCode(err, bloberror.ContainerNotFound) {
		t.Errorf("download in missing container: want ContainerNotFound, got %v", err)
	}

	_, err = client.ServiceClient().NewContainerClient("nocontainer").NewBlobClient("b").GetProperties(ctx, nil)
	if !bloberror.HasCode(err, bloberror.ContainerNotFound) {
		t.Errorf("head in missing container: want ContainerNotFound, got %v", err)
	}

	_, err = client.DeleteContainer(ctx, "nocontainer", nil)
	if !bloberror.HasCode(err, bloberror.ContainerNotFound) {
		t.Errorf("delete missing container: want ContainerNotFound, got %v", err)
	}

	if _, err = client.CreateContainer(ctx, "realctr", nil); err != nil {
		t.Fatalf("create container: %v", err)
	}

	_, err = client.DownloadStream(ctx, "realctr", "missing", nil)
	if !bloberror.HasCode(err, bloberror.BlobNotFound) {
		t.Errorf("download missing blob: want BlobNotFound, got %v", err)
	}
}

func TestSDKContainerNameValidation(t *testing.T) {
	ctx := context.Background()
	client := newSoftDeleteClient(t, storagedriver.BlobServiceProperties{})

	for _, name := range []string{"Bad_Name", "-lead", "dou--ble"} {
		_, err := client.CreateContainer(ctx, name, nil)
		if !bloberror.HasCode(err, "InvalidResourceName") {
			t.Errorf("create container %q: want InvalidResourceName, got %v", name, err)
		}
	}

	// A length violation is OutOfRangeInput, not InvalidResourceName.
	for _, name := range []string{"ab", strings.Repeat("a", 64)} {
		_, err := client.CreateContainer(ctx, name, nil)
		if !bloberror.HasCode(err, bloberror.OutOfRangeInput) {
			t.Errorf("create container %q: want OutOfRangeInput, got %v", name, err)
		}
	}

	if _, err := client.CreateContainer(ctx, "good-name1", nil); err != nil {
		t.Errorf("create valid container: %v", err)
	}
}

// A blob uploaded with x-ms-access-tier reports the tier on HEAD and in List Blobs.
func TestSDKUploadAccessTierReported(t *testing.T) {
	ctx := context.Background()
	client := newSoftDeleteClient(t, storagedriver.BlobServiceProperties{})

	if _, err := client.CreateContainer(ctx, "tiers", nil); err != nil {
		t.Fatalf("create container: %v", err)
	}

	cool := blob.AccessTier("Cool")

	_, err := client.UploadBuffer(ctx, "tiers", "cool.txt", []byte("hello"), &azblob.UploadBufferOptions{AccessTier: &cool})
	if err != nil {
		t.Fatalf("upload: %v", err)
	}

	props, err := client.ServiceClient().NewContainerClient("tiers").NewBlobClient("cool.txt").GetProperties(ctx, nil)
	if err != nil {
		t.Fatalf("get properties: %v", err)
	}

	if props.AccessTier == nil || *props.AccessTier != "Cool" {
		t.Errorf("HEAD access tier = %v, want Cool", props.AccessTier)
	}

	page, err := client.NewListBlobsFlatPager("tiers", &container.ListBlobsFlatOptions{}).NextPage(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}

	if len(page.Segment.BlobItems) != 1 || page.Segment.BlobItems[0].Properties.AccessTier == nil ||
		*page.Segment.BlobItems[0].Properties.AccessTier != "Cool" {
		t.Errorf("list access tier not reported: %+v", page.Segment.BlobItems)
	}

	bad := blob.AccessTier("Bogus")

	_, err = client.UploadStream(ctx, "tiers", "bad.txt", bytes.NewReader([]byte("x")), &azblob.UploadStreamOptions{AccessTier: &bad})

	var respErr *azcore.ResponseError
	if !errors.As(err, &respErr) || respErr.StatusCode != 400 || respErr.ErrorCode != "InvalidHeaderValue" {
		t.Errorf("invalid tier: want 400 InvalidHeaderValue, got %v", err)
	}
}
