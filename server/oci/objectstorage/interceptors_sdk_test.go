package objectstorage_test

import (
	"errors"
	"net/http"
	"testing"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/objectstorage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/inject"
	"github.com/stackshy/cloudemu/v2/features/recorder"
	ociprovider "github.com/stackshy/cloudemu/v2/providers/oci"
)

// TestSDKInterceptorsOnProvider: an error injected on the provider reaches the
// SDK, and the recorder on the same provider holds the call with that error.
func TestSDKInterceptorsOnProvider(t *testing.T) {
	rec, inj := recorder.New(config.RealClock{}), inject.NewInjector()
	client, ns := sdkFor(t, ociprovider.New(config.WithInterceptors(rec, inj)))
	noRetry := common.NoRetryPolicy()

	in := objectstorage.CreateBucketRequest{
		NamespaceName: ns,
		CreateBucketDetails: objectstorage.CreateBucketDetails{
			Name: common.String("intercepted"), CompartmentId: common.String(config.DefaultTenancyOCID),
		},
		RequestMetadata: common.RequestMetadata{RetryPolicy: &noRetry},
	}

	injected := cerrors.New(cerrors.Throttled, "injected")
	inj.Set(inject.Rule{Native: "objectstorage", Operation: "CreateBucketWith"}, injected, inject.NewCountdown(1))

	_, err := client.CreateBucket(t.Context(), in)

	var se common.ServiceError

	require.ErrorAs(t, err, &se)
	assert.Equal(t, http.StatusTooManyRequests, se.GetHTTPStatusCode())

	_, err = client.CreateBucket(t.Context(), in)
	require.NoError(t, err)

	calls := rec.CallsFor("storage", "CreateBucketWith")
	require.Len(t, calls, 2)
	assert.True(t, errors.Is(calls[0].Error, injected))
	assert.NoError(t, calls[1].Error)
}
