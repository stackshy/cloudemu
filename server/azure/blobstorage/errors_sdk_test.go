package blobstorage_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/inject"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

var errInjectedShape = errors.New("wrong answer to an injected error")

// TestErrorsInjected: each error code a provider call returns reaches the SDK
// as the status and code of
// https://learn.microsoft.com/en-us/rest/api/storageservices/common-rest-api-error-codes.
func TestErrorsInjected(t *testing.T) {
	for _, tt := range []struct {
		code   cerrors.Code
		status int
		want   string
	}{
		{cerrors.Throttled, http.StatusServiceUnavailable, "ServerBusy"},
		{cerrors.Unavailable, http.StatusServiceUnavailable, "ServerBusy"},
		{cerrors.Unauthenticated, http.StatusForbidden, "AuthenticationFailed"},
		{cerrors.PermissionDenied, http.StatusForbidden, "AuthorizationFailure"},
		{cerrors.InvalidArgument, http.StatusBadRequest, "InvalidInput"},
	} {
		t.Run(tt.code.String(), func(t *testing.T) {
			if err := injectedDownload(t, tt.code, tt.status, tt.want); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// injectedDownload reads a blob while every Blob Storage call fails with code,
// and compares what the SDK parsed.
func injectedDownload(t *testing.T, code cerrors.Code, status int, want string) error {
	t.Helper()

	inj := inject.NewInjector()
	inj.Set(inject.Rule{Native: "blobstorage"}, cerrors.New(code, "injected fault"), inject.Always{})

	cloud := cloudemu.NewAzure(config.WithInterceptors(inj))
	ts := httptest.NewServer(azureserver.New(azureserver.Drivers{BlobStorage: cloud.BlobStorage}))
	t.Cleanup(ts.Close)

	client, err := azblob.NewClientWithNoCredential(ts.URL+"/", &azblob.ClientOptions{
		ClientOptions: policy.ClientOptions{Transport: ts.Client(), Retry: policy.RetryOptions{MaxRetries: -1}},
	})
	if err != nil {
		return err
	}

	_, err = client.DownloadStream(t.Context(), "c", "b", nil)

	return checkResponse(err, status, want)
}

func checkResponse(err error, status int, want string) error {
	var resp *azcore.ResponseError
	if !errors.As(err, &resp) {
		return fmt.Errorf("%w: %w, want a response error", errInjectedShape, err)
	}

	if resp.StatusCode != status || resp.ErrorCode != want {
		return fmt.Errorf("%w: status %d %s, want %d %s", errInjectedShape, resp.StatusCode, resp.ErrorCode, status, want)
	}

	return nil
}
