package gcp_test

import (
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	gcpprovider "github.com/stackshy/cloudemu/v2/providers/gcp"
	kmsdriver "github.com/stackshy/cloudemu/v2/services/kms/driver"
	rmdriver "github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
)

// TestAutokeyKeyProjectPurged: a config whose key project was deleted for good
// reads as KEY_PROJECT_DELETED.
func TestAutokeyKeyProjectPurged(t *testing.T) {
	ctx := t.Context()
	clock := config.NewFakeClock(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	p := gcpprovider.New(config.WithClock(clock))

	if _, err := p.ResourceManager.CreateProject(ctx, &rmdriver.CreateProjectInput{ID: "key-proj"}); err != nil {
		t.Fatal(err)
	}

	if _, err := p.KMS.UpdateAutokeyConfig(ctx,
		&kmsdriver.GCPAutokeyConfig{Parent: "folders/1", KeyProject: "projects/key-proj"}, []string{"keyProject"}); err != nil {
		t.Fatal(err)
	}

	if _, err := p.ResourceManager.DeleteProject(ctx, "key-proj"); err != nil {
		t.Fatal(err)
	}

	clock.Advance(31 * 24 * time.Hour)
	p.ResourceManager.Tick(ctx, clock.Now())

	got, err := p.KMS.GetAutokeyConfig(ctx, "folders/1")
	if err != nil || got.State != "KEY_PROJECT_DELETED" {
		t.Errorf("config = %+v, %v; want KEY_PROJECT_DELETED", got, err)
	}
}
