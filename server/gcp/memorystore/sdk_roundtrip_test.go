package memorystore_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
	redis "google.golang.org/api/redis/v1"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

const (
	testProject  = "demo"
	otherProject = "other"
	testLocation = "us-central1"
)

func newRedisService(t *testing.T) *redis.Service {
	t.Helper()

	cloud := cloudemu.NewGCP(config.WithGCPProjects(testProject, otherProject))
	srv := gcpserver.New(gcpserver.Drivers{
		Memorystore: cloud.Memorystore,
		Operations:  cloud.Operations,
		// Firestore also wired so we exercise dispatch precedence: Memorystore's
		// instances/operations guard must win over Firestore's /v1/projects/
		// prefix match.
		Firestore: cloud.Firestore,
	})

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	svc, err := redis.NewService(context.Background(),
		option.WithEndpoint(ts.URL),
		option.WithoutAuthentication(),
	)
	if err != nil {
		t.Fatalf("redis.NewService: %v", err)
	}

	return svc
}

func parent() string {
	return "projects/" + testProject + "/locations/" + testLocation
}

func instanceName(id string) string {
	return parent() + "/instances/" + id
}

// TestSDKMemorystoreConfigRoundTrip guards the #321 fixes: memorySizeGb,
// redisVersion and displayName round-trip (not hardcoded), and Update (PATCH)
// applies a new size.
func TestSDKMemorystoreConfigRoundTrip(t *testing.T) {
	svc := newRedisService(t)
	ctx := context.Background()

	if _, err := svc.Projects.Locations.Instances.Create(parent(), &redis.Instance{
		Tier:         "STANDARD_HA",
		MemorySizeGb: 5,
		RedisVersion: "REDIS_7_0",
		DisplayName:  "prod cache",
	}).InstanceId("big").Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	got, err := svc.Projects.Locations.Instances.Get(instanceName("big")).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.MemorySizeGb != 5 || got.RedisVersion != "REDIS_7_0" || got.DisplayName != "prod cache" {
		t.Fatalf("config did not round-trip: size=%d version=%q display=%q",
			got.MemorySizeGb, got.RedisVersion, got.DisplayName)
	}

	// Update the size via PATCH.
	if _, err := svc.Projects.Locations.Instances.Patch(instanceName("big"), &redis.Instance{
		MemorySizeGb: 8,
	}).UpdateMask("memorySizeGb").Context(ctx).Do(); err != nil {
		t.Fatalf("Patch (the #321 Update fix): %v", err)
	}

	after, err := svc.Projects.Locations.Instances.Get(instanceName("big")).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get after patch: %v", err)
	}

	if after.MemorySizeGb != 8 {
		t.Errorf("after patch memorySizeGb=%d want 8", after.MemorySizeGb)
	}
}

func TestSDKMemorystoreLifecycle(t *testing.T) {
	svc := newRedisService(t)
	ctx := context.Background()

	op, err := svc.Projects.Locations.Instances.Create(parent(), &redis.Instance{
		Tier:         "BASIC",
		MemorySizeGb: 1,
		Labels:       map[string]string{"env": "test"},
	}).InstanceId("cache1").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Instances.Create: %v", err)
	}

	if !op.Done {
		t.Fatalf("Create operation not done: %+v", op)
	}

	got, err := svc.Projects.Locations.Instances.Get(instanceName("cache1")).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Instances.Get: %v", err)
	}

	if got.Name != instanceName("cache1") {
		t.Fatalf("Get name = %q, want %q", got.Name, instanceName("cache1"))
	}

	if got.State != "READY" {
		t.Fatalf("Get state = %q, want READY", got.State)
	}

	if got.Host == "" || got.Port == 0 {
		t.Fatalf("expected host/port to be set, got host=%q port=%d", got.Host, got.Port)
	}

	if got.Labels["env"] != "test" {
		t.Fatalf("labels = %v, want env=test", got.Labels)
	}

	list, err := svc.Projects.Locations.Instances.List(parent()).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Instances.List: %v", err)
	}

	if len(list.Instances) != 1 || list.Instances[0].Name != instanceName("cache1") {
		t.Fatalf("List = %+v, want one instance %q", list.Instances, instanceName("cache1"))
	}

	delOp, err := svc.Projects.Locations.Instances.Delete(instanceName("cache1")).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Instances.Delete: %v", err)
	}

	if !delOp.Done {
		t.Fatalf("Delete operation not done: %+v", delOp)
	}

	_, err = svc.Projects.Locations.Instances.Get(instanceName("cache1")).Context(ctx).Do()

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) || gerr.Code != 404 {
		t.Fatalf("Get after delete: got %v, want 404", err)
	}
}

func TestSDKMemorystoreNotFound(t *testing.T) {
	svc := newRedisService(t)

	_, err := svc.Projects.Locations.Instances.Get(instanceName("missing")).
		Context(context.Background()).Do()

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) || gerr.Code != 404 {
		t.Fatalf("Get(missing): got %v, want 404", err)
	}
}

