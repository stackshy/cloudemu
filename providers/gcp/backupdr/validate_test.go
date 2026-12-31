package backupdr

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	bdrdriver "github.com/stackshy/cloudemu/v2/services/backupdr/driver"
)

// TestRefuseMissingID names the id before the location, which is wrong too.
func TestRefuseMissingID(t *testing.T) {
	m := New(config.NewOptions(), operations.New(config.RealClock{}, operations.Limits{}))

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{Name: "vault", Reason: "invalidArgument", Message: "backupVaultId is required", Call: func() error {
			_, _, err := m.CreateBackupVault(t.Context(), &bdrdriver.BackupVaultConfig{Project: "p", Location: "-"})

			return err
		}},
	})
}
