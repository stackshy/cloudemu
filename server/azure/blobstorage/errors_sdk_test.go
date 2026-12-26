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
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

var errInjectedShape = errors.New("wrong answer to an injected error")

// TestErrorsInjected: each error code a provider call returns reaches the SDK
// as the status and code of
// https://learn.microsoft.com/en-us/rest/api/storageservices/common-rest-api-error-codes.
func TestErrorsInjected(t *testing.T) {
	gap := &servetest.Gap{Issues: []string{"F1"}, Symptom: `status 500 InternalError`}

	for _, tt := range []struct {
		code   cerrors.Code
		status int
		want   string
		gap    *servetest.Gap
	}{
		{cerrors.Throttled, http.StatusServiceUnavailable, "ServerBusy", gap},
		{cerrors.Unavailable, http.StatusServiceUnavailable, "ServerBusy", gap},
		{cerrors.Unauthenticated, http.StatusForbidden, "AuthenticationFailed", gap},
		{cerrors.PermissionDenied, http.StatusForbidden, "AuthorizationFailure", gap},
		{cerrors.InvalidArgument, http.StatusBadRequest, "InvalidInput", nil},
	} {
		t.Run(tt.code.String(), func(t *testing.T) {
			servetest.Expect(t, tt.gap, tt.code.String(), func() error {
				return injectedDownload(t, tt.code, tt.status, tt.want)
			})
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
