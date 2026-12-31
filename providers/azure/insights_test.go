package azure_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/azure"
	insightsdriver "github.com/stackshy/cloudemu/v2/services/insights/driver"
	componentsdriver "github.com/stackshy/cloudemu/v2/services/insightscomponents/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

var errInjected = cerrors.New(cerrors.Unavailable, "injected")

// callLog records every driver call and, once failing is set, fails it.
type callLog struct {
	mu      sync.Mutex
	calls   []string
	failing bool
}

func (*callLog) Stage() config.Stage { return config.StageObserve }

func (l *callLog) Intercept(ctx context.Context, c *config.Call, next func(context.Context) error) error {
	l.mu.Lock()
	l.calls = append(l.calls, c.Service+"."+c.Operation)
	failing := l.failing
	l.mu.Unlock()

	if failing {
		return errInjected
	}

	return next(ctx)
}

type loggedOp struct {
	name string
	call func(ctx context.Context) error
}

// checkIntercepted runs ops twice: a recorder sees each one as exactly one call,
// and an injected error comes back from each one.
func checkIntercepted(t *testing.T, log *callLog, ops []loggedOp) {
	t.Helper()

	log.calls = nil

	want := make([]string, 0, len(ops))

	for _, op := range ops {
		want = append(want, op.name)

		if err := op.call(t.Context()); err != nil {
			t.Fatalf("%s: %v", op.name, err)
		}
	}

	if !slices.Equal(log.calls, want) {
		t.Fatalf("recorded %v, want %v", log.calls, want)
	}

	log.failing = true

	for _, op := range ops {
		if err := op.call(t.Context()); !errors.Is(err, errInjected) {
			t.Errorf("%s under an injected error = %v", op.name, err)
		}
	}
}

// TestInsightsReadsAndWritesAreIntercepted: a recorder and an injected error see
// a write and a read of the Azure Monitor resources, the Application Insights
// components and the activity log.
func TestInsightsReadsAndWritesAreIntercepted(t *testing.T) {
	log := &callLog{}
	p := azure.New(config.WithInterceptors(log))
	group := insightsdriver.ResourceRef{Subscription: "s", ResourceGroup: "rg", Type: insightsdriver.TypeActionGroups, Name: "ag"}
	component := componentsdriver.ComponentRef{Subscription: "s", ResourceGroup: "rg", Name: "ai"}

	checkIntercepted(t, log, []loggedOp{
		{"insights.CreateOrUpdateResource", func(ctx context.Context) error {
			_, _, err := p.Insights.CreateOrUpdateResource(ctx, &insightsdriver.Resource{
				Subscription: group.Subscription, ResourceGroup: group.ResourceGroup, Type: group.Type, Name: group.Name,
				Properties: map[string]any{"groupShortName": "ag"},
			}, "2023-01-01")

			return err
		}},
		{"insights.GetResource", func(ctx context.Context) error {
			_, err := p.Insights.GetResource(ctx, group)

			return err
		}},
		{"insightscomponents.CreateOrUpdateComponent", func(ctx context.Context) error {
			_, err := p.AppInsights.CreateOrUpdateComponent(ctx, component, &componentsdriver.ComponentInput{Location: "eastus"})

			return err
		}},
		{"insightscomponents.GetComponent", func(ctx context.Context) error {
			_, err := p.AppInsights.GetComponent(ctx, component)

			return err
		}},
		{"monitoring.ListActivityLogEvents", func(ctx context.Context) error {
			_, err := p.Monitor.ListActivityLogEvents(ctx, mondriver.ActivityLogQuery{})

			return err
		}},
	})
}