// TestSDKMemorystoreRequestRules checks, through Google's client, what create,
// patch, list and failover refuse and what they keep.
func TestSDKMemorystoreRequestRules(t *testing.T) {
	svc := newRedisService(t)
	ctx := context.Background()
	instances := svc.Projects.Locations.Instances

	create := func(id string, in *redis.Instance) error {
		_, err := instances.Create(parent(), in).InstanceId(id).Context(ctx).Do()
		return err
	}
	basic := func() *redis.Instance { return &redis.Instance{Tier: "BASIC", MemorySizeGb: 1} }

	assertHTTPCode(t, create("Bad_ID", basic()), http.StatusBadRequest)

	for _, change := range []func(*redis.Instance){
		func(in *redis.Instance) { in.ConnectMode = "VPN" },
		func(in *redis.Instance) { in.TransitEncryptionMode = "TLS" },
		func(in *redis.Instance) { in.LocationId = "europe-west1-b" },
		func(in *redis.Instance) { in.AlternativeLocationId = "us-central1-b" },
		func(in *redis.Instance) { in.Labels = map[string]string{"Env": "x"} },
		func(in *redis.Instance) { in.CustomerManagedKey = "my-key" },
	} {
		in := basic()
		change(in)
		assertHTTPCode(t, create("refused", in), http.StatusBadRequest)
	}

	const key = "projects/demo/locations/us-central1/keyRings/r/cryptoKeys/k"

	in := basic()
	in.CustomerManagedKey, in.DisplayName = key, "one"

	if err := create("kept", in); err != nil {
		t.Fatalf("Create: %v", err)
	}

	name := parent() + "/instances/kept"

	_, err := instances.Patch(name, &redis.Instance{MemorySizeGb: 2}).Context(ctx).Do()
	assertHTTPCode(t, err, http.StatusBadRequest)

	_, err = instances.Patch(name, &redis.Instance{Labels: map[string]string{"a": "B"}}).
		UpdateMask("labels").Context(ctx).Do()
	assertHTTPCode(t, err, http.StatusBadRequest)

	if _, err = instances.Patch(name, &redis.Instance{}).UpdateMask("displayName").Context(ctx).Do(); err != nil {
		t.Fatalf("clear displayName: %v", err)
	}

	got, err := instances.Get(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.DisplayName != "" || got.CustomerManagedKey != key || got.MemorySizeGb != 1 {
		t.Errorf("got displayName %q, key %q, memory %d", got.DisplayName, got.CustomerManagedKey, got.MemorySizeGb)
	}

	_, err = instances.List(parent()).PageSize(-1).Context(ctx).Do()
	assertHTTPCode(t, err, http.StatusBadRequest)
}

// TestRawMemorystoreBodiesAndParameters checks requests Google's client cannot
// send: unknown and proto-named fields, a non-numeric pageSize and a custom
// method without a body.
func TestRawMemorystoreBodiesAndParameters(t *testing.T) {
	svc := newRedisService(t)
	instances := strings.TrimSuffix(svc.BasePath, "/") + "/v1/" + parent() + "/instances"

	send := func(method, url, body string, want int, says string) {
		t.Helper()

		req, err := http.NewRequestWithContext(t.Context(), method, url, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()

		got, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}

		if resp.StatusCode != want || !strings.Contains(string(got), says) {
			t.Errorf("%s %s: got %d %s, want %d with %q", method, url, resp.StatusCode, got, want, says)
		}
	}

	send(http.MethodPost, instances+"?instanceId=a", `{"tier":"BASIC","memorySizeGb":1,"bogus":1}`,
		http.StatusBadRequest, "Cannot find field")
	send(http.MethodPost, instances+"?instanceId=a",
		`{"tier":"BASIC","persistence_config":{"persistence_mode":"RDB","bogus":1}}`,
		http.StatusBadRequest, "Cannot find field")
	send(http.MethodPost, instances+"?instanceId=ha",
		`{"tier":"STANDARD_HA","memory_size_gb":5,"labels":{"a_b":"c_d"}}`, http.StatusOK, `"memorySizeGb":5`)
	send(http.MethodPost, instances+"?instanceId=dup",
		`{"tier":"BASIC","memorySizeGb":1,"displayName":"old","display_name":"new"}`,
		http.StatusBadRequest, "INVALID_ARGUMENT")
	send(http.MethodPatch, instances+"/ha?updateMask=displayName",
		`{"display_name":"new","displayName":"old"}`, http.StatusBadRequest, "INVALID_ARGUMENT")
	send(http.MethodPatch, instances+"/ha?updateMask=displayName",
		`{"displayName":"x","persistence_config":{"persistenceMode":"RDB","persistence_mode":"RDB"}}`,
		http.StatusBadRequest, "INVALID_ARGUMENT")
	send(http.MethodPost, instances+"?instanceId=no-tier", `{"memorySizeGb":1}`, http.StatusBadRequest, "INVALID_ARGUMENT")
	send(http.MethodGet, instances+"/ha", "", http.StatusOK, `"a_b":"c_d"`)
	send(http.MethodGet, instances+"?pageSize=abc", "", http.StatusBadRequest, "invalid pageSize")
	send(http.MethodPost, instances+"/ha:failover", "", http.StatusOK, `"done":true`)
}
