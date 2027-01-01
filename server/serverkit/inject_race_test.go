package serverkit

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

// TestInjectRace sets, lists and clears faults over the admin API while eight
// clients call S3. Every call either succeeds or fails with an injected error,
// and once the faults are gone every call succeeds.
func TestInjectRace(t *testing.T) {
	const clients, calls, rounds = 8, 40, 60

	_, h := timeTravelApp(t)

	srv := httptest.NewServer(h)
	defer srv.Close()

	client := s3.NewFromConfig(sdkconfig.AWS(srv.URL, "us-east-1", "test", "test", ""), func(o *s3.Options) {
		o.UsePathStyle = true
		o.Retryer = aws.NopRetryer{}
	})

	if _, err := client.CreateBucket(t.Context(), &s3.CreateBucketInput{Bucket: aws.String("race")}); err != nil {
		t.Fatal(err)
	}

	list := func(id int) error {
		_, err := client.ListObjectsV2(t.Context(), &s3.ListObjectsV2Input{Bucket: aws.String("race"), Prefix: aws.String(fmt.Sprint(id))})

		return err
	}

	var wg sync.WaitGroup

	for id := range clients {
		wg.Go(func() {
			for range calls {
				var api smithy.APIError
				if err := list(id); err != nil && (!errors.As(err, &api) || api.ErrorMessage() != "race fault") {
					t.Errorf("client %d: %v, want success or the injected error", id, err)
				}
			}
		})
	}

	for range rounds {
		for _, c := range []struct{ method, path, body string }{
			{http.MethodPost, "inject", `{"native":"s3","code":"Throttled","message":"race fault","policy":{"type":"nth","n":2}}`},
			{http.MethodPost, "chaos", `{"scenario":"latency","native":"s3","duration":"1m","latency":"1ms"}`},
			{http.MethodGet, "inject", ""},
			{http.MethodGet, "chaos", ""},
			{http.MethodDelete, "inject?native=s3", ""},
			{http.MethodDelete, "chaos", ""},
		} {
			if rec := ttDo(t, h, c.method, "/_cloudemu/"+c.path, c.body); rec.Code != http.StatusOK {
				t.Fatalf("%s %s = %d %s", c.method, c.path, rec.Code, rec.Body)
			}
		}
	}

	wg.Wait()

	for id := range clients {
		if err := list(id); err != nil {
			t.Errorf("after the faults were cleared: %v", err)
		}
	}
}
