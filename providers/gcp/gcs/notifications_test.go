package gcs

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// TestNotificationConfigDefaults: a config needs a topic, and its payload format
// is the JSON object resource unless the caller names another.
func TestNotificationConfigDefaults(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	if err := m.CreateBucket(ctx, "notif"); err != nil {
		t.Fatal(err)
	}

	if _, err := m.CreateNotificationConfig(ctx, "notif", &driver.GCSNotificationConfig{}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("config without a topic: err = %v, want InvalidArgument", err)
	}

	for given, want := range map[string]string{"": driver.GCSPayloadFormatJSON, "NONE": "NONE"} {
		cfg, err := m.CreateNotificationConfig(ctx, "notif", &driver.GCSNotificationConfig{Topic: "projects/p/topics/t", PayloadFormat: given})
		if err != nil {
			t.Fatal(err)
		}

		if cfg.PayloadFormat != want {
			t.Errorf("payload format %q stored as %q, want %q", given, cfg.PayloadFormat, want)
		}
	}
}
