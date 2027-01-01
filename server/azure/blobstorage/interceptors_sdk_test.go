package blobstorage_test

import (
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/bloberror"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/inject"
	"github.com/stackshy/cloudemu/v2/features/recorder"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestSDKInterceptorsOnProvider: an error injected on the provider reaches the
// SDK, and the recorder on the same provider holds the call with that error.
func TestSDKInterceptorsOnProvider(t *testing.T) {
	rec, inj := recorder.New(config.RealClock{}), inject.NewInjector()
	cloud := cloudemu.NewAzure(config.WithInterceptors(rec, inj))

	ts := httptest.NewServer(azureserver.New(azureserver.Drivers{BlobStorage: cloud.BlobStorage}))
	t.Cleanup(ts.Close)

	client, err := azblob.NewClientWithNoCredential(ts.URL+"/",
		&azblob.ClientOptions{ClientOptions: sdkconfig.AzureClientOptions(ts.URL, ts.Client()).ClientOptions})
	if err != nil {
		t.Fatal(err)
	}

	injected := cerrors.New(cerrors.AlreadyExists, "injected")
	inj.Set(inject.Rule{Native: "blobstorage", Operation: "CreateBucket"}, injected, inject.NewCountdown(1))

	if _, err := client.CreateContainer(t.Context(), "intercepted", nil); !bloberror.HasCode(err, bloberror.ContainerAlreadyExists) {
		t.Fatalf("CreateContainer with the error injected: %v, want ContainerAlreadyExists", err)
	}

	if _, err := client.CreateContainer(t.Context(), "intercepted", nil); err != nil {
		t.Fatalf("CreateContainer after the injected error: %v", err)
	}

	calls := rec.CallsFor("storage", "CreateBucket")
	if len(calls) != 2 || !errors.Is(calls[0].Error, injected) || calls[1].Error != nil {
		t.Fatalf("recorded CreateBucket calls = %+v, want the injected error, then a success", calls)
	}
}
