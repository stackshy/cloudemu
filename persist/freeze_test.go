package persist_test

import (
	"reflect"
	"testing"
	"time"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/persist"
)

// TestFreezeEncodesLater: what is written after a Freeze is not in it, and it
// encodes to the same state each time.
func TestFreezeEncodesLater(t *testing.T) {
	p := cloudemu.NewAWS()
	if err := p.S3.CreateBucket(t.Context(), "before"); err != nil {
		t.Fatal(err)
	}

	services, err := p.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	targets := map[string]persist.Services{"aws": services}

	f, err := persist.Freeze(t.Context(), targets, persist.Options{}, config.RealClock{}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	first, err := f.Capture(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	if err := p.S3.CreateBucket(t.Context(), "after"); err != nil {
		t.Fatal(err)
	}

	second, err := f.Capture(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	if !reflect.DeepEqual(first, second) {
		t.Fatal("a write after the Freeze changed what it encodes to")
	}
}
