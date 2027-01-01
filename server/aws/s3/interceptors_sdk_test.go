package s3_test

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/inject"
	"github.com/stackshy/cloudemu/v2/features/ratelimit"
	"github.com/stackshy/cloudemu/v2/features/recorder"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// interceptedClient returns an SDK client, retries off, of a server whose S3
// runs the interceptors.
func interceptedClient(t *testing.T, list ...config.Interceptor) *awss3.Client {
	t.Helper()

	cloud := cloudemu.NewAWS(config.WithInterceptors(list...))

	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{S3: cloud.S3}))
	t.Cleanup(ts.Close)

	return awss3.NewFromConfig(sdkconfig.AWS(ts.URL, "us-east-1", "test", "test", ""), func(o *awss3.Options) {
		o.UsePathStyle = true
		o.RetryMaxAttempts = 1
	})
}

// TestSDKInterceptorsOnProvider: an error injected on the provider reaches the
// SDK, and the recorder on the same provider holds the call with that error.
func TestSDKInterceptorsOnProvider(t *testing.T) {
	rec, inj := recorder.New(config.RealClock{}), inject.NewInjector()
	client := interceptedClient(t, rec, inj)
	injected := cerrors.New(cerrors.PermissionDenied, "injected")
	in := &awss3.DeleteBucketInput{Bucket: aws.String("intercepted")}

	mustCreateBucket(t, client, "intercepted")

	inj.Set(inject.Rule{Native: "s3", Operation: "DeleteBucket"}, injected, inject.NewCountdown(1))

	_, err := client.DeleteBucket(t.Context(), in)
	requireAPIError(t, err, 403, "AccessDenied")

	if _, err := client.DeleteBucket(t.Context(), in); err != nil {
		t.Fatalf("DeleteBucket after the injected error: %v", err)
	}

	calls := rec.CallsFor("storage", "DeleteBucket")
	if len(calls) != 2 || calls[0].Error != error(injected) || calls[1].Error != nil {
		t.Fatalf("recorded DeleteBucket calls = %+v, want the injected error, then a success", calls)
	}
}

// TestSDKRateLimitOncePerRequest: a request takes one token however many
// provider calls it makes, and a refused request is refused in all of them. A
// PutObject makes two calls: the write and the read of the stored ETag.
func TestSDKRateLimitOncePerRequest(t *testing.T) {
	const burst = 3

	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	rec := recorder.New(clock)
	client := interceptedClient(t, rec, ratelimit.New(1, burst, clock))

	mustCreateBucket(t, client, "limited")

	put := func(key string) ([]recorder.Call, error) {
		before := rec.CallCount()
		_, err := client.PutObject(t.Context(), &awss3.PutObjectInput{Bucket: aws.String("limited"), Key: aws.String(key)})

		return rec.Calls()[before:], err
	}

	for _, key := range []string{"a", "b"} {
		calls, err := put(key)
		if err != nil || len(calls) < 2 {
			t.Fatalf("PutObject %s within the burst: %v, provider calls %+v; want success and two calls", key, err, calls)
		}
	}

	calls, err := put("c")
	if err == nil || len(calls) == 0 {
		t.Fatalf("PutObject beyond the burst: err %v, provider calls %+v; want it refused by the limiter", err, calls)
	}

	for _, c := range calls {
		if !cerrors.IsThrottled(c.Error) {
			t.Errorf("%s of the refused request: %v, want Throttled", c.Operation, c.Error)
		}
	}

	clock.Advance(time.Second)

	if _, err := put("c"); err != nil {
		t.Fatalf("PutObject after a refill: %v", err)
	}
}
