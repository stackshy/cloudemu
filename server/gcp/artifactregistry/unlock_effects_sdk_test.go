package artifactregistry_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	ar "google.golang.org/api/artifactregistry/v1"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	"github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

// TestUnlockEffectsSDK checks that the metrics of a call are there when the
// reply is.
func TestUnlockEffectsSDK(t *testing.T) {
	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{ArtifactRegistry: cloud.ArtifactRegistry, Operations: cloud.Operations}))
	t.Cleanup(ts.Close)

	ctx := context.Background()
	svc, err := ar.NewService(ctx, option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	require.NoError(t, err)

	const parent = "projects/demo/locations/us-central1"

	// No wire path uploads an image, so the push goes through the library.
	_, err = cloud.ArtifactRegistry.CreateRepository(ctx, driver.RepositoryConfig{Name: "app"})
	require.NoError(t, err)

	_, err = cloud.ArtifactRegistry.PutImage(ctx, &driver.ImageManifest{Repository: "app", Tag: "v1", SizeBytes: 1})
	require.NoError(t, err)

	_, err = svc.Projects.Locations.Repositories.List(parent).Context(ctx).Do()
	require.NoError(t, err)

	metrics, err := cloud.CloudMonitoring.ListMetrics(ctx, "artifactregistry.googleapis.com")
	require.NoError(t, err)
	require.Contains(t, metrics, "push_request_count")
}
