package athena

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle/lifecycletest"
	"github.com/stackshy/cloudemu/v2/services/athena/driver"
	gluedriver "github.com/stackshy/cloudemu/v2/services/glue/driver"
)

type reentrantGlue struct {
	Catalog
	lifecycletest.Reentrant
}

func (g *reentrantGlue) CreateDatabase(ctx context.Context, catalogID string, db gluedriver.Database) error {
	g.Called(ctx)

	return g.Catalog.CreateDatabase(ctx, catalogID, db)
}

func TestUnlockEffects(t *testing.T) {
	m, clock := newSettleMock(t)
	g := &reentrantGlue{Catalog: m.catalog}
	m.SetCatalog(g)

	id, err := m.StartQueryExecution(context.Background(), driver.StartQueryExecutionInput{
		QueryString:         "CREATE DATABASE db1",
		ResultConfiguration: &driver.ResultConfiguration{OutputLocation: "s3://out/"},
	})
	requireNoError(t, err, "StartQueryExecution")
	clock.Advance(time.Hour)

	// The statement is running: a reader sees RUNNING, a stop comes too late and
	// neither runs it again.
	g.Back = func(ctx context.Context) {
		qe, err := m.GetQueryExecution(ctx, id)
		if err != nil || qe.Status.State != driver.QueryStateRunning {
			t.Errorf("while the statement runs: %v, %v", qe, err)
		}

		if err := m.StopQueryExecution(ctx, id); err != nil {
			t.Error(err)
		}
	}

	lifecycletest.Returns(t, &g.Reentrant, func(ctx context.Context) error {
		qe, err := m.GetQueryExecution(ctx, id)
		if err == nil && qe.Status.State != driver.QueryStateSucceeded {
			t.Errorf("state = %s, want SUCCEEDED", qe.Status.State)
		}

		return err
	})

	if g.Calls() != 1 {
		t.Fatalf("the statement ran %d times, want once", g.Calls())
	}
}
