package glue_test

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle/lifecycletest"
	glueprovider "github.com/stackshy/cloudemu/v2/providers/aws/glue"
	"github.com/stackshy/cloudemu/v2/services/glue/driver"
)

type reentrantBus struct {
	lifecycletest.Reentrant
	details []any
}

func (b *reentrantBus) PublishServiceEvent(ctx context.Context, _, _ string, detail any, _ []string) {
	b.details = append(b.details, detail)
	b.Called(ctx)
}

func TestUnlockEffects(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	m := glueprovider.New(config.NewOptions(config.WithClock(clock)))
	bus := &reentrantBus{}
	bus.Back = func(ctx context.Context) { _ = m.StopCrawler(ctx, "none") }
	m.SetEventPublisher(bus)

	if err := m.CreateCrawler(context.Background(), driver.Crawler{Name: "c", Role: "r", DatabaseName: "db", Targets: s3Target()}); err != nil {
		t.Fatal(err)
	}

	lifecycletest.Deferred(t, &bus.Reentrant, func(ctx context.Context) error { return m.StartCrawler(ctx, "c") })
	clock.Advance(time.Hour)
	lifecycletest.Deferred(t, &bus.Reentrant, func(ctx context.Context) error { return m.StartCrawler(ctx, "c") })

	if len(bus.details) != 3 {
		t.Fatalf("events = %v, want Started, Succeeded, Started", bus.details)
	}
}
