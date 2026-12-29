package deployments_test

import (
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/inject"
)

// referencingTemplate deploys a network whose tag reads a storage account, so
// its body can be evaluated only while the account exists.
const referencingTemplate = `{
  "$schema": "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
  "contentVersion": "1.0.0.0",
  "parameters": {"account": {"type": "string"}},
  "resources": [
    {
      "type": "Microsoft.Storage/storageAccounts", "apiVersion": "2023-01-01", "name": "[parameters('account')]",
      "location": "eastus", "sku": {"name": "Standard_LRS"}, "kind": "StorageV2", "properties": {}
    },
    {
      "type": "Microsoft.Network/virtualNetworks", "apiVersion": "2023-04-01", "name": "reader", "location": "eastus",
      "tags": {"blob": "[reference(parameters('account')).primaryEndpoints.blob]"},
      "properties": {"addressSpace": {"addressPrefixes": ["10.20.0.0/16"]}}
    }
  ]
}`

func changeOf(t *testing.T, res armresources.WhatIfOperationResult, id string) *armresources.WhatIfChange {
	t.Helper()

	for _, c := range res.Properties.Changes {
		if strings.Contains(*c.ResourceID, id) {
			return c
		}
	}

	t.Fatalf("no change for %s in %d changes", id, len(res.Properties.Changes))

	return nil
}

// TestWhatIfDeployForUnevaluatedBody: a resource that exists and whose new
// body reads a resource the deployment creates first is reported as Deploy.
func TestWhatIfDeployForUnevaluatedBody(t *testing.T) {
	e := newEnv(t)

	if _, err := e.deploy(t, "wi", incremental(referencingTemplate, map[string]any{"account": "firstaccount"})); err != nil {
		t.Fatal(err)
	}

	res, err := e.whatIf(t, incremental(referencingTemplate, map[string]any{"account": "secondaccount"}))
	if err != nil {
		t.Fatal(err)
	}

	if c := changeOf(t, res, "/reader"); *c.ChangeType != armresources.ChangeTypeDeploy || c.Before == nil || c.After != nil {
		t.Errorf("reader = %s before %v after %v, want Deploy with only before", *c.ChangeType, c.Before, c.After)
	}

	if c := changeOf(t, res, "/secondaccount"); *c.ChangeType != armresources.ChangeTypeCreate {
		t.Errorf("secondaccount = %s, want Create", *c.ChangeType)
	}
}

// TestWhatIfReadErrorIsUnsupported: a resource whose read fails is reported
// Unsupported with the error of the read, not Create.
func TestWhatIfReadErrorIsUnsupported(t *testing.T) {
	faults := inject.NewInjector()
	e := newEnv(t, config.WithInterceptors(faults))
	props := incremental(storageVNetTemplate, map[string]any{"storagePrefix": "cemu"})

	if _, err := e.deploy(t, "wi", props); err != nil {
		t.Fatal(err)
	}

	faults.Set(inject.Rule{Native: "vnet", Operation: "FindAzureVNet"}, cerrors.New(cerrors.Internal, "disk offline"), inject.Always{})

	res, err := e.whatIf(t, props)
	if err != nil {
		t.Fatal(err)
	}

	c := changeOf(t, res, "virtualNetworks")
	if *c.ChangeType != armresources.ChangeTypeUnsupported {
		t.Fatalf("unreadable network = %s, want Unsupported", *c.ChangeType)
	}

	if c.UnsupportedReason == nil || !strings.Contains(*c.UnsupportedReason, "disk offline") {
		t.Errorf("unsupportedReason = %v, want the error of the read", c.UnsupportedReason)
	}
}

// TestDeploymentTimeFollowsClock: a deployment is dated by the clock of the
// emulator, so time travel reaches its history and utcNow().
func TestDeploymentTimeFollowsClock(t *testing.T) {
	at := time.Date(2030, 4, 5, 6, 7, 8, 0, time.UTC)
	e := newEnv(t, config.WithClock(config.NewFakeClock(at)))

	res, err := e.deploy(t, "dated", incremental(storageVNetTemplate, map[string]any{"storagePrefix": "cemu"}))
	if err != nil {
		t.Fatal(err)
	}

	if !res.Properties.Timestamp.Equal(at) {
		t.Errorf("timestamp = %v, want %v", res.Properties.Timestamp, at)
	}
}
