package vnet_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/inject"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

var errInjectedShape = errors.New("wrong answer to an injected error")

// TestErrorsInjected: each error code a provider call returns reaches the SDK
// as the status and error code ARM documents, with a Retry-After on a 429.
func TestErrorsInjected(t *testing.T) {
	for _, tt := range []struct {
		code   cerrors.Code
		status int
		want   string
	}{
		{cerrors.Unavailable, http.StatusServiceUnavailable, "ServiceUnavailable"},
		{cerrors.Throttled, http.StatusTooManyRequests, "TooManyRequests"},
		{cerrors.PermissionDenied, http.StatusForbidden, "AuthorizationFailed"},
		{cerrors.Unauthenticated, http.StatusUnauthorized, "InvalidAuthenticationToken"},
		{cerrors.Unimplemented, http.StatusNotImplemented, "NotImplemented"},
		{cerrors.Aborted, http.StatusPreconditionFailed, "PreconditionFailed"},
	} {
		t.Run(tt.code.String(), func(t *testing.T) {
			if err := injectedVNetGet(t, tt.code, tt.status, tt.want); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// injectedVNetGet gets a virtual network while every VNet call fails with
// code, and compares what the SDK parsed.
func injectedVNetGet(t *testing.T, code cerrors.Code, status int, want string) error {
	t.Helper()

	inj := inject.NewInjector()
	inj.Set(inject.Rule{Native: "vnet"}, cerrors.New(code, "injected fault"), inject.Always{})

	cloud := cloudemu.NewAzure(config.WithInterceptors(inj))
	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{Network: cloud.VNet}))
	t.Cleanup(ts.Close)
	ensureRG(t, ts, "sub-1", "rg-1")

	client, err := armnetwork.NewVirtualNetworksClient("sub-1", sdkconfig.AzureCredential(), sdkconfig.AzureClientOptions(ts.URL, ts.Client()))
	if err != nil {
		return err
	}

	_, err = client.Get(context.Background(), "rg-1", "vnet-1", nil)

	var re *azcore.ResponseError
	if !errors.As(err, &re) {
		return fmt.Errorf("%w: %w, want an azcore.ResponseError", errInjectedShape, err)
	}

	if re.StatusCode != status || re.ErrorCode != want {
		return fmt.Errorf("%w: status %d %s, want %d %s", errInjectedShape, re.StatusCode, re.ErrorCode, status, want)
	}

	if retry := re.RawResponse.Header.Get("Retry-After"); (retry != "") != (status == http.StatusTooManyRequests) {
		return fmt.Errorf("%w: Retry-After %q on status %d", errInjectedShape, retry, status)
	}

	return nil
}
