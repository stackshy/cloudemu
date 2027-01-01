package compat

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

const providerAzure = "azure"

// AzureSession is a Session backed by CloudEmu's Azure wire server plus a real
// azure-sdk-for-go client transport pointed at it.
type AzureSession struct {
	*Session

	transport *http.Client
}

// BootAzure starts CloudEmu's Azure wire server in-process for the given
// drivers and returns a session. Blob data-plane needs no credentials, so the
// SDK client uses the test server's transport with retries disabled.
//
//nolint:gocritic // by-value Drivers mirrors azureserver.New's ergonomic API
func BootAzure(tb TB, d azureserver.Drivers) *AzureSession {
	tb.Helper()

	srv := azureserver.New(d)
	ts := httptest.NewServer(srv)
	tb.Cleanup(ts.Close)

	s := &Session{tb: tb, provider: providerAzure, endpoint: ts.URL}
	tb.Cleanup(s.flush)

	return &AzureSession{Session: s, transport: ts.Client()}
}

// BootAzureTLS is BootAzure over a TLS test server, for Azure services whose
// SDKs refuse bearer tokens over plaintext (ARM/token data planes). Pair it
// with sdkconfig.AzureCredential and Transport().
//
//nolint:gocritic // by-value Drivers mirrors azureserver.New's ergonomic API
func BootAzureTLS(tb TB, d azureserver.Drivers) *AzureSession {
	tb.Helper()

	srv := azureserver.New(d)
	ts := httptest.NewTLSServer(srv)
	tb.Cleanup(ts.Close)

	s := &Session{tb: tb, provider: providerAzure, endpoint: ts.URL}
	tb.Cleanup(s.flush)

	return &AzureSession{Session: s, transport: ts.Client()}
}

// Transport returns the test server's HTTP client, for wiring into an SDK's
// policy.ClientOptions.Transport.
func (a *AzureSession) Transport() *http.Client { return a.transport }

// EnsureResourceGroup creates a resource group over ARM so a compat test can
// place resources in it. Real Azure rejects any resource operation scoped to a
// resource group that does not exist (the wire server enforces this), so a test
// must provision the group before its resource operations.
func (a *AzureSession) EnsureResourceGroup(sub, rg string) {
	a.tb.Helper()

	url := a.endpoint + "/subscriptions/" + sub + "/resourcegroups/" + rg + "?api-version=2021-04-01"

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPut, url,
		strings.NewReader(`{"location":"eastus"}`))
	if err != nil {
		a.tb.Fatalf("EnsureResourceGroup new request: %v", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := a.transport.Do(req)
	if err != nil {
		a.tb.Fatalf("EnsureResourceGroup PUT %s: %v", url, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		a.tb.Fatalf("EnsureResourceGroup %s: unexpected status %d", url, resp.StatusCode)
	}
}

// BlobClient returns a real azblob client pointed at the emulator (anonymous
// access; retries disabled so the first response is asserted).
func (a *AzureSession) BlobClient() (*azblob.Client, error) {
	opts := &azblob.ClientOptions{ClientOptions: sdkconfig.AzureClientOptions(a.endpoint, a.transport).ClientOptions}

	return azblob.NewClientWithNoCredential(a.endpoint+"/", opts)
}
