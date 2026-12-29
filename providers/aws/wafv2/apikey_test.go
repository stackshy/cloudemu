package wafv2

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
)

func TestCreatedTimeUsesClock(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2023, 3, 4, 5, 6, 7, 0, time.UTC))
	m := New(config.NewOptions(config.WithClock(fc)))

	if _, err := m.CreateAPIKey(context.Background(), "REGIONAL", []string{"example.com"}); err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}

	keys, err := m.ListAPIKeys(context.Background(), "REGIONAL")
	if err != nil || len(keys) != 1 || keys[0].Created != fc.Now().Unix() {
		t.Fatalf("ListAPIKeys = %+v, %v, want one key created at %d", keys, err, fc.Now().Unix())
	}
}
