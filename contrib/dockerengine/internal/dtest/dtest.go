// Package dtest holds the shared test helpers the engine e2es import: a
// docker-up check and the Azure ARM client plumbing (options + a fake
// credential). It is a normal (importable) package, not a _test package, so
// every engine's external test package can share one copy.
package dtest

import (
	"context"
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

	"github.com/stackshy/cloudemu/v2/contrib/dockerengine/internal/dockerx"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// dockerInfoTimeout bounds the `docker info` daemon probe.
const dockerInfoTimeout = 10 * time.Second

// RequireDocker skips the test on a host without the docker CLI or a daemon that
// answers. It skips through servetest, so runcheck fails the CI step on it.
func RequireDocker(tb testing.TB) {
	tb.Helper()

	if !dockerUp() {
		servetest.ToolUnusable(tb, dockerx.Binary, "the daemon does not answer")
	}
}

func dockerUp() bool {
	if !dockerx.Available() {
		return false
	}

	ctx, cancel := context.WithTimeout(context.Background(), dockerInfoTimeout)
	defer cancel()

	//nolint:gosec // first-party argv, never a shell string
	return exec.CommandContext(ctx, dockerx.Binary, "info").Run() == nil
}

// FakeCred is a no-op Azure token credential for the ARM test clients.
type FakeCred struct{}

// GetToken returns a static, non-expiring-in-practice token; the wire layer does
// not verify it.
func (FakeCred) GetToken(_ context.Context, _ policy.TokenRequestOptions) (azcore.AccessToken, error) {
	return azcore.AccessToken{Token: "fake", ExpiresOn: time.Now().Add(time.Hour)}, nil
}

// ARMOptions builds arm.ClientOptions that point a real Azure ARM SDK client at
// the given httptest server, disabling retries so failures surface immediately.
func ARMOptions(ts *httptest.Server) *arm.ClientOptions {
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
