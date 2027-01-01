package azure_test

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/providers/azure"
	chaosdriver "github.com/stackshy/cloudemu/v2/services/chaosstudio/driver"
	devcenterdriver "github.com/stackshy/cloudemu/v2/services/devcenter/driver"
	loadtestdriver "github.com/stackshy/cloudemu/v2/services/loadtesting/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// A delete ARM runs as a long-running operation leaves a record to poll, and a
// delete that removed nothing leaves none.
func TestLongRunningDeletesRecordAnOperation(t *testing.T) {
	const sub, rg, name = "sub1", "rg1", "one-name"

	ctx := context.Background()
	p := azure.New()

	_, _, err := p.ChaosStudio.CreateOrUpdate(ctx, sub, rg, name, "eastus", &chaosdriver.Input{})
	mustSucceed(t, err)
	_, _, err = p.DevCenter.CreateOrUpdate(ctx, sub, rg, name, "eastus", &devcenterdriver.Input{})
	mustSucceed(t, err)
	_, _, err = p.LoadTesting.CreateOrUpdate(ctx, sub, rg, name, loadtestdriver.Input{Location: "eastus"})
	mustSucceed(t, err)

	deletes := map[string]func(context.Context) error{
		"chaos":       func(ctx context.Context) error { _, err := p.ChaosStudio.Delete(ctx, sub, rg, name); return err },
		"devcenter":   func(ctx context.Context) error { _, err := p.DevCenter.Delete(ctx, sub, rg, name); return err },
		"loadtesting": func(ctx context.Context) error { _, err := p.LoadTesting.Delete(ctx, sub, rg, name); return err },
	}

	for service, del := range deletes {
		first := opdriver.WithSlot(ctx)
		mustSucceed(t, del(first))

		op, ok := opdriver.SlotFrom(first).Operation()
		if !ok {
			t.Fatalf("%s: delete recorded no operation", service)
		}

		if _, err := p.Operations.GetOperation(ctx, op.Name); err != nil {
			t.Fatalf("%s: operation %q cannot be polled: %v", service, op.Name, err)
		}

		again := opdriver.WithSlot(ctx)
		_ = del(again)

		if _, ok := opdriver.SlotFrom(again).Operation(); ok {
			t.Errorf("%s: a delete that removed nothing recorded an operation", service)
		}
	}
}

func mustSucceed(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

// An update of an experiment is long-running too; its create is not.
func TestExperimentUpdateRecordsAnOperation(t *testing.T) {
	p := azure.New()

	for i, want := range []bool{false, true} {
		ctx := opdriver.WithSlot(context.Background())

		_, _, err := p.ChaosStudio.CreateOrUpdate(ctx, "sub1", "rg1", "ex-one", "eastus", &chaosdriver.Input{})
		mustSucceed(t, err)

		if _, ok := opdriver.SlotFrom(ctx).Operation(); ok != want {
			t.Errorf("call %d recorded an operation = %v, want %v", i, ok, want)
		}
	}
}
