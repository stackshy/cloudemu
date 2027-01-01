package vertexai_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/api/aiplatform/v1"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	gcpprovider "github.com/stackshy/cloudemu/v2/providers/gcp"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

func settingsService(t *testing.T, cloud *gcpprovider.Provider) *aiplatform.Service {
	t.Helper()

	ts := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	svc, err := aiplatform.NewService(context.Background(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	return svc
}

// checkPoll polls a settings operation and checks the message it answers.
func checkPoll(t *testing.T, svc *aiplatform.Service, name, message, value string) {
	t.Helper()

	op, err := svc.Projects.Locations.Operations.Get(name).Do()
	if err != nil || !op.Done || op.Error != nil {
		t.Errorf("poll %s = %+v, %v", name, op, err)
		return
	}

	got := strings.NewReplacer(" ", "", "\n", "").Replace(string(op.Response))
	if !strings.Contains(got, "v1."+message+`"`) || !strings.Contains(got, value) {
		t.Errorf("poll %s = %s, want a %s with %s", name, got, message, value)
	}
}

// TestSDKSettings writes the cache and RAG Engine settings, polls their
// operations and reads them back after a snapshot.
func TestSDKSettings(t *testing.T) {
	ctx := context.Background()
	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	svc := settingsService(t, cloud)

	const (
		cache = "projects/demo/cacheConfig"
		rag   = "projects/demo/locations/us-central1/ragEngineConfig"
	)

	got, err := svc.Projects.GetCacheConfig(cache).Do()
	if err != nil || got.Name != cache || got.DisableCache {
		t.Fatalf("unset cache config = %+v, %v", got, err)
	}

	op, err := svc.Projects.UpdateCacheConfig(cache, &aiplatform.GoogleCloudAiplatformV1CacheConfig{DisableCache: true}).Do()
	if err != nil || !op.Done {
		t.Fatalf("update cache config = %+v, %v", op, err)
	}

	checkPoll(t, svc, op.Name, "CacheConfig", `"disableCache":true`)

	tier, err := svc.Projects.Locations.GetRagEngineConfig(rag).Do()
	if err != nil || tier.RagManagedDbConfig == nil || tier.RagManagedDbConfig.Basic == nil {
		t.Fatalf("unset rag config = %+v, %v", tier, err)
	}

	scaled := &aiplatform.GoogleCloudAiplatformV1RagEngineConfig{
		RagManagedDbConfig: &aiplatform.GoogleCloudAiplatformV1RagManagedDbConfig{
			Scaled: &aiplatform.GoogleCloudAiplatformV1RagManagedDbConfigScaled{},
		},
	}
	if op, err = svc.Projects.Locations.UpdateRagEngineConfig(rag, scaled).Do(); err != nil {
		t.Fatal(err)
	}

	checkPoll(t, svc, op.Name, "RagEngineConfig", `"scaled":{}`)

	if _, err := svc.Projects.Locations.UpdateRagEngineConfig(rag,
		&aiplatform.GoogleCloudAiplatformV1RagEngineConfig{}).Do(); err == nil {
		t.Error("rag config without a tier: no error")
	}

	services, err := cloud.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	saved, err := persisttest.Save(ctx, services, persist.Options{})
	if err != nil {
		t.Fatal(err)
	}

	fresh := cloudemu.NewGCP(config.WithGCPProjects("demo"))

	freshServices, err := fresh.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	if err := persisttest.Load(ctx, freshServices, saved); err != nil {
		t.Fatal(err)
	}

	restored := settingsService(t, fresh)

	c, err := restored.Projects.GetCacheConfig(cache).Do()
	if err != nil || !c.DisableCache {
		t.Errorf("cache config after restore = %+v, %v", c, err)
	}

	r, err := restored.Projects.Locations.GetRagEngineConfig(rag).Do()
	if err != nil || r.RagManagedDbConfig == nil || r.RagManagedDbConfig.Scaled == nil {
		t.Errorf("rag config after restore = %+v, %v", r, err)
	}

	if _, err := svc.Projects.GetCacheConfig("projects/ghost/cacheConfig").Do(); err == nil {
		t.Error("config of a missing project: no error")
	}
}
