package objectstorage_test

import (
	"errors"
	"io"
	"net/http"
	"strings"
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

// TestSDKObjectReadKeepsOperationName: a rule for the operation a GET or a HEAD
// was always recorded as covers it, although the provider reads with a method of
// its own.
func TestSDKObjectReadKeepsOperationName(t *testing.T) {
	rec, inj := recorder.New(config.RealClock{}), inject.NewInjector()
	client, ns := sdkFor(t, ociprovider.New(config.WithInterceptors(rec, inj)))
	ctx, noRetry := t.Context(), common.NoRetryPolicy()
	meta := common.RequestMetadata{RetryPolicy: &noRetry}
	bucket, object := common.String("reads"), common.String("a.txt")

	_, err := client.CreateBucket(ctx, objectstorage.CreateBucketRequest{NamespaceName: ns,
		CreateBucketDetails: objectstorage.CreateBucketDetails{Name: bucket, CompartmentId: common.String(config.DefaultTenancyOCID)}})
	require.NoError(t, err)

	_, err = client.PutObject(ctx, objectstorage.PutObjectRequest{NamespaceName: ns, BucketName: bucket, ObjectName: object,
		ContentLength: common.Int64(4), PutObjectBody: io.NopCloser(strings.NewReader("body"))})
	require.NoError(t, err)

	for operation, read := range map[string]func() error{
		"GetObject": func() error {
			_, err := client.GetObject(ctx, objectstorage.GetObjectRequest{
				NamespaceName: ns, BucketName: bucket, ObjectName: object, RequestMetadata: meta})
			return err
		},
		"ObjectDetailsOf": func() error {
			_, err := client.HeadObject(ctx, objectstorage.HeadObjectRequest{
				NamespaceName: ns, BucketName: bucket, ObjectName: object, RequestMetadata: meta})
			return err
		},
	} {
		t.Run(operation, func(t *testing.T) {
			rec.Reset()
			require.NoError(t, read())

			require.Len(t, rec.CallsFor("storage", operation), 1)

			inj.Set(inject.Rule{Native: "objectstorage", Operation: operation},
				cerrors.New(cerrors.Unavailable, "injected"), inject.NewCountdown(1))

			var se common.ServiceError

			require.ErrorAs(t, read(), &se)
			assert.Equal(t, http.StatusServiceUnavailable, se.GetHTTPStatusCode())
			require.NoError(t, read())
		})
	}
}
