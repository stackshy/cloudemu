package sharedpath

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHostLabel(t *testing.T) {
	cases := []struct {
		host, want string
	}{
		{"alloydb.googleapis.com", AlloyDB},
		{"ALLOYDB.googleapis.com:443", AlloyDB},
		{"container.mtls.googleapis.com", Container},
		{"us-central1-aiplatform.googleapis.com", AIPlatform},
		{"redis.localhost:4569", Redis},
		{"storage.googleapis.com", ""},
		{"www.googleapis.com", ""},
		{"googleapis.com", ""},
		{"localhost:4569", ""},
		{"host.docker.internal:4569", ""},
		{"cloudemu:4569", ""},
		{"alloydb.example.com", ""},
		{"", ""},
	}

	for _, tc := range cases {
		if got := hostLabel(tc.host); got != tc.want {
			t.Errorf("hostLabel(%q) = %q, want %q", tc.host, got, tc.want)
		}
	}
}

func TestNamed(t *testing.T) {
	cases := []struct {
		host, aliasHost, want string
	}{
		{"alloydb.googleapis.com:443", "", AlloyDB},
		{"redis.localhost:4569", "", Redis},
		{"BigQuery.googleapis.com", "", "bigquery"},
		{"cloudfunctions.mtls.googleapis.com:443", "", "cloudfunctions"},
		{"us-east4-bigquery.googleapis.com", "", "bigquery"},
		{"bigquery.us-east4.rep.googleapis.com", "", "bigquery"},
		{"localhost:4569", "", ""},
		{"gcp.localhost:4569", "", ""},
		{"alloydb.example.com", "", ""},
		{"localhost:4569", "cloudfunctions.googleapis.com", "cloudfunctions"},
		{"localhost:4569", "redis.googleapis.com", Redis},
		{"redis.googleapis.com", "cloudfunctions.googleapis.com", "cloudfunctions"},
	}

	for _, tc := range cases {
		in := httptest.NewRequest(http.MethodGet, "/$discovery/rest", nil)
		in.Host = tc.host

		if tc.aliasHost != "" {
			in = in.WithContext(WithHost(in.Context(), tc.aliasHost))
		}

		if got := Named(in); got != tc.want {
			t.Errorf("Named(host %q, alias %q) = %q, want %q", tc.host, tc.aliasHost, got, tc.want)
		}
	}
}
func TestYieldAndIs(t *testing.T) {
	hinted := func(host string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/v1/projects/p/locations/l/instances", nil)
		r.Host = host

		return r
	}

	cases := []struct {
		name  string
		r     *http.Request
		yield bool
		is    bool
	}{
		{"no hint", hinted("localhost:4569"), false, false},
		{"hint names me", hinted("file.googleapis.com"), false, true},
		{"hint names a group member", hinted("redis.googleapis.com"), true, false},
		{"hint outside the group", hinted("alloydb.googleapis.com"), false, false},
	}

	for _, tc := range cases {
		if got := Yield(tc.r, File, Redis, DataFusion, SecureSourceManager); got != tc.yield {
			t.Errorf("%s: Yield = %v, want %v", tc.name, got, tc.yield)
		}

		if got := Is(tc.r, File); got != tc.is {
			t.Errorf("%s: Is = %v, want %v", tc.name, got, tc.is)
		}
	}
}

func TestIsZone(t *testing.T) {
	cases := map[string]bool{
		"us-central1-a": true, "europe-west4-c": true,
		"us-central1": false, "-": false, "global": false, "us-a": false, "": false, "us-central1-ab": false,
	}

	for loc, want := range cases {
		if got := IsZone(loc); got != want {
			t.Errorf("IsZone(%q) = %v, want %v", loc, got, want)
		}
	}
}
