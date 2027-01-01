package appconfiguration_test

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/azure/appconfiguration"
)

func TestSoftDeleteRecoverAndPurge(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	made, _, err := m.CreateOrUpdate(ctx, "sub", "rg", "store-one", standardInput())
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	if _, err = m.Delete(ctx, "sub", "rg", "store-one"); err != nil {
		t.Fatalf("delete: %v", err)
	}

	if _, err = m.Get(ctx, "sub", "rg", "store-one"); !cerrors.IsNotFound(err) {
		t.Fatalf("get after delete: %v", err)
	}

	list, err := m.ListBySubscription(ctx, "sub")
	if err != nil || len(list) != 0 {
		t.Fatalf("a deleted store is still listed: %v %v", list, err)
	}

	gone, err := m.GetDeleted(ctx, "sub", "eastus", "STORE-ONE")
	if err != nil || gone.DeletionDate == "" || gone.ScheduledPurgeDate == "" {
		t.Fatalf("get deleted: %+v %v", gone, err)
	}

	free, err := m.CheckName(ctx, "Store-One")
	if err != nil || free.Available || free.Reason != "AlreadyExists" {
		t.Fatalf("a deleted store keeps its name: %+v %v", free, err)
	}

	if _, _, err = m.CreateOrUpdate(ctx, "sub", "rg", "store-one", standardInput()); !cerrors.IsAlreadyExists(err) {
		t.Fatalf("create over a deleted store: %v", err)
	}

	recoverInput := standardInput()
	recoverInput.CreateMode = "Recover"

	if _, _, err = m.CreateOrUpdate(ctx, "sub", "other", "store-one", recoverInput); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("recover into another group: %v", err)
	}

	back, created, err := m.CreateOrUpdate(ctx, "sub", "rg", "store-one", recoverInput)
	if err != nil || !created || back.CreationDate != made.CreationDate || back.DeletionDate != "" {
		t.Fatalf("recover: %+v %v %v", back, created, err)
	}

	if _, err = m.GetDeleted(ctx, "sub", "eastus", "store-one"); !cerrors.IsNotFound(err) {
		t.Fatalf("a recovered store is still deleted: %v", err)
	}

	if _, err = m.Delete(ctx, "sub", "rg", "store-one"); err != nil {
		t.Fatalf("delete again: %v", err)
	}

	if err = m.PurgeDeleted(ctx, "sub", "eastus", "store-one"); err != nil {
		t.Fatalf("purge: %v", err)
	}

	free, err = m.CheckName(ctx, "store-one")
	if err != nil || !free.Available {
		t.Fatalf("a purged name is free: %+v %v", free, err)
	}

	if _, _, err = m.CreateOrUpdate(ctx, "sub", "rg", "new-store", recoverInput); !cerrors.IsNotFound(err) {
		t.Fatalf("recover of nothing: %v", err)
	}
}

func TestSoftDeleteLimits(t *testing.T) {
	ctx := context.Background()
	clock := config.NewFakeClock(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	m := appconfiguration.New(config.NewOptions(config.WithClock(clock)))

	free := standardInput()
	free.Sku.Name = "free"
	protected := standardInput()
	protected.EnablePurgeProtection = boolPtr(true)

	for name, in := range map[string]string{"free-store": "free", "kept-store": "kept"} {
		input := free
		if in == "kept" {
			input = protected
		}

		created, _, err := m.CreateOrUpdate(ctx, "sub", "rg", name, input)
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}

		// Terraform purges a deleted store unless it reads 0 days here.
		if days := *created.SoftDeleteRetentionInDays; (days == 0) != (in == "free") {
			t.Fatalf("%s is kept %d days after a delete", name, days)
		}

		if _, err := m.Delete(ctx, "sub", "rg", name); err != nil {
			t.Fatalf("delete %s: %v", name, err)
		}
	}

	list, err := m.ListDeleted(ctx, "sub")
	if err != nil || len(list) != 1 || list[0].Name != "kept-store" {
		t.Fatalf("only the standard store is kept: %v %v", list, err)
	}

	if err = m.PurgeDeleted(ctx, "sub", "eastus", "kept-store"); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("purge of a protected store: %v", err)
	}

	clock.Advance(8 * 24 * time.Hour)

	if _, err = m.GetDeleted(ctx, "sub", "eastus", "kept-store"); !cerrors.IsNotFound(err) {
		t.Fatalf("after the retention: %v", err)
	}

	bad, err := m.CheckName(ctx, "-no")
	if err != nil || bad.Available || bad.Reason != "Invalid" {
		t.Fatalf("invalid name: %+v %v", bad, err)
	}
}
