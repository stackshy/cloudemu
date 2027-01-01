package kms_test

import (
	"testing"
	"time"

	"google.golang.org/api/cloudkms/v1"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
)

// TestSDKAutokeyWithoutItsKeyProject turns Autokey off after its key project is
// gone, and resets the mode with the unspecified value.
func TestSDKAutokeyWithoutItsKeyProject(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC))
	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo", "keys"), config.WithClock(clock))
	svc, _ := autokeyService(t, cloud)

	const folder = "folders/9/autokeyConfig"

	if _, err := svc.Folders.UpdateAutokeyConfig(folder, &cloudkms.AutokeyConfig{KeyProject: "projects/keys"}).
		UpdateMask("keyProject").Do(); err != nil {
		t.Fatal(err)
	}

	if _, err := cloud.ResourceManager.DeleteProject(t.Context(), "keys"); err != nil {
		t.Fatal(err)
	}

	clock.Advance(31 * 24 * time.Hour)

	// In this order the second update resets the mode that the first one set.
	for _, mode := range []struct{ sent, want string }{
		{"DISABLED", "DISABLED"}, {"KEY_PROJECT_RESOLUTION_MODE_UNSPECIFIED", ""},
	} {
		sent, want := mode.sent, mode.want

		set, err := svc.Folders.UpdateAutokeyConfig(folder, &cloudkms.AutokeyConfig{KeyProjectResolutionMode: sent}).
			UpdateMask("keyProjectResolutionMode").Do()
		if err != nil || set.KeyProjectResolutionMode != want || set.State != "KEY_PROJECT_DELETED" {
			t.Errorf("update to %s = %+v, %v; want mode %q and KEY_PROJECT_DELETED", sent, set, err, want)
		}

		got, err := svc.Folders.GetAutokeyConfig(folder).Do()
		if err != nil || got.KeyProjectResolutionMode != want || got.State != "KEY_PROJECT_DELETED" {
			t.Errorf("read after %s = %+v, %v; want mode %q and KEY_PROJECT_DELETED", sent, got, err, want)
		}
	}
}
