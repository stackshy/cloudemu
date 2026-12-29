package armdeployments

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/armdeployments/driver"
)

func wantReason(t *testing.T, err error, reason string) {
	t.Helper()

	if cerrors.ReasonOf(err) != reason {
		t.Errorf("error = %v, want reason %s", err, reason)
	}
}

func TestDeploymentMode(t *testing.T) {
	m := New()

	for _, tc := range []struct{ group, mode, want string }{
		{"rg", "incremental", "Incremental"}, {"rg", "COMPLETE", "Complete"}, {"", "Incremental", "Incremental"},
		{"", "Complete", ""}, {"rg", "", ""}, {"rg", "Half", ""},
	} {
		got, err := m.DeploymentMode(tc.group, tc.mode)
		if got != tc.want {
			t.Errorf("mode %q in %q = %q, want %q", tc.mode, tc.group, got, tc.want)
		}

		if tc.want == "" {
			wantReason(t, err, driver.ReasonInvalidContent)
		}
	}
}

func TestDeploymentLocation(t *testing.T) {
	m := New()
	put(t, m, &driver.Deployment{Subscription: "s", Name: "d", Location: "eastus"})

	if got, err := m.DeploymentLocation("s", "d", "East US"); err != nil || got != "eastus" {
		t.Errorf("location = %q, %v, want eastus", got, err)
	}

	_, err := m.DeploymentLocation("s", "d", " ")
	wantReason(t, err, driver.ReasonInvalidContent)

	_, err = m.DeploymentLocation("s", "d", "moon")
	wantReason(t, err, driver.ReasonLocationNotAvailable)

	_, err = m.DeploymentLocation("s", "d", "westus")
	wantReason(t, err, driver.ReasonInvalidLocation)
}

func TestCancelAndOperations(t *testing.T) {
	ctx := context.Background()
	m := New()
	put(t, m, &driver.Deployment{
		Subscription: "s", ResourceGroup: "rg", Name: "d", Operations: []driver.Operation{{OperationID: "ABC"}},
	})

	wantReason(t, m.CancelDeployment(ctx, "s", "rg", "d"), driver.ReasonCannotBeCancelled)
	wantReason(t, m.CancelDeployment(ctx, "s", "rg", "ghost"), driver.ReasonNotFound)

	_, op, err := m.GetDeploymentOperation(ctx, "s", "rg", "d", "abc")
	if err != nil || op.ProvisioningOperation != "Create" {
		t.Errorf("operation = %+v, %v, want a Create", op, err)
	}

	if d, ok := m.store.Get(key("s", "rg", "d")); !ok || d.Operations[0].ProvisioningOperation != "" {
		t.Errorf("the default is stored, so an old state would change when it is restored: %+v", d.Operations)
	}

	_, _, err = m.GetDeploymentOperation(ctx, "s", "rg", "d", "ghost")
	wantReason(t, err, driver.ReasonOperationNotFound)
}
