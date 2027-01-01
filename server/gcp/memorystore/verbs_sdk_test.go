package memorystore_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	gapic "cloud.google.com/go/redis/apiv1"
	"cloud.google.com/go/redis/apiv1/redispb"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
	redis "google.golang.org/api/redis/v1"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// newVerbClient boots the assembled provider so export and import reach Cloud
// Storage, and returns a gapic client plus the backend.
func newVerbClient(t *testing.T) (*gapic.CloudRedisClient, context.Context) {
	t.Helper()

	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	if err := cloud.GCS.CreateBucket(context.Background(), "backups"); err != nil {
		t.Fatalf("CreateBucket: %v", err)
	}

	ts := httptest.NewServer(gcpserver.NewFromProvider(cloud))
	t.Cleanup(ts.Close)

	c, err := gapic.NewCloudRedisRESTClient(context.Background(),
		option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatalf("NewCloudRedisRESTClient: %v", err)
	}

	t.Cleanup(func() { _ = c.Close() })

	return c, context.Background()
}

func TestGapicMemorystoreInstanceVerbs(t *testing.T) {
	c, ctx := newVerbClient(t)
	name := instanceName("verbs")

	create, err := c.CreateInstance(ctx, &redispb.CreateInstanceRequest{
		Parent:     parent(),
		InstanceId: "verbs",
		Instance: &redispb.Instance{
			Tier: redispb.Instance_STANDARD_HA, MemorySizeGb: 5, RedisVersion: "REDIS_6_X", AuthEnabled: true,
		},
	})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}

	inst, err := create.Wait(ctx)
	if err != nil {
		t.Fatalf("create Wait: %v", err)
	}

	meta, err := create.Metadata()
	if err != nil || meta.GetVerb() != "create" || meta.GetTarget() != name {
		t.Fatalf("metadata = %v, %v", meta, err)
	}

	auth, err := c.GetInstanceAuthString(ctx, &redispb.GetInstanceAuthStringRequest{Name: name})
	if err != nil || auth.GetAuthString() == "" {
		t.Fatalf("GetInstanceAuthString = %v, %v", auth, err)
	}

	up, err := c.UpgradeInstance(ctx, &redispb.UpgradeInstanceRequest{Name: name, RedisVersion: "REDIS_7_2"})
	if err != nil {
		t.Fatalf("UpgradeInstance: %v", err)
	}

	if got, werr := up.Wait(ctx); werr != nil || got.GetRedisVersion() != "REDIS_7_2" {
		t.Fatalf("upgrade = %v, %v", got.GetRedisVersion(), werr)
	}

	fo, err := c.FailoverInstance(ctx, &redispb.FailoverInstanceRequest{
		Name: name, DataProtectionMode: redispb.FailoverInstanceRequest_FORCE_DATA_LOSS,
	})
	if err != nil {
		t.Fatalf("FailoverInstance: %v", err)
	}

	if got, werr := fo.Wait(ctx); werr != nil || got.GetCurrentLocationId() == inst.GetCurrentLocationId() {
		t.Fatalf("failover current zone = %q, %v", got.GetCurrentLocationId(), werr)
	}

	exp, err := c.ExportInstance(ctx, &redispb.ExportInstanceRequest{
		Name: name,
		OutputConfig: &redispb.OutputConfig{Destination: &redispb.OutputConfig_GcsDestination{
			GcsDestination: &redispb.GcsDestination{Uri: "gs://backups/dump.rdb"},
		}},
	})
	if err != nil {
		t.Fatalf("ExportInstance: %v", err)
	}

	if _, werr := exp.Wait(ctx); werr != nil {
		t.Fatalf("export Wait: %v", werr)
	}

	imp, err := c.ImportInstance(ctx, &redispb.ImportInstanceRequest{
		Name: name,
		InputConfig: &redispb.InputConfig{Source: &redispb.InputConfig_GcsSource{
			GcsSource: &redispb.GcsSource{Uri: "gs://backups/dump.rdb"},
		}},
	})
	if err != nil {
		t.Fatalf("ImportInstance: %v", err)
	}

	if _, werr := imp.Wait(ctx); werr != nil {
		t.Fatalf("import Wait: %v", werr)
	}

	_, err = c.RescheduleMaintenance(ctx, &redispb.RescheduleMaintenanceRequest{
		Name: name, RescheduleType: redispb.RescheduleMaintenanceRequest_IMMEDIATE,
	})
	assertHTTPCode(t, err, http.StatusBadRequest)

	off, err := c.UpdateInstance(ctx, &redispb.UpdateInstanceRequest{
		Instance:   &redispb.Instance{Name: name},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"auth_enabled"}},
	})
	if err != nil {
		t.Fatalf("UpdateInstance: %v", err)
	}

	if _, werr := off.Wait(ctx); werr != nil {
		t.Fatalf("update Wait: %v", werr)
	}
}

func assertHTTPCode(t *testing.T, err error, code int) {
	t.Helper()

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) || gerr.Code != code {
		t.Fatalf("got %v, want HTTP %d", err, code)
	}
}

