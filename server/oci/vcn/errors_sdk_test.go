package vcn_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/core"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/inject"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	ociserver "github.com/stackshy/cloudemu/v2/server/oci"
)

var errInjectedShape = errors.New("wrong answer to an injected error")

// TestErrorsInjected: each error code a provider call returns reaches the SDK
// as the status and code of
// https://docs.oracle.com/en-us/iaas/Content/API/References/apierrors.htm.
func TestErrorsInjected(t *testing.T) {
	for _, tt := range []struct {
		code   cerrors.Code
		status int
		want   string
	}{
		{cerrors.Unavailable, http.StatusServiceUnavailable, "ServiceUnavailable"},
		{cerrors.Throttled, http.StatusTooManyRequests, "TooManyRequests"},
		{cerrors.PermissionDenied, http.StatusNotFound, "NotAuthorizedOrNotFound"},
		{cerrors.Unauthenticated, http.StatusUnauthorized, "NotAuthenticated"},
		{cerrors.Unimplemented, http.StatusNotImplemented, "NotImplemented"},
		{cerrors.Aborted, http.StatusPreconditionFailed, "NoEtagMatch"},
	} {
		t.Run(tt.code.String(), func(t *testing.T) {
			if err := injectedVcnGet(t, tt.code, tt.status, tt.want); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// injectedVcnGet gets a VCN while every VCN call fails with code, and compares
// what the SDK parsed.
func injectedVcnGet(t *testing.T, code cerrors.Code, status int, want string) error {
	t.Helper()

	inj := inject.NewInjector()
	inj.Set(inject.Rule{Native: "vcn"}, cerrors.New(code, "injected fault"), inject.Always{})

	cloud := cloudemu.NewOCI(config.WithInterceptors(inj))
	ts := httptest.NewServer(ociserver.New(ociserver.Drivers{VCN: cloud.VCN}))
	t.Cleanup(ts.Close)

	cp, err := sdkconfig.OCI()
	if err != nil {
		return err
	}

	client, err := core.NewVirtualNetworkClientWithConfigurationProvider(cp)
	if err != nil {
		return err
	}

	client.Host = ts.URL
	client.HTTPClient = ts.Client()

	noRetry := common.NoRetryPolicy()
	_, err = client.GetVcn(t.Context(), core.GetVcnRequest{
		VcnId: common.String("ocid1.vcn.oc1.iad.aaaaaaaainjected"), RequestMetadata: common.RequestMetadata{RetryPolicy: &noRetry},
	})

	se, ok := common.IsServiceError(err)
	if !ok {
		return fmt.Errorf("%w: %w, want an OCI service error", errInjectedShape, err)
	}

	if se.GetHTTPStatusCode() != status || se.GetCode() != want {
		return fmt.Errorf("%w: status %d %s, want %d %s", errInjectedShape, se.GetHTTPStatusCode(), se.GetCode(), status, want)
	}

	return nil
}
