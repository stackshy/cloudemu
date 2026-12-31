package memorystore_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"

	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
	redis "google.golang.org/api/redis/v1"
)

// TestSDKLocationScoping locks the per-location semantics of the real
// Memorystore API: an instance id is unique per (project, location), so Get in
// the wrong location is NOT_FOUND, List is scoped to its parent's region, and the
// "-" location wildcard aggregates every region with each instance reported under
// its actual location (never the wildcard).
func TestSDKLocationScoping(t *testing.T) {
	svc := newRedisService(t)
	ctx := context.Background()

	const project = "demo"

	loc := func(region string) string { return "projects/" + project + "/locations/" + region }
	name := func(region, id string) string { return loc(region) + "/instances/" + id }

	create := func(region, id string) {
		t.Helper()

		if _, err := svc.Projects.Locations.Instances.Create(loc(region), &redis.Instance{
			Tier:         "BASIC",
			MemorySizeGb: 1,
		}).InstanceId(id).Context(ctx).Do(); err != nil {
			t.Fatalf("Create(%s/%s): %v", region, id, err)
		}
	}

	create("us-central1", "central-cache")
	create("us-east1", "east-cache")

	// Get in the correct location succeeds and reports the true resource name.
	got, err := svc.Projects.Locations.Instances.Get(name("us-central1", "central-cache")).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get(us-central1/central-cache): %v", err)
	}

	if got.Name != name("us-central1", "central-cache") {
		t.Errorf("name: got %q want %q", got.Name, name("us-central1", "central-cache"))
	}

	if got.LocationId != "us-central1-a" {
		t.Errorf("locationId: got %q want us-central1-a", got.LocationId)
	}

	// Get with the WRONG location for an existing id is NOT_FOUND (not a phantom
	// resource named after the request path).
	_, err = svc.Projects.Locations.Instances.Get(name("us-east1", "central-cache")).Context(ctx).Do()
	assertNotFound(t, err, "Get(wrong location)")

	// List is scoped to its parent region.
	assertListNames(t, svc, loc("us-central1"), []string{name("us-central1", "central-cache")})
	assertListNames(t, svc, loc("us-east1"), []string{name("us-east1", "east-cache")})
	assertListNames(t, svc, loc("europe-west1"), nil)

	// The "-" wildcard aggregates all regions, each under its actual location.
	assertListNames(t, svc, loc("-"), []string{
		name("us-central1", "central-cache"),
		name("us-east1", "east-cache"),
	})

	// Patch/Delete in the wrong location are NOT_FOUND.
	_, err = svc.Projects.Locations.Instances.Patch(name("us-east1", "central-cache"),
		&redis.Instance{MemorySizeGb: 2}).UpdateMask("memorySizeGb").Context(ctx).Do()
	assertNotFound(t, err, "Patch(wrong location)")

	_, err = svc.Projects.Locations.Instances.Delete(name("us-east1", "central-cache")).Context(ctx).Do()
	assertNotFound(t, err, "Delete(wrong location)")

	// The instance is untouched by the wrong-location mutations.
	after, err := svc.Projects.Locations.Instances.Get(name("us-central1", "central-cache")).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get after wrong-location mutations: %v", err)
	}

	if after.MemorySizeGb != 1 {
		t.Errorf("memorySizeGb changed by wrong-location patch: got %d want 1", after.MemorySizeGb)
	}
}

// TestSDKSameInstanceIDPerLocationAndProject guards that an instance id only has
// to be unique within a project and location: the same id in another region or
// project is a separate instance.
func TestSDKSameInstanceIDPerLocationAndProject(t *testing.T) {
	svc := newRedisService(t)
	ctx := context.Background()
	instances := svc.Projects.Locations.Instances

	parents := []string{
		"projects/demo/locations/us-central1",
		"projects/demo/locations/europe-west1",
		"projects/" + otherProject + "/locations/us-central1",
	}

	for i, p := range parents {
		if _, err := instances.Create(p, &redis.Instance{Tier: "BASIC", MemorySizeGb: int64(i + 1)}).
			InstanceId("same").Context(ctx).Do(); err != nil {
			t.Fatalf("Create in %s: %v", p, err)
		}
	}

	_, err := instances.Create(parents[0], &redis.Instance{Tier: "BASIC", MemorySizeGb: 1}).
		InstanceId("same").Context(ctx).Do()
	assertHTTPCode(t, err, http.StatusConflict)

	if _, err := instances.Patch(parents[1]+"/instances/same", &redis.Instance{MemorySizeGb: 9}).
		UpdateMask("memorySizeGb").Context(ctx).Do(); err != nil {
		t.Fatalf("Patch: %v", err)
	}

	if _, err := instances.Delete(parents[2] + "/instances/same").Context(ctx).Do(); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	for i, want := range []int64{1, 9} {
		name := parents[i] + "/instances/same"

		got, err := instances.Get(name).Context(ctx).Do()
		if err != nil {
			t.Fatalf("Get %s: %v", name, err)
		}

		if got.Name != name || got.MemorySizeGb != want {
			t.Errorf("got %s with %d GB, want %s with %d GB", got.Name, got.MemorySizeGb, name, want)
		}
	}

	_, err = instances.Get(parents[2] + "/instances/same").Context(ctx).Do()
	assertNotFound(t, err, "Get after delete")
	assertListNames(t, svc, "projects/demo/locations/-", []string{
		parents[1] + "/instances/same", parents[0] + "/instances/same",
	})
}

