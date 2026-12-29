package lambda

import (
	"errors"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// TestFrozenViewIsolatedFromWrites: writes after a snapshot is frozen do not
// change what it encodes to, and need not wait for the encoding.
func TestFrozenViewIsolatedFromWrites(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()

	fn := driver.FunctionConfig{Name: "f", Runtime: "python3.12", Handler: "h", Environment: map[string]string{"env": "before"}}
	if _, err := m.CreateFunction(ctx, fn); err != nil {
		t.Fatal(err)
	}

	err := snapshottest.Isolated(ctx, m, func() error {
		fn.Environment = map[string]string{"env": "after"}
		_, updateErr := m.UpdateFunction(ctx, "f", fn)
		_, publishErr := m.PublishVersion(ctx, "f", "")
		_, aliasErr := m.CreateAlias(ctx, driver.AliasConfig{FunctionName: "f", Name: "live", FunctionVersion: "1"})

		return errors.Join(
			updateErr, publishErr, aliasErr,
			m.PutFunctionConcurrency(ctx, driver.ConcurrencyConfig{FunctionName: "f", ReservedConcurrentExecutions: 1}),
			m.TagFunction(ctx, "f", map[string]string{"env": "after"}),
		)
	})
	if err != nil {
		t.Fatal(err)
	}
}
