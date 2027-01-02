package monitor_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/monitor/armmonitor"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

const metricsAccountID = "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Storage/storageAccounts/metricsacct"

// TestSDKMetricsAfterBlobGets reads blobs with azblob and lists the storage
// account's metrics with armmonitor: every GET counts, at one minute, for the
// 93 days Azure Monitor keeps a metric.
func TestSDKMetricsAfterBlobGets(t *testing.T) {
	const (
		day  = 24 * time.Hour
		gets = 30
		body = "blob body"
	)

	ctx := context.Background()
	fc := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 10, 0, time.UTC))
	start := fc.Now().Truncate(time.Minute)

	ts := httptest.NewTLSServer(azureserver.NewFromProvider(cloudemu.NewAzure(config.WithAzureSubscriptions("sub-1"), config.WithClock(fc))))
	t.Cleanup(ts.Close)
	ensureRG(t, ts, "sub-1", "rg-1")

	if code, got := doJSON(t, ts, http.MethodPut, metricsAccountID+"?api-version=2023-01-01",
		`{"location":"westus2","kind":"StorageV2","sku":{"name":"Standard_LRS"}}`); code/100 != 2 {
		t.Fatalf("PUT storage account = %d %v", code, got)
	}

	blobs, err := azblob.NewClientWithNoCredential(ts.URL+"/metricsacct/", &azblob.ClientOptions{ClientOptions: armClientOptions(ts).ClientOptions})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := blobs.CreateContainer(ctx, "metrics", nil); err != nil {
		t.Fatal(err)
	}

	if _, err := blobs.UploadBuffer(ctx, "metrics", "k", []byte(body), nil); err != nil {
		t.Fatal(err)
	}

	fc.Advance(time.Minute)

	for range gets {
		out, err := blobs.DownloadStream(ctx, "metrics", "k", nil)
		if err != nil {
			t.Fatal(err)
		}

		if _, err := io.Copy(io.Discard, out.Body); err != nil {
			t.Fatal(err)
		}

		out.Body.Close()
	}

	client, err := armmonitor.NewMetricsClient("sub-1", sdkconfig.AzureCredential(), armClientOptions(ts))
	if err != nil {
		t.Fatal(err)
	}

	// read returns the totals of the metric per minute that has data.
	read := func(metric string) map[string]float64 {
		t.Helper()

		res, err := client.List(ctx, metricsAccountID, &armmonitor.MetricsClientListOptions{
			Metricnames: to.Ptr(metric), Aggregation: to.Ptr("total"), Interval: to.Ptr("PT1M"),
			Timespan: to.Ptr(start.Format(time.RFC3339) + "/" + start.Add(5*time.Minute).Format(time.RFC3339)),
		})
		if err != nil {
			t.Fatal(err)
		}

		out := map[string]float64{}

		for _, series := range res.Value[0].Timeseries {
			for _, p := range series.Data {
				if p.Total != nil {
					out[p.TimeStamp.Sub(start).String()] = *p.Total
				}
			}
		}

		return out
	}

	for _, age := range []time.Duration{2 * time.Minute, 92 * day} {
		fc.Set(start.Add(age))

		if got := read("Transactions"); got["1m0s"] != gets {
			t.Errorf("after %v: Transactions = %v, want %d in the second minute", age, got, gets)
		}

		if got := read("Egress"); len(got) != 1 || got["1m0s"] != float64(gets*len(body)) {
			t.Errorf("after %v: Egress = %v, want %d in the second minute", age, got, gets*len(body))
		}
	}

	fc.Set(start.Add(94 * day))

	if got := read("Transactions"); len(got) != 0 {
		t.Errorf("Transactions after 94 days = %v, want none", got)
	}
}

func TestSDKEmptyRangeUsesMetricUnit(t *testing.T) {
	srv, _ := newMonitorServer(t)
	putVM(t, srv, "vm1")

	ts := httptest.NewTLSServer(srv.Config.Handler)
	t.Cleanup(ts.Close)

	client, err := armmonitor.NewMetricsClient("sub-1", sdkconfig.AzureCredential(), armClientOptions(ts))
	if err != nil {
		t.Fatal(err)
	}

	res, err := client.List(context.Background(), vmURIFor("vm1"), &armmonitor.MetricsClientListOptions{
		Metricnames: to.Ptr("Percentage CPU"),
		Timespan:    to.Ptr("2020-01-01T00:00:00Z/2020-01-01T01:00:00Z"),
	})
	if err != nil {
		t.Fatal(err)
	}

	if len(res.Value) != 1 || res.Value[0] == nil || res.Value[0].Unit == nil || *res.Value[0].Unit != armmonitor.MetricUnitPercent {
		t.Fatalf("expected one Percentage CPU metric with unit Percent, got %+v", res.Value)
	}

	for _, series := range res.Value[0].Timeseries {
		if len(series.Data) != 0 {
			t.Fatalf("expected an empty timespan, got %d samples", len(series.Data))
		}
	}
}
