package monitoring_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"cloud.google.com/go/storage"
	monitoring "google.golang.org/api/monitoring/v3"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

const day = 24 * time.Hour

// newClockServer serves a whole GCP on a clock the test moves.
func newClockServer(t *testing.T) (*httptest.Server, *monitoring.Service, *config.FakeClock) {
	t.Helper()

	clk := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 10, 0, time.UTC))
	ts := httptest.NewServer(gcpserver.NewFromProvider(cloudemu.NewGCP(config.WithGCPProjects("p1"), config.WithClock(clk), config.WithProjectID("p1"))))
	t.Cleanup(ts.Close)

	return ts, newClient(t, ts), clk
}

// totals lists the points of the only series a filter selects, by end time.
func totals(t *testing.T, svc *monitoring.Service, clk *config.FakeClock, filter string) map[string]float64 {
	t.Helper()

	res, err := svc.Projects.TimeSeries.List("projects/p1").Filter(filter).
		IntervalStartTime(rfc(clk.Now().Add(-800 * day))).IntervalEndTime(rfc(clk.Now())).Do()
	if err != nil {
		t.Fatal(err)
	}

	out := map[string]float64{}

	for _, s := range res.TimeSeries {
		for _, p := range s.Points {
			out[p.Interval.EndTime] += *p.Value.DoubleValue
		}
	}

	if len(res.TimeSeries) > 1 {
		t.Fatalf("%d series for %s, want 1", len(res.TimeSeries), filter)
	}

	return out
}

// TestSDKTimeSeriesAfterGCSGets reads objects with the storage SDK and lists
// the bucket's request metrics: every GET counts, by the minute for 6 weeks and
// by 10 minutes after that.
func TestSDKTimeSeriesAfterGCSGets(t *testing.T) {
	const gets, body = 30, "object body"

	ctx := context.Background()
	ts, svc, clk := newClockServer(t)

	c, err := storage.NewClient(ctx, sdkconfig.GCP(ts.URL+"/storage/v1/", nil, "")...)
	if err != nil {
		t.Fatal(err)
	}

	defer c.Close()

	b := c.Bucket("metrics-bucket")
	if err := b.Create(ctx, "p1", nil); err != nil {
		t.Fatal(err)
	}

	w := b.Object("k").NewWriter(ctx)
	if _, err := io.WriteString(w, body); err != nil {
		t.Fatal(err)
	}

	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	clk.Advance(time.Minute)

	for range gets {
		r, err := b.Object("k").NewReader(ctx)
		if err != nil {
			t.Fatal(err)
		}

		if _, err := io.Copy(io.Discard, r); err != nil {
			t.Fatal(err)
		}

		r.Close()
		clk.Advance(time.Second)
	}

	const (
		bucket  = ` AND resource.type="gcs_bucket" AND resource.labels.bucket_name="metrics-bucket"`
		sent    = `metric.type="storage.googleapis.com/network/sent_bytes_count"` + bucket
		request = `metric.type="storage.googleapis.com/api/request_count"` + bucket
	)

	if got := totals(t, svc, clk, sent); len(got) != 1 || got["2026-01-01T00:01:00Z"] != float64(gets*len(body)) {
		t.Errorf("sent bytes = %v, want %d in the second minute", got, gets*len(body))
	}

	before := totals(t, svc, clk, request)
	if len(before) != 2 || before["2026-01-01T00:01:00Z"] != gets {
		t.Errorf("requests = %v, want two minutes with %d in the second", before, gets)
	}

	clk.Advance(43 * day)

	want := before["2026-01-01T00:00:00Z"] + gets
	if got := totals(t, svc, clk, request); len(got) != 1 || got["2026-01-01T00:00:00Z"] != want {
		t.Errorf("requests after 43 days = %v, want %v in the first 10 minutes", got, want)
	}

	clk.Advance(690 * day)

	if got := totals(t, svc, clk, request); len(got) != 0 {
		t.Errorf("requests after 733 days = %v, want none", got)
	}
}

// TestSDKTimeSeriesWriteRate writes to one custom series: a point less than 5
// seconds after the last is INVALID_ARGUMENT and is not stored.
func TestSDKTimeSeriesWriteRate(t *testing.T) {
	_, svc, clk := newClockServer(t)

	point := func(v float64) *monitoring.TimeSeries {
		return &monitoring.TimeSeries{
			Metric:   &monitoring.Metric{Type: "custom.googleapis.com/rate"},
			Resource: &monitoring.MonitoredResource{Type: "global"},
			Points: []*monitoring.Point{{
				Interval: &monitoring.TimeInterval{EndTime: rfc(clk.Now())}, Value: &monitoring.TypedValue{DoubleValue: &v},
			}},
		}
	}

	send := func(v float64) error {
		_, err := svc.Projects.TimeSeries.Create("projects/p1",
			&monitoring.CreateTimeSeriesRequest{TimeSeries: []*monitoring.TimeSeries{point(v)}}).Do()

		return err
	}

	if err := send(1); err != nil {
		t.Fatal(err)
	}

	clk.Advance(4 * time.Second)
	wantCode(t, send(2), http.StatusBadRequest, "more frequently")
	clk.Advance(time.Second)

	if err := send(3); err != nil {
		t.Fatal(err)
	}

	got := totals(t, svc, clk, `metric.type="custom.googleapis.com/rate"`)
	if len(got) != 2 || got["2026-01-01T00:00:10Z"] != 1 || got["2026-01-01T00:00:15Z"] != 3 {
		t.Errorf("points = %v, want 1 and 3 at the time each was written", got)
	}
}
