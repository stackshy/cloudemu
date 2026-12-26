package kinesis_test

import (
	"errors"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/kinesis/driver"
)

// TestFrozenViewIsolatedFromWrites: writes after a snapshot is frozen do not
// change what it encodes to, and need not wait for the encoding.
func TestFrozenViewIsolatedFromWrites(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()

	if err := m.CreateStream(ctx, driver.CreateStreamInput{StreamName: "s", ShardCount: 1, Tags: map[string]string{"env": "before"}}); err != nil {
		t.Fatal(err)
	}

	put := func(data string) error {
		_, err := m.PutRecord(ctx, driver.PutRecordInput{StreamName: "s", PartitionKey: "p", Data: []byte(data)})

		return err
	}

	if err := put("first"); err != nil {
		t.Fatal(err)
	}

	err := snapshottest.Isolated(ctx, m, func() error {
		return errors.Join(
			put("second"),
			m.AddTagsToStream(ctx, "s", "", map[string]string{"env": "after"}),
			m.IncreaseStreamRetentionPeriod(ctx, "s", "", 48),
		)
	})
	if err != nil {
		t.Fatal(err)
	}
}
