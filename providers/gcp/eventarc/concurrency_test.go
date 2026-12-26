package eventarc

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

// TestConcurrentPublish publishes to one bus from several goroutines while
// others read its history and edit its rules. A stored value is never written in place, so the
// race detector must stay quiet and no write may be lost.
func TestConcurrentPublish(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	if _, err := m.CreateEventBus(ctx, driver.EventBusConfig{Name: "race"}); err != nil {
		t.Fatalf("create bus: %v", err)
	}

	const workers, iterations = 4, 25

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for range iterations {
				if _, err := m.PutEvents(ctx, []driver.Event{{EventBus: "race", Source: "app", DetailType: "t", Detail: "{}"}}); err != nil {
					t.Errorf("write: %v", err)
					return
				}

				rule := driver.RuleConfig{Name: fmt.Sprintf("r%d", w), EventBus: "race", EventPattern: `{"source":["app"]}`}
				if _, err := m.PutRule(ctx, &rule); err != nil {
					t.Errorf("write: %v", err)
					return
				}
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				_, _ = m.GetEventHistory(ctx, "race", 0)
				_, _ = m.ListRules(ctx, "race")
				_, _ = m.GetEventBus(ctx, "race")
			}
		}()
	}

	wg.Wait()

	events, err := m.GetEventHistory(ctx, "race", 0)
	if err != nil {
		t.Fatalf("history: %v", err)
	}

	if got := len(events); got != workers*iterations {
		t.Fatalf("events = %d, want %d", got, workers*iterations)
	}
}

// TestConcurrentCreateEventarcTrigger: of concurrent creates of one name,
// each with its own bus create before it, one succeeds and creates the only
// transport; the others get AlreadyExists.
func TestConcurrentCreateEventarcTrigger(t *testing.T) {
	ctx := context.Background()

	const callers = 8

	for round := range 50 {
		var (
			m, _          = newTestMock()
			wg            sync.WaitGroup
			ok, transport atomic.Int64
			start         = make(chan struct{})
		)

		for i := range callers {
			wg.Add(1)

			go func() {
				defer wg.Done()

				<-start

				if _, err := m.CreateEventBus(ctx, driver.EventBusConfig{Name: "b"}); err != nil && !cerrors.IsAlreadyExists(err) {
					t.Errorf("CreateEventBus: %v", err)
				}

				_, err := m.CreateEventarcTrigger(ctx, &driver.EventarcTriggerConfig{
					Rule:      driver.RuleConfig{Name: "t", EventBus: "b", Description: fmt.Sprint(i)},
					Targets:   []driver.Target{{ID: "dst"}},
					Transport: func(context.Context) error { transport.Add(1); return nil },
				})

				switch {
				case err == nil:
					ok.Add(1)
				case !cerrors.IsAlreadyExists(err):
					t.Errorf("CreateEventarcTrigger: %v, want AlreadyExists", err)
				}
			}()
		}

		close(start)
		wg.Wait()

		if ok.Load() != 1 || transport.Load() != 1 {
			t.Fatalf("round %d: %d creates and %d transports, want 1 and 1", round, ok.Load(), transport.Load())
		}

		if targets, err := m.ListTargets(ctx, "b", "t"); err != nil || len(targets) != 1 {
			t.Fatalf("round %d: targets = %v, %v; want one", round, targets, err)
		}
	}
}

// TestCreateEventarcTriggerTransport: the transport is created after the call
// returned, while the name is already taken, and its failure frees the name.
func TestCreateEventarcTriggerTransport(t *testing.T) {
	m, _ := newTestMock()

	if _, err := m.CreateEventBus(context.Background(), driver.EventBusConfig{Name: "b"}); err != nil {
		t.Fatal(err)
	}

	ran := false
	cfg := driver.EventarcTriggerConfig{Rule: driver.RuleConfig{Name: "t", EventBus: "b"}}
	cfg.Transport = func(ctx context.Context) error {
		ran = true

		if _, err := m.CreateEventarcTrigger(ctx, &driver.EventarcTriggerConfig{Rule: cfg.Rule}); !cerrors.IsAlreadyExists(err) {
			t.Errorf("create of the same name during the transport: %v, want AlreadyExists", err)
		}

		return errors.New("no topic")
	}

	ctx, done := lifecycle.Boundary(context.Background())

	rule, err := m.CreateEventarcTrigger(ctx, &cfg)
	if err != nil || rule.State != defaultTriggerState || ran {
		t.Fatalf("CreateEventarcTrigger = %+v, %v; transport ran inside it: %v", rule, err, ran)
	}

	done()

	if _, err := m.GetRule(ctx, "b", "t"); !ran || !cerrors.IsNotFound(err) {
		t.Fatalf("after a failed transport (ran: %v) GetRule = %v, want NotFound", ran, err)
	}

	cfg.Transport = nil

	if _, err := m.CreateEventarcTrigger(ctx, &cfg); err != nil {
		t.Fatalf("create after the failed one: %v", err)
	}
}

func TestCreateEventarcTriggerInvalid(t *testing.T) {
	m, _ := newTestMock()
	ctx := context.Background()

	if _, err := m.CreateEventarcTrigger(ctx, &driver.EventarcTriggerConfig{}); !cerrors.IsInvalidArgument(err) {
		t.Errorf("no name: %v, want InvalidArgument", err)
	}

	cfg := driver.EventarcTriggerConfig{Rule: driver.RuleConfig{Name: "t", EventBus: "gone"}}
	if _, err := m.CreateEventarcTrigger(ctx, &cfg); !cerrors.IsNotFound(err) {
		t.Errorf("no bus: %v, want NotFound", err)
	}
}
