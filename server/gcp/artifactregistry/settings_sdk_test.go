package artifactregistry_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"google.golang.org/api/artifactregistry/v1"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	gcpprovider "github.com/stackshy/cloudemu/v2/providers/gcp"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

func settingsService(t *testing.T, cloud *gcpprovider.Provider) *artifactregistry.Service {
	t.Helper()

	ts := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	svc, err := artifactregistry.NewService(context.Background(),
		option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	return svc
}

// TestSDKLocationSettings sets the VPC SC and platform logs settings, which
// also survive a snapshot.
func TestSDKLocationSettings(t *testing.T) {
	ctx := context.Background()
	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	svc := settingsService(t, cloud)
	locations := svc.Projects.Locations

	const (
		vpcsc = "projects/demo/locations/us-central1/vpcscConfig"
		logs  = "projects/demo/locations/us-central1/projectConfig"
	)

	got, err := locations.GetVpcscConfig(vpcsc).Do()
	if err != nil || got.Name != vpcsc || got.VpcscPolicy != "" {
		t.Fatalf("unset vpcsc config = %+v, %v", got, err)
	}

	if _, err := locations.UpdateVpcscConfig(vpcsc, &artifactregistry.VPCSCConfig{VpcscPolicy: "ALLOW"}).Do(); err != nil {
		t.Fatal(err)
	}

	if _, err := locations.UpdateVpcscConfig(vpcsc, &artifactregistry.VPCSCConfig{VpcscPolicy: "MAYBE"}).Do(); err == nil {
		t.Error("unknown policy: no error")
	}

	_, err = locations.UpdateProjectConfig(logs, &artifactregistry.ProjectConfig{
		PlatformLogsConfig: &artifactregistry.PlatformLogsConfig{LoggingState: "ENABLED", SeverityLevel: "INFO"},
	}).UpdateMask("platformLogsConfig").Do()
	if err != nil {
		t.Fatal(err)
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

	restored := settingsService(t, fresh).Projects.Locations

	policy, err := restored.GetVpcscConfig(vpcsc).Do()
	if err != nil || policy.VpcscPolicy != "ALLOW" {
		t.Errorf("vpcsc config after restore = %+v, %v", policy, err)
	}

	pc, err := restored.GetProjectConfig(logs).Do()
	if err != nil || pc.PlatformLogsConfig == nil || pc.PlatformLogsConfig.SeverityLevel != "INFO" {
		t.Errorf("project config after restore = %+v, %v", pc, err)
	}

	if _, err := locations.GetVpcscConfig("projects/ghost/locations/us-central1/vpcscConfig").Do(); err == nil {
		t.Error("config of a missing project: no error")
	}
}
