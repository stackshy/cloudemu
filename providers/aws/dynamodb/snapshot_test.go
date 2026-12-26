package dynamodb

import (
	"context"
	"fmt"
	"testing"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

// TestTransactTokenWindowSnapshot restores a table and retries a transaction
// with the token it was committed with. Within 10 minutes of the commit, by
// the provider clock, nothing is written; later it is a new transaction.
func TestTransactTokenWindowSnapshot(t *testing.T) {
	ctx := context.Background()
	add := func(by int) []driver.TransactOp {
		return []driver.TransactOp{{
			Kind: driver.TransactUpdate, Table: "t", Key: map[string]any{"pk": "counter"},
			UpdateExpression: "ADD hits :n", ExprValues: map[string]any{":n": by},
		}}
	}
	wantHits := func(m *Mock, want string) {
		t.Helper()

		item, err := m.GetItem(ctx, "t", map[string]any{"pk": "counter"})
		e2eRequireNoErr(t, err)

		if got := fmt.Sprint(item["hits"]); got != want {
			t.Errorf("hits = %s, want %s", got, want)
		}
	}

	src, clk := newMock()
	newHashTable(src, "t")
	e2eRequireNoErr(t, src.TransactWrite(ctx, add(1), "token"))
	clk.Advance(5 * time.Minute)

	seg, err := snapshottest.Take(ctx, src, snapshot.Options{})
	e2eRequireNoErr(t, err)

	dst, dstClock := newMock()
	dstClock.Advance(9 * time.Minute)
	e2eRequireNoErr(t, dst.Restore(ctx, seg))

	e2eRequireNoErr(t, dst.TransactWrite(ctx, add(1), "token"))
	wantHits(dst, "1")

	if err := dst.TransactWrite(ctx, add(2), "token"); cerrors.ReasonOf(err) != driver.ReasonIdempotentParameterMismatch {
		t.Errorf("same token, other request = %v, want IdempotentParameterMismatch", err)
	}

	dstClock.Advance(2 * time.Minute)
	e2eRequireNoErr(t, dst.TransactWrite(ctx, add(1), "token"))
	wantHits(dst, "2")
}
