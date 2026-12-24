package gcs_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"
)

func getJSON(t *testing.T, hc *http.Client, url string, out any) int {
	t.Helper()

	resp, err := hc.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)
	if out != nil && resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal(raw, out); err != nil {
			t.Fatalf("decode %s: %v; body: %s", url, err, raw)
		}
	}

	return resp.StatusCode
}

type storageLayout struct {
	Kind                  string `json:"kind"`
	Bucket                string `json:"bucket"`
	Location              string `json:"location"`
	LocationType          string `json:"locationType"`
	HierarchicalNamespace *struct {
		Enabled bool `json:"enabled"`
	} `json:"hierarchicalNamespace"`
}

// TestBucketStorageLayout covers buckets.getStorageLayout, which gcloud calls
// before every upload.
func TestBucketStorageLayout(t *testing.T) {
	base, hc := newRawServer(t)

	mkBucket(t, base, hc, "bucket1")

	var got storageLayout
	if code := getJSON(t, hc, base+"/storage/v1/b/bucket1/storageLayout?alt=json", &got); code != http.StatusOK {
		t.Fatalf("storageLayout status = %d, want 200", code)
	}

	if got.Kind != "storage#storageLayout" || got.Bucket != "bucket1" {
		t.Errorf("kind/bucket = %q/%q, want storage#storageLayout/bucket1", got.Kind, got.Bucket)
	}

	if got.Location != "US" || got.LocationType != "multi-region" {
		t.Errorf("location = %q (%q), want US (multi-region)", got.Location, got.LocationType)
	}

	if got.HierarchicalNamespace == nil || got.HierarchicalNamespace.Enabled {
		t.Errorf("hierarchicalNamespace = %+v, want {enabled:false}", got.HierarchicalNamespace)
	}

	if code := getJSON(t, hc, base+"/storage/v1/b/missing/storageLayout", nil); code != http.StatusNotFound {
		t.Errorf("missing bucket status = %d, want 404", code)
	}
}

// TestBucketStorageLayoutRegional checks that the layout reports the same
// location as the bucket itself.
func TestBucketStorageLayoutRegional(t *testing.T) {
	base, hc := newRawServer(t)

	body := `{"name":"bucket2","location":"us-central1"}`

	resp, err := hc.Post(base+"/storage/v1/b?project="+e2eProject, "application/json", bytes.NewReader([]byte(body)))
	if err != nil {
		t.Fatalf("create bucket: %v", err)
	}
	resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create bucket status = %d", resp.StatusCode)
	}

	var bucket struct {
		Location     string `json:"location"`
		LocationType string `json:"locationType"`
	}
	if code := getJSON(t, hc, base+"/storage/v1/b/bucket2", &bucket); code != http.StatusOK {
		t.Fatalf("get bucket status = %d", code)
	}

	var got storageLayout
	if code := getJSON(t, hc, base+"/storage/v1/b/bucket2/storageLayout", &got); code != http.StatusOK {
		t.Fatalf("storageLayout status = %d, want 200", code)
	}

	if got.Location != bucket.Location || got.LocationType != bucket.LocationType {
		t.Errorf("layout location = %q (%q), bucket has %q (%q)",
			got.Location, got.LocationType, bucket.Location, bucket.LocationType)
	}

	if got.LocationType != "region" {
		t.Errorf("locationType = %q, want region", got.LocationType)
	}
}
