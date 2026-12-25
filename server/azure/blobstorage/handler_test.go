package blobstorage_test

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestLastModifiedFollowsClock: container and blob Last-Modified come from the
// provider's write time, not the time of the response.
func TestLastModifiedFollowsClock(t *testing.T) {
	written := time.Date(2022, 9, 1, 6, 30, 0, 0, time.UTC)
	fc := config.NewFakeClock(written)
	cloudP := cloudemu.NewAzure(config.WithClock(fc))

	ts := httptest.NewServer(azureserver.New(azureserver.Drivers{BlobStorage: cloudP.BlobStorage}))
	t.Cleanup(ts.Close)

	ctx := context.Background()

	client, err := azblob.NewClientWithNoCredential(ts.URL+"/", &azblob.ClientOptions{
		ClientOptions: policy.ClientOptions{Transport: ts.Client(), Retry: policy.RetryOptions{MaxRetries: -1}},
	})
	if err != nil {
		t.Fatalf("NewClientWithNoCredential: %v", err)
	}

	created, err := client.CreateContainer(ctx, "clockctr", nil)
	if err != nil {
		t.Fatalf("CreateContainer: %v", err)
	}

	if created.LastModified == nil || !created.LastModified.Equal(written) {
		t.Fatalf("container Last-Modified = %v, want %v", created.LastModified, written)
	}

	if _, err = client.UploadBuffer(ctx, "clockctr", "k", []byte("v"), nil); err != nil {
		t.Fatalf("UploadBuffer: %v", err)
	}

	fc.Advance(time.Hour)

	props, err := client.ServiceClient().NewContainerClient("clockctr").NewBlobClient("k").GetProperties(ctx, nil)
	if err != nil {
		t.Fatalf("GetProperties: %v", err)
	}

	if props.LastModified == nil || !props.LastModified.Equal(written) {
		t.Fatalf("blob Last-Modified = %v, want %v", props.LastModified, written)
	}
}
