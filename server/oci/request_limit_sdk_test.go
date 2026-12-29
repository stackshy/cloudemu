package oci_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/objectstorage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/inject"
	"github.com/stackshy/cloudemu/v2/features/ratelimit"
	ociprovider "github.com/stackshy/cloudemu/v2/providers/oci"
	ociserver "github.com/stackshy/cloudemu/v2/server/oci"
)

// compartmentCreates are creates that look their compartment up first, one per
// service.
func compartmentCreates() map[string][2]string {
	const c = `"compartmentId":"` + config.DefaultTenancyOCID + `"`

	return map[string][2]string{
		"compute":       {"/20160918/volumes", `{` + c + `,"displayName":"v","sizeInGBs":50}`},
		"logging":       {"/20200531/logGroups", `{` + c + `,"displayName":"g"}`},
		"networking":    {"/20160918/vcns", `{` + c + `,"cidrBlock":"10.0.0.0/16"}`},
		"notifications": {"/20181201/topics", `{` + c + `,"name":"t"}`},
		"nosql": {"/20190828/tables", `{` + c + `,"name":"n","ddlStatement":"CREATE TABLE n (id INTEGER, PRIMARY KEY(id))",` +
			`"tableLimits":{"maxReadUnits":1,"maxWriteUnits":1,"maxStorageInGBs":1}}`},
		"vault": {"/20180608/vaults", `{` + c + `,"displayName":"v","vaultType":"DEFAULT"}`},
	}
}

// newLimitedServer serves a provider with chain in its interceptors. The clock
// moves one second before every request, which refills one token of a limiter
// that allows one request per second.
func newLimitedServer(t *testing.T, chain func(config.Clock) config.Interceptor) *httptest.Server {
	t.Helper()

	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	h := ociserver.New(ociserver.DriversFrom(ociprovider.New(config.WithClock(clock), config.WithInterceptors(chain(clock)))))

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clock.Advance(time.Second)
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)

	return ts
}

func createSDKBucket(t *testing.T, ts *httptest.Server) error {
	t.Helper()

	client, err := objectstorage.NewObjectStorageClientWithConfigurationProvider(sdkConfig(t))
	require.NoError(t, err)

	client.Host = ts.URL

	ns, err := client.GetNamespace(context.Background(), objectstorage.GetNamespaceRequest{RequestMetadata: sdkMeta})
	require.NoError(t, err)

	_, err = client.CreateBucket(context.Background(), objectstorage.CreateBucketRequest{
		NamespaceName: ns.Value,
		CreateBucketDetails: objectstorage.CreateBucketDetails{
			Name: common.String("b1"), CompartmentId: common.String(config.DefaultTenancyOCID),
		},
		RequestMetadata: sdkMeta,
	})

	return err
}

// TestCompartmentLookupSharesTheRequestToken: the compartment lookup and the
// create are one request, so they take one token of the rate limit.
func TestCompartmentLookupSharesTheRequestToken(t *testing.T) {
	ts := newLimitedServer(t, func(c config.Clock) config.Interceptor { return ratelimit.New(1, 1, c) })

	require.NoError(t, createSDKBucket(t, ts))

	for name, call := range compartmentCreates() {
		t.Run(name, func(t *testing.T) {
			resp, err := ts.Client().Post(ts.URL+call[0], "application/json", strings.NewReader(call[1]))
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())

			assert.Less(t, resp.StatusCode, http.StatusMultipleChoices, resp.Status)
		})
	}
}

// TestCompartmentLookupKeepsItsError: a lookup that is throttled or
// unavailable answers with that error, not with a missing compartment.
func TestCompartmentLookupKeepsItsError(t *testing.T) {
	for _, tt := range []struct {
		code   cerrors.Code
		status int
	}{
		{cerrors.Throttled, http.StatusTooManyRequests},
		{cerrors.Unavailable, http.StatusServiceUnavailable},
	} {
		inj := inject.NewInjector()
		inj.Set(inject.Rule{Operation: "GetCompartment"}, cerrors.New(tt.code, "injected"), inject.Always{})

		ts := newLimitedServer(t, func(config.Clock) config.Interceptor { return inj })

		failure, ok := common.IsServiceError(createSDKBucket(t, ts))
		require.True(t, ok)
		assert.Equal(t, tt.status, failure.GetHTTPStatusCode())
		assert.Equal(t, "injected", failure.GetMessage())

		for name, call := range compartmentCreates() {
			t.Run(name, func(t *testing.T) {
				resp, err := ts.Client().Post(ts.URL+call[0], "application/json", strings.NewReader(call[1]))
				require.NoError(t, err)
				require.NoError(t, resp.Body.Close())

				assert.Equal(t, tt.status, resp.StatusCode)
			})
		}
	}
}
