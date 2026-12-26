package deployments_test

import (
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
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

// TestWhatIfResourceIDOnly: the short result format has no payloads.
func TestWhatIfResourceIDOnly(t *testing.T) {
	e := newEnv(t)
	props := incremental(storageVNetTemplate, map[string]any{"storagePrefix": "cemu"})

	if _, err := e.deploy(t, "wi", props); err != nil {
		t.Fatal(err)
	}

	poller, err := e.deps.BeginWhatIf(e.ctx, testRG, "preview", armresources.DeploymentWhatIf{
		Properties: &armresources.DeploymentWhatIfProperties{
			Mode: props.Mode, Template: props.Template, Parameters: props.Parameters,
			WhatIfSettings: &armresources.DeploymentWhatIfSettings{ResultFormat: to.Ptr(armresources.WhatIfResultFormatResourceIDOnly)},
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	res, err := poller.PollUntilDone(e.ctx, pollFast)
	if err != nil {
		t.Fatal(err)
	}

	if c := changeOf(t, res.WhatIfOperationResult, "storageAccounts"); *c.ChangeType != armresources.ChangeTypeModify {
		t.Errorf("storage account = %s, want Modify", *c.ChangeType)
	}

	for _, c := range res.Properties.Changes {
		if c.Before != nil || c.After != nil || len(c.Delta) != 0 {
			t.Errorf("%s has payloads: %+v", *c.ResourceID, c)
		}
	}
}
