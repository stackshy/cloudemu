package gcp

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
)

func TestNormalizeAlias(t *testing.T) {
	cases := []struct {
		name, target, wantPath, wantAPI string
	}{
		{"alias keeps version", "/alloydb.googleapis.com/v1/projects/p/locations/l/clusters", "/v1/projects/p/locations/l/clusters", sharedpath.AlloyDB},
		{"alias with query", "/managedkafka.googleapis.com/v1/projects/p/locations/l/clusters?pageSize=5", "/v1/projects/p/locations/l/clusters", sharedpath.ManagedKafka},
		{"regional vertex alias", "/us-central1-aiplatform.googleapis.com/v1/projects/p/locations/us-central1/endpoints", "/v1/projects/p/locations/us-central1/endpoints", sharedpath.AIPlatform},
		{"unknown label strips without hint", "/storage.googleapis.com/storage/v1/b", "/storage/v1/b", ""},
		{"bare alias", "/redis.googleapis.com", "/", sharedpath.Redis},
		{"plain v1 untouched", "/v1/projects/p/locations/l/clusters", "/v1/projects/p/locations/l/clusters", ""},
		{"storage untouched", "/storage/v1/b", "/storage/v1/b", ""},
		{"upload untouched", "/upload/storage/v1/b/bkt/o", "/upload/storage/v1/b/bkt/o", ""},
		{"direct media untouched", "/b/o", "/b/o", ""},
		{"admin untouched", "/_cloudemu/snapshot", "/_cloudemu/snapshot", ""},
		{"suffix only segment untouched", "/.googleapis.com/v1", "/.googleapis.com/v1", ""},
		{"later segment untouched", "/v1/alloydb.googleapis.com/x", "/v1/alloydb.googleapis.com/x", ""},
		{"root untouched", "/", "/", ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := httptest.NewRequest(http.MethodGet, tc.target, nil)
			before := in.URL.Path

			out := NormalizeAlias(in)
			if out.URL.Path != tc.wantPath {
				t.Errorf("path = %q, want %q", out.URL.Path, tc.wantPath)
			}

			if got := sharedpath.API(out); got != tc.wantAPI {
				t.Errorf("API = %q, want %q", got, tc.wantAPI)
			}

			if in.URL.Path != before {
				t.Errorf("input request mutated: %q", in.URL.Path)
			}

			if tc.wantPath == before && out != in {
				t.Error("non-alias path returned a new request")
			}
		})
	}
}

func TestNormalizeAliasRawPath(t *testing.T) {
	in := httptest.NewRequest(http.MethodGet, "/storage.googleapis.com/storage/v1/b/bkt/o/a%2Fb", nil)

	out := NormalizeAlias(in)
	if out.URL.Path != "/storage/v1/b/bkt/o/a/b" || out.URL.RawPath != "/storage/v1/b/bkt/o/a%2Fb" {
		t.Fatalf("path=%q raw=%q", out.URL.Path, out.URL.RawPath)
	}
}

func TestAliasHintWinsOverHost(t *testing.T) {
	in := httptest.NewRequest(http.MethodGet, "/redis.googleapis.com/v1/projects/p/locations/l/instances", nil)
	in.Host = "file.googleapis.com"

	out := NormalizeAlias(in)
	if got := sharedpath.API(out); got != sharedpath.Redis {
		t.Fatalf("API = %q, want %q", got, sharedpath.Redis)
	}
}
