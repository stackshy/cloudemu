package azure_test

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/azure"
	deploymentdriver "github.com/stackshy/cloudemu/v2/services/armdeployments/driver"
	lockdriver "github.com/stackshy/cloudemu/v2/services/managementlocks/driver"
	registrationdriver "github.com/stackshy/cloudemu/v2/services/rpregistration/driver"
)

// TestResourceManagerReadsAndWritesAreIntercepted: a recorder and an injected
// error see a write and a read of the management locks, predefined tags,
// provider registrations, deployments and resource groups. The lookups other
// requests make stay off the chain.
func TestResourceManagerReadsAndWritesAreIntercepted(t *testing.T) {
	log := &callLog{}
	p := azure.New(config.WithAzureSubscriptions("s"), config.WithInterceptors(log))

	const scope = "/subscriptions/s/resourceGroups/rg"

	checkIntercepted(t, log, []loggedOp{
		{"resourcegroups.CreateOrUpdateResourceGroup", func(ctx context.Context) error {
			_, err := p.ResourceGroups.CreateOrUpdateResourceGroup(ctx, "s", "rg", map[string]any{"name": "rg", "location": "eastus"})

			return err
		}},
		{"resourcegroups.GetResourceGroup", func(ctx context.Context) error {
			_, err := p.ResourceGroups.GetResourceGroup(ctx, "s", "rg")

			return err
		}},
		{"managementlocks.CreateOrUpdateLock", func(ctx context.Context) error {
			_, _, err := p.ManagementLocks.CreateOrUpdateLock(ctx, lockdriver.Lock{
				Scope: scope, Name: "l", Level: lockdriver.LevelReadOnly,
			})

			return err
		}},
		{"managementlocks.GetLock", func(ctx context.Context) error {
			_, err := p.ManagementLocks.GetLock(ctx, scope, "l")

			return err
		}},
		{"predefinedtags.CreateOrUpdateTagName", func(ctx context.Context) error {
			_, _, err := p.PredefinedTags.CreateOrUpdateTagName(ctx, "s", "env")

			return err
		}},
		{"predefinedtags.ListTagNames", func(ctx context.Context) error {
			_, err := p.PredefinedTags.ListTagNames(ctx, "s")

			return err
		}},
		{"rpregistration.RegisterProvider", func(ctx context.Context) error {
			_, err := p.RPRegistration.RegisterProvider(ctx, "s", "Microsoft.Web")

			return err
		}},
		{"rpregistration.GetRegistration", func(ctx context.Context) error {
			_, err := p.RPRegistration.GetRegistration(ctx, "s", "Microsoft.Web")

			return err
		}},
		{"armdeployments.CreateOrUpdateDeployment", func(ctx context.Context) error {
			_, err := p.ARMDeployments.CreateOrUpdateDeployment(ctx, &deploymentdriver.Deployment{
				Subscription: "s", ResourceGroup: "rg", Name: "d",
			})

			return err
		}},
		{"armdeployments.GetDeployment", func(ctx context.Context) error {
			_, err := p.ARMDeployments.GetDeployment(ctx, "s", "rg", "d")

			return err
		}},
	})

	// Every call fails now, and the lookups still answer.
	calls := len(log.calls)

	if !p.ResourceGroups.Exists("s", "rg") || len(p.ManagementLocks.Covering(scope)) != 1 || len(p.ManagementLocks.Under(scope)) != 1 {
		t.Error("the gate lookups lost the group or its lock")
	}

	if err := p.RPRegistration.AdmitWrite("s", "Microsoft.Web", registrationdriver.StateNotRegistered); err != nil {
		t.Errorf("AdmitWrite = %v", err)
	}

	if _, ok := p.ARMDeployments.Recorded("s", "rg", "d"); !ok {
		t.Error("Recorded lost the deployment")
	}

	if len(log.calls) != calls {
		t.Errorf("the lookups reached the chain: %v", log.calls[calls:])
	}
}
