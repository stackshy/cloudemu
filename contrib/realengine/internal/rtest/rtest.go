// Package rtest holds test helpers shared across the realengine engine test
// packages (postgres, redis, functions). It is under internal/ so it stays
// importable only within this module.
package rtest

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
)

// AzureFakeCred is a no-op azcore.TokenCredential for pointing Azure SDK
// clients at a local httptest server: the wire layer accepts any bearer token.
type AzureFakeCred struct{}

// GetToken returns a static, never-expiring fake access token.
func (AzureFakeCred) GetToken(_ context.Context, _ policy.TokenRequestOptions) (azcore.AccessToken, error) {
	return azcore.AccessToken{Token: "fake", ExpiresOn: time.Now().Add(time.Hour)}, nil
}

// ARMOpts returns arm.ClientOptions that route an Azure Resource Manager SDK
// client at ts (a local httptest TLS server) with retries disabled.
func ARMOpts(ts *httptest.Server) *arm.ClientOptions {
	return &arm.ClientOptions{
		ClientOptions: azcore.ClientOptions{
			Cloud: cloud.Configuration{
				ActiveDirectoryAuthorityHost: "https://login.microsoftonline.com/",
				Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
					cloud.ResourceManager: {Endpoint: ts.URL, Audience: "https://management.azure.com"},
				},
			},
			Transport: ts.Client(),
			Retry:     policy.RetryOptions{MaxRetries: -1},
		},
	}
}

// CreateResourceGroup creates resource group rg of subscription sub on ts,
// like `az group create`: Azure refuses a resource in a group that does not
// exist, so every ARM flow starts with its group.
func CreateResourceGroup(t *testing.T, ts *httptest.Server, sub, rg string) {
	t.Helper()

	url := ts.URL + "/subscriptions/" + sub + "/resourcegroups/" + rg + "?api-version=2021-04-01"

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPut, url, strings.NewReader(`{"location":"eastus"}`))
	if err != nil {
		t.Fatalf("resource group request: %v", err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer fake")

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("create resource group %s: %v", rg, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("create resource group %s: status %d", rg, resp.StatusCode)
	}
}

// RequireTool fails the test on a host without the program name. It does not
// skip: a skipped test looks like one that passed.
func RequireTool(t *testing.T, name string) {
	t.Helper()

	if _, err := exec.LookPath(name); err != nil {
		t.Fatalf("this test needs %s: %v", name, err)
	}
}

// FreePort returns a TCP port on 127.0.0.1 that was free a moment ago. A
// hard-coded port such as 55450 sits in Linux's ephemeral range (32768-60999),
// so any outgoing connection on the runner can hold it and the engine fails to
// start with "process already listening".
func FreePort(t *testing.T) int {
	t.Helper()

	var lc net.ListenConfig

	l, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("free port: %v", err)
	}
	defer l.Close()

	addr, ok := l.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("free port: unexpected address %v", l.Addr())
	}

	return addr.Port
}
