package sql

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

func TestTransparentDataEncryptionAllowsUserDatabase(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	mustServer(t, m, "srv1")

	_, err := m.CreateDatabase(ctx, rdsdriver.DatabaseConfig{Server: "srv1", Name: "appdb"})
	requireNoError(t, err)

	out, err := m.SetTransparentDataEncryption(ctx, rdsdriver.TransparentDataEncryptionConfig{
		Server:   "srv1",
		Database: "appdb",
		State:    rdsdriver.TDEStateDisabled,
	})
	requireNoError(t, err)
	assertEqual(t, rdsdriver.TDEStateDisabled, out.State)

	got, err := m.GetTransparentDataEncryption(ctx, "srv1", "appdb")
	requireNoError(t, err)
	assertEqual(t, rdsdriver.TDEStateDisabled, got.State)
}

func TestTransparentDataEncryptionRejectsSystemMaster(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	mustServer(t, m, "srv1")

	for _, state := range []string{"", rdsdriver.TDEStateEnabled, rdsdriver.TDEStateDisabled} {
		_, err := m.SetTransparentDataEncryption(ctx, rdsdriver.TransparentDataEncryptionConfig{
			Server:   "srv1",
			Database: masterDatabaseName,
			State:    state,
		})
		if !cerrors.IsInvalidArgument(err) {
			t.Fatalf("Set TDE on master with state %q: got %v, want InvalidArgument", state, err)
		}
		if got := cerrors.ReasonOf(err); got != rdsdriver.AzureReasonAttemptedEncryptionOnSystemDatabase {
			t.Fatalf("Set TDE on master with state %q reason = %q, want %q",
				state, got, rdsdriver.AzureReasonAttemptedEncryptionOnSystemDatabase)
		}
	}

	if _, err := m.GetTransparentDataEncryption(ctx, "srv1", masterDatabaseName); !cerrors.IsNotFound(err) {
		t.Fatalf("Get TDE on master after rejected requests: got %v, want NotFound", err)
	}
}