func TestSDKMemorystoreRejectsBadRequests(t *testing.T) {
	svc := newRedisService(t)
	ctx := context.Background()
	instances := svc.Projects.Locations.Instances

	for id, body := range map[string]*redis.Instance{
		"bad-tier": {Tier: "BOGUS", MemorySizeGb: 1},
		"no-size":  {Tier: "BASIC"},
		"neg-size": {Tier: "BASIC", MemorySizeGb: -1},
		"bad-ver":  {Tier: "BASIC", MemorySizeGb: 1, RedisVersion: "REDIS_1_0"},
	} {
		_, err := instances.Create(parent(), body).InstanceId(id).Context(ctx).Do()
		assertHTTPCode(t, err, http.StatusBadRequest)

		_, err = instances.Get(instanceName(id)).Context(ctx).Do()
		assertHTTPCode(t, err, http.StatusNotFound)
	}

	if _, err := instances.Create(parent(), &redis.Instance{Tier: "BASIC", MemorySizeGb: 1}).
		InstanceId("ok").Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	_, err := instances.Failover(instanceName("ok"), &redis.FailoverInstanceRequest{}).Context(ctx).Do()
	assertHTTPCode(t, err, http.StatusBadRequest)

	_, err = instances.Patch(instanceName("ok"), &redis.Instance{RedisVersion: "REDIS_7_0"}).
		UpdateMask("redisVersion").Context(ctx).Do()
	assertHTTPCode(t, err, http.StatusBadRequest)

	_, err = instances.GetAuthString(instanceName("missing")).Context(ctx).Do()
	assertHTTPCode(t, err, http.StatusNotFound)

	_, err = instances.Upgrade("projects/demo/locations/europe-west1/instances/ok",
		&redis.UpgradeInstanceRequest{RedisVersion: "REDIS_7_0"}).Context(ctx).Do()
	assertHTTPCode(t, err, http.StatusNotFound)

	got, err := instances.GetAuthString(instanceName("ok")).Context(ctx).Do()
	if err != nil || got.AuthString != "" {
		t.Fatalf("auth string with AUTH off = %q, %v", got.AuthString, err)
	}
}

// TestSDKMemorystoreProtoNameMask patches with the snake_case mask gcloud sends.
func TestSDKMemorystoreProtoNameMask(t *testing.T) {
	svc := newRedisService(t)
	ctx := context.Background()
	instances := svc.Projects.Locations.Instances

	if _, err := instances.Create(parent(), &redis.Instance{Tier: "BASIC", MemorySizeGb: 1}).
		InstanceId("mask").Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	if _, err := instances.Patch(instanceName("mask"), &redis.Instance{
		MemorySizeGb: 3, AuthEnabled: true, DisplayName: "hi", RedisConfigs: map[string]string{"maxmemory-policy": "noeviction"},
	}).UpdateMask("memory_size_gb,auth_enabled,display_name,redis_config").Context(ctx).Do(); err != nil {
		t.Fatalf("Patch: %v", err)
	}

	got, err := instances.Get(instanceName("mask")).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.MemorySizeGb != 3 || !got.AuthEnabled || got.DisplayName != "hi" || got.RedisConfigs["maxmemory-policy"] != "noeviction" {
		t.Fatalf("after patch: %+v", got)
	}

	_, err = instances.Patch(instanceName("mask"), &redis.Instance{RedisVersion: "REDIS_7_0"}).
		UpdateMask("redis_version").Context(ctx).Do()
	assertHTTPCode(t, err, http.StatusBadRequest)
}

func TestSDKMemorystoreMaintenancePolicy(t *testing.T) {
	svc := newRedisService(t)
	ctx := context.Background()
	instances := svc.Projects.Locations.Instances

	policy := func(day string, hours int64) *redis.MaintenancePolicy {
		return &redis.MaintenancePolicy{
			Description: "weekly",
			WeeklyMaintenanceWindow: []*redis.WeeklyMaintenanceWindow{
				{Day: day, StartTime: &redis.TimeOfDay{Hours: hours}},
			},
		}
	}

	if _, err := instances.Create(parent(), &redis.Instance{
		Tier: "BASIC", MemorySizeGb: 1, MaintenancePolicy: policy("TUESDAY", 0),
	}).InstanceId("mw").Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	want := func(day string, hours int64) {
		t.Helper()

		got, err := instances.Get(instanceName("mw")).Context(ctx).Do()
		if err != nil || got.MaintenancePolicy == nil {
			t.Fatalf("Get = %v, %v", got, err)
		}

		w := got.MaintenancePolicy.WeeklyMaintenanceWindow[0]
		if w.Day != day || w.StartTime.Hours != hours || w.Duration != "3600s" || got.MaintenancePolicy.CreateTime == "" {
			t.Fatalf("window = %+v", w)
		}
	}

	want("TUESDAY", 0)

	if _, err := instances.Patch(instanceName("mw"), &redis.Instance{MaintenancePolicy: policy("FRIDAY", 5)}).
		UpdateMask("maintenancePolicy").Context(ctx).Do(); err != nil {
		t.Fatalf("Patch: %v", err)
	}

	want("FRIDAY", 5)

	if _, err := instances.Patch(instanceName("mw"), &redis.Instance{}).
		UpdateMask("maintenance_policy").Context(ctx).Do(); err != nil {
		t.Fatalf("Patch remove: %v", err)
	}

	got, err := instances.Get(instanceName("mw")).Context(ctx).Do()
	if err != nil || got.MaintenancePolicy != nil {
		t.Fatalf("after remove: %+v, %v", got.MaintenancePolicy, err)
	}

	_, err = instances.Patch(instanceName("mw"), &redis.Instance{MaintenancePolicy: policy("SOMEDAY", 1)}).
		UpdateMask("maintenancePolicy").Context(ctx).Do()
	assertHTTPCode(t, err, http.StatusBadRequest)
}
