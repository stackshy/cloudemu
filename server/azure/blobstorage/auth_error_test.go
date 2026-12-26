package blobstorage_test

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestAuthErrorIsStorageXML: under enforce-auth Blob Storage refuses a bad
// SharedKey in the storage error format, x-ms-error-code and an XML body, not
// in the Resource Manager's JSON.
// https://learn.microsoft.com/en-us/rest/api/storageservices/status-and-error-codes2
func TestAuthErrorIsStorageXML(t *testing.T) {
	gap := &servetest.Gap{Issues: []string{"F2"}, Symptom: "application/json"}

	servetest.Expect(t, gap, "bad SharedKey", func() error { return badSharedKey(t) })
}

func badSharedKey(t *testing.T) error {
	t.Helper()

	d := azureserver.DriversFrom(cloudemu.NewAzure())
	d.EnforceAuth = true

	ts := httptest.NewServer(azureserver.New(d))
	t.Cleanup(ts.Close)

	cred, err := azblob.NewSharedKeyCredential("acct", "bm90LXRoZS1rZXk=")
	if err != nil {
		return err
	}

	client, err := azblob.NewClientWithSharedKeyCredential(ts.URL+"/acct/", cred, &azblob.ClientOptions{
		ClientOptions: policy.ClientOptions{Transport: ts.Client(), Retry: policy.RetryOptions{MaxRetries: -1}},
	})
	if err != nil {
		return err
	}

	_, err = client.CreateContainer(t.Context(), "c", nil)

	var resp *azcore.ResponseError
	if !errors.As(err, &resp) {
		return fmt.Errorf("%w: %w, want a response error", errInjectedShape, err)
	}

	body, err := io.ReadAll(resp.RawResponse.Body)
	if err != nil {
		return err
	}

	if ct := resp.RawResponse.Header.Get("Content-Type"); ct != "application/xml" {
		return fmt.Errorf("%w: Content-Type %q, want application/xml: %s", errInjectedShape, ct, body)
	}

	return checkResponse(resp, http.StatusForbidden, "AuthenticationFailed")
}