// TestSDKReservedLabelCannotOverrideScoping guards that user-supplied labels
// carrying the reserved cloudemu: prefix can never set or overwrite the internal
// tags that scope an instance. A PATCH (or create) of a cloudemu:gcpLocation
// label must not "teleport" the instance to a phantom region, while an ordinary
// label in the same request is still applied.
func TestSDKReservedLabelCannotOverrideScoping(t *testing.T) {
	svc := newRedisService(t)
	ctx := context.Background()

	const project = "demo"

	loc := func(region string) string { return "projects/" + project + "/locations/" + region }
	name := func(region, id string) string { return loc(region) + "/instances/" + id }

	// Create carrying a reserved label plus an ordinary one. The reserved label
	// must be ignored (the server's own location tag wins); the ordinary one sticks.
	if _, err := svc.Projects.Locations.Instances.Create(loc("us-central1"), &redis.Instance{
		Tier:         "BASIC",
		MemorySizeGb: 1,
		Labels:       map[string]string{"cloudemu:gcpLocation": "us-west1", "team": "core"},
	}).InstanceId("guarded").Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	// The instance lives at its real region, not the phantom one from the label.
	got, err := svc.Projects.Locations.Instances.Get(name("us-central1", "guarded")).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get(real region) after create: %v", err)
	}

	if _, err = svc.Projects.Locations.Instances.Get(name("us-west1", "guarded")).Context(ctx).Do(); err == nil {
		t.Fatalf("Get(phantom region) after create: expected NOT_FOUND, got success")
	} else {
		assertNotFound(t, err, "Get(phantom region) after create")
	}

	// The ordinary label round-trips; the reserved key is never surfaced.
	if got.Labels["team"] != "core" {
		t.Errorf("labels after create = %v, want team=core", got.Labels)
	}

	if _, ok := got.Labels["cloudemu:gcpLocation"]; ok {
		t.Errorf("reserved label leaked into GET labels: %v", got.Labels)
	}

	// PATCH the labels with a reserved one among ordinary ones.
	if _, err = svc.Projects.Locations.Instances.Patch(name("us-central1", "guarded"), &redis.Instance{
		Labels: map[string]string{"cloudemu:gcpLocation": "us-west1", "env": "prod", "team": "core"},
	}).UpdateMask("labels").Context(ctx).Do(); err != nil {
		t.Fatalf("Patch: %v", err)
	}

	// Still reachable at its real region; still absent from the phantom region.
	got, err = svc.Projects.Locations.Instances.Get(name("us-central1", "guarded")).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get(real region) after patch: %v", err)
	}

	if _, err = svc.Projects.Locations.Instances.Get(name("us-west1", "guarded")).Context(ctx).Do(); err == nil {
		t.Fatalf("Get(phantom region) after patch: expected NOT_FOUND, got success")
	} else {
		assertNotFound(t, err, "Get(phantom region) after patch")
	}

	// The ordinary patch label is applied; the reserved key stays hidden.
	if got.Labels["env"] != "prod" || got.Labels["team"] != "core" {
		t.Errorf("labels after patch = %v, want env=prod and team=core", got.Labels)
	}

	if _, ok := got.Labels["cloudemu:gcpLocation"]; ok {
		t.Errorf("reserved label leaked into GET labels after patch: %v", got.Labels)
	}
}

func assertNotFound(t *testing.T, err error, op string) {
	t.Helper()

	if err == nil {
		t.Fatalf("%s: expected NOT_FOUND, got nil", op)
	}

	var ge *googleapi.Error
	if !errors.As(err, &ge) || ge.Code != 404 {
		t.Fatalf("%s: expected HTTP 404, got %v", op, err)
	}
}

