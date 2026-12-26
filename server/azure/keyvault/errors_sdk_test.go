package keyvault_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azsecrets"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/inject"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

var errInjectedShape = errors.New("wrong answer to an injected error")

// TestErrorsInjected: each error code a provider call returns reaches the SDK
// as the status and code of
// https://learn.microsoft.com/en-us/rest/api/keyvault/general/authentication-requests-and-responses
// and https://learn.microsoft.com/en-us/azure/key-vault/general/rest-error-codes.
func TestErrorsInjected(t *testing.T) {
	for _, tt := range []struct {
		code   cerrors.Code
		status int
		want   string
	}{
		{cerrors.Throttled, http.StatusTooManyRequests, "Throttled"},
		{cerrors.Unavailable, http.StatusServiceUnavailable, "ServiceUnavailable"},
		{cerrors.Unauthenticated, http.StatusUnauthorized, "Unauthorized"},
		{cerrors.PermissionDenied, http.StatusForbidden, "Forbidden"},
		{cerrors.NotFound, http.StatusNotFound, "SecretNotFound"},
	} {
		t.Run(tt.code.String(), func(t *testing.T) {
			if err := injectedGetSecret(t, tt.code, tt.status, tt.want); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// injectedGetSecret reads a secret while every Key Vault call fails with code,
// and compares what the SDK parsed.
func injectedGetSecret(t *testing.T, code cerrors.Code, status int, want string) error {
	t.Helper()

	inj := inject.NewInjector()
	inj.Set(inject.Rule{Native: "keyvault"}, cerrors.New(code, "injected fault"), inject.Always{})

	cloud := cloudemu.NewAzure(config.WithInterceptors(inj))
	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{KeyVault: cloud.KeyVault}))
	t.Cleanup(ts.Close)

	client, err := azsecrets.NewClient(ts.URL+"/vault", sdkconfig.AzureCredential(), &azsecrets.ClientOptions{
		ClientOptions:                        azcore.ClientOptions{Transport: ts.Client(), Retry: policy.RetryOptions{MaxRetries: -1}},
		DisableChallengeResourceVerification: true,
	})
	if err != nil {
		return err
	}

	_, err = client.GetSecret(t.Context(), "s", "", nil)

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
