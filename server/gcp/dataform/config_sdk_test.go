package dataform_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"google.golang.org/api/dataform/v1beta1"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	gcpprovider "github.com/stackshy/cloudemu/v2/providers/gcp"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

func configService(t *testing.T, cloud *gcpprovider.Provider) *dataform.Service {
	t.Helper()

	ts := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	svc, err := dataform.NewService(context.Background(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	return svc
}

// TestSDKConfig reads and writes a location's Dataform config, which also
// survives a snapshot.
func TestSDKConfig(t *testing.T) {
	ctx := context.Background()
	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	svc := configService(t, cloud)

	const (
		name = "projects/demo/locations/us-central1/config"
		key  = "projects/demo/locations/us-central1/keyRings/r/cryptoKeys/k"
	)

	got, err := svc.Projects.Locations.GetConfig(name).Do()
	if err != nil || got.Name != name || got.DefaultKmsKeyName != "" {
		t.Fatalf("unset config = %+v, %v", got, err)
	}

	if _, err := svc.Projects.Locations.UpdateConfig(name, &dataform.Config{DefaultKmsKeyName: key}).Do(); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.Projects.Locations.UpdateConfig(name, &dataform.Config{}).UpdateMask("nope").Do(); err == nil {
		t.Error("unknown update mask: no error")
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

	restored, err := configService(t, fresh).Projects.Locations.GetConfig(name).Do()
	if err != nil || restored.DefaultKmsKeyName != key {
		t.Errorf("config after restore = %+v, %v; want key %s", restored, err, key)
	}

	if _, err := svc.Projects.Locations.GetConfig("projects/ghost/locations/us-central1/config").Do(); err == nil {
		t.Error("config of a missing project: no error")
	}
}