func assertListNames(t *testing.T, svc *redis.Service, parent string, want []string) {
	t.Helper()

	ctx := context.Background()

	var got []string

	call := svc.Projects.Locations.Instances.List(parent).Context(ctx)
	if err := call.Pages(ctx, func(page *redis.ListInstancesResponse) error {
		for _, in := range page.Instances {
			got = append(got, in.Name)
		}

		return nil
	}); err != nil {
		t.Fatalf("List(%s): %v", parent, err)
	}

	if len(got) != len(want) {
		t.Fatalf("List(%s): got %d names %v, want %d %v", parent, len(got), got, len(want), want)
	}

	for i := range want {
		if got[i] != want[i] {
			t.Errorf("List(%s)[%d]: got %q want %q (full %v)", parent, i, got[i], want[i], got)
		}
	}
}

// TestSDKMemorystoreLocationsAndOperations covers the calls behind gcloud redis
// regions describe, zones list and operations list on a server that GKE shares.
func TestSDKMemorystoreLocationsAndOperations(t *testing.T) {
	cloud := cloudemu.NewGCP(config.WithGCPProjects(testProject))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{
		Memorystore: cloud.Memorystore, GKE: cloud.GKE, CloudFunctions: cloud.CloudFunctions,
		Operations: cloud.Operations,
	}))
	t.Cleanup(ts.Close)

	ctx := context.Background()

	svc, err := redis.NewService(ctx,
		option.WithEndpoint(ts.URL+"/redis.googleapis.com/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatalf("redis.NewService: %v", err)
	}

	parent := "projects/" + testProject + "/locations/us-central1"

	_, err = svc.Projects.Locations.Instances.Create(parent, &redis.Instance{Tier: "BASIC", MemorySizeGb: 1}).
		InstanceId("ops").Do()
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	ops, err := svc.Projects.Locations.Operations.List(parent).Do()
	if err != nil {
		t.Fatalf("Operations.List: %v", err)
	}

	if len(ops.Operations) != 1 || !strings.HasPrefix(ops.Operations[0].Name, parent+"/operations/") ||
		!ops.Operations[0].Done || !strings.Contains(string(ops.Operations[0].Metadata), "create") {
		t.Fatalf("Operations.List = %+v", ops.Operations)
	}

	loc, err := svc.Projects.Locations.Get(parent).Do()
	if err != nil {
		t.Fatalf("Locations.Get: %v", err)
	}

	if loc.LocationId != "us-central1" || !strings.Contains(string(loc.Metadata), "us-central1-a") {
		t.Fatalf("Locations.Get = %+v, metadata %s", loc, loc.Metadata)
	}

	list, err := svc.Projects.Locations.List("projects/" + testProject).Do()
	if err != nil {
		t.Fatalf("Locations.List: %v", err)
	}

	if len(list.Locations) == 0 || !strings.Contains(string(list.Locations[0].Metadata), "availableZones") {
		t.Fatalf("Locations.List = %+v", list.Locations)
	}

	_, err = svc.Projects.Locations.Get("projects/" + testProject + "/locations/mars-north1").Do()

	var apiErr *googleapi.Error
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusNotFound {
		t.Fatalf("Locations.Get of an unknown region: %v, want 404", err)
	}

	// gcloud redis sends its command in User-Agent without a host hint.
	for _, tc := range []struct{ path, ua, want string }{
		{parent + "/operations", "google-cloud-sdk command/gcloud.redis.operations.list", parent + "/operations/"},
		{"projects/" + testProject + "/locations", "google-cloud-sdk command/gcloud.redis.zones.list", "availableZones"},
		{parent, "google-cloud-sdk command/gcloud.redis.regions.describe", "us-central1-a"},
	} {
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/v1/"+tc.path, http.NoBody)
		if reqErr != nil {
			t.Fatalf("NewRequest(%s): %v", tc.path, reqErr)
		}

		req.Header.Set("User-Agent", tc.ua)

		resp, doErr := http.DefaultClient.Do(req)
		if doErr != nil {
			t.Fatalf("GET %s: %v", tc.path, doErr)
		}

		body, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		if readErr != nil || resp.StatusCode != http.StatusOK || !strings.Contains(string(body), tc.want) {
			t.Fatalf("GET %s (%s): status=%d err=%v body=%s, want %q", tc.path, tc.ua, resp.StatusCode, readErr, body, tc.want)
		}
	}
}
