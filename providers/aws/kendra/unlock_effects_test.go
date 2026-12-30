package kendra_test

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle/lifecycletest"
	"github.com/stackshy/cloudemu/v2/services/kendra/driver"
)

func TestUnlockEffects(t *testing.T) {
	m := newMock()
	id := mustIndex(t, m).ID

	mon := &lifecycletest.Monitoring{}
	mon.Back = func(ctx context.Context) { _ = m.DeleteIndex(ctx, "00000000-0000-0000-0000-000000000000") }
	m.SetMonitoring(mon)

	docs := []driver.PutDocument{{ID: "d", Title: "t", Blob: []byte("text"), ContentType: "PLAIN_TEXT"}}

	lifecycletest.Deferred(t, &mon.Reentrant, func(ctx context.Context) error {
		_, err := m.BatchPutDocument(ctx, &driver.PutDocumentsInput{IndexID: id, Documents: docs})
		return err
	})
}
