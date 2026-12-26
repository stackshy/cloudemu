package archguard

import (
	"slices"
	"strings"
	"testing"
)

// driverlessServices are the packages directly under services/ that hold code
// of their own and wrap no driver (docs/STRUCTURE.md section 4).
func driverlessServices() []string {
	return []string{"azureidentity", "cloudformation", "cost", "pricing", "resourcediscovery", "scope"}
}

// engineViews are the subpackages next to a driver/ that turn a driver into
// what an opt-in real engine needs.
func engineViews() []string {
	return []string{
		"cache/cacheengine", "compute/computeengine", "container/containerengine", "relationaldb/dbengine",
		"serverless/funcengine", "storage/storageengine",
	}
}

// TestGuardNoPortableWrappers keeps services/<svc> to its driver/ package. A
// type there that wraps a driver is a second place for recording, metrics,
// rate limit, errors and latency, and it covers only the methods someone
// wrote; the generated intercept_gen.go of the provider covers every method.
// Strict, no ratchet: a new driverless or engine package is added to the
// lists above and to docs/STRUCTURE.md.
func TestGuardNoPortableWrappers(t *testing.T) {
	for _, f := range portableFiles(repo(t).files) {
		t.Errorf("%s: only driver/ holds code under services/<svc>. Rules go into the provider, and an interceptor "+
			"(config.WithInterceptors) covers every driver call", f)
	}
}

// portableFiles returns the Go files under services/, tests included, that
// are in no driver/ tree, driverless package or engine view.
func portableFiles(files []string) []string {
	var out []string

	for _, f := range files {
		parts := strings.Split(f, "/")
		if len(parts) < 3 || parts[0] != "services" || !strings.HasSuffix(f, ".go") {
			continue
		}

		if parts[2] == "driver" || slices.Contains(driverlessServices(), parts[1]) ||
			slices.Contains(engineViews(), parts[1]+"/"+parts[2]) {
			continue
		}

		out = append(out, f)
	}

	return out
}

// TestPortableFiles checks the guard's rule on a made-up file list.
func TestPortableFiles(t *testing.T) {
	files := []string{
		"services/storage/storage.go", "services/storage/storage_test.go", "services/storage/driver/driver.go",
		"services/storage/driver/tags/tags.go", "services/storage/storageengine/storageengine.go",
		"services/storage/bucket/bucket.go", "services/cost/cost.go", "services/driver/driver.go", "providers/aws/s3/s3.go",
	}

	want := []string{
		"services/storage/storage.go", "services/storage/storage_test.go", "services/storage/bucket/bucket.go",
		"services/driver/driver.go",
	}

	if got := portableFiles(files); !slices.Equal(got, want) {
		t.Errorf("portable files = %q, want %q", got, want)
	}
}
