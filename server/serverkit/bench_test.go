package serverkit

import (
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

// BenchmarkServeS3Get measures one S3 GetObject through the whole serve
// handler chain, and reports the p50 and p99 latency, so a change to the
// per-request wrappers shows up as a number.
func BenchmarkServeS3Get(b *testing.B) {
	app, err := New(&Config{
		Providers: []string{"aws"}, Host: "127.0.0.1", Ports: map[string]string{"aws": "0"},
		Admin: true, Out: io.Discard,
	})
	if err != nil {
		b.Fatal(err)
	}

	srv := httptest.NewServer(app.handlerFor(app.backends["aws"], nil))
	defer srv.Close()

	for _, path := range []string{"/bench", "/bench/key"} {
		benchDo(b, srv.Client(), http.MethodPut, srv.URL+path, "object body")
	}

	lat := make([]time.Duration, 0, b.N)

	b.ResetTimer()

	for range b.N {
		start := time.Now()

		benchDo(b, srv.Client(), http.MethodGet, srv.URL+"/bench/key", "")

		lat = append(lat, time.Since(start))
	}

	b.StopTimer()

	slices.Sort(lat)
	b.ReportMetric(float64(lat[len(lat)/2].Microseconds()), "p50-us")
	b.ReportMetric(float64(lat[len(lat)*99/100].Microseconds()), "p99-us")
}

func benchDo(b *testing.B, c *http.Client, method, url, body string) {
	b.Helper()

	req, err := http.NewRequestWithContext(b.Context(), method, url, strings.NewReader(body))
	if err != nil {
		b.Fatal(err)
	}

	resp, err := c.Do(req)
	if err != nil {
		b.Fatal(err)
	}

	defer resp.Body.Close()

	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		b.Fatal(err)
	}

	if resp.StatusCode != http.StatusOK {
		b.Fatalf("%s %s = %d", method, url, resp.StatusCode)
	}
}
