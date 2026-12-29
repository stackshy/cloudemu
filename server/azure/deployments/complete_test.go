package deployments_test

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armlocks"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

const strayVNetTemplate = `{
  "$schema": "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
  "contentVersion": "1.0.0.0",
  "resources": [{
    "type": "Microsoft.Network/virtualNetworks", "apiVersion": "2023-04-01", "name": "stray",
    "location": "eastus", "properties": {"addressSpace": {"addressPrefixes": ["10.50.0.0/16"]}}
  }]
}`

const keptVNetTemplate = `{
  "$schema": "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
  "contentVersion": "1.0.0.0",
  "parameters": {"prefix": {"type": "string", "defaultValue": "10.60.0.0/16"}},
  "resources": [{
    "type": "Microsoft.Network/virtualNetworks", "apiVersion": "2023-04-01", "name": "kept",
    "location": "eastus", "tags": {"env": "dev"},
    "properties": {"addressSpace": {"addressPrefixes": ["[parameters('prefix')]"]}}
  }]
}`

func complete(template string, params map[string]any) armresources.DeploymentProperties {
	p := incremental(template, params)
	p.Mode = to.Ptr(armresources.DeploymentModeComplete)

	return p
}

func (e *env) vnetExists(t *testing.T, name string) bool {
	t.Helper()

	resources, err := armresources.NewClient(testSub, sdkconfig.AzureCredential(), e.opts)
	if err != nil {
		t.Fatal(err)
	}

	id := "/subscriptions/" + testSub + "/resourceGroups/" + testRG + "/providers/Microsoft.Network/virtualNetworks/" + name
	_, err = resources.GetByID(e.ctx, id, "2023-04-01", nil)

	return err == nil
}

func changesByName(res armresources.WhatIfOperationResult) map[string]*armresources.WhatIfChange {
	out := map[string]*armresources.WhatIfChange{}

	for _, c := range res.Properties.Changes {
		id := *c.ResourceID
		out[id[strings.LastIndex(id, "/")+1:]] = c
	}

	return out
}

func TestCompleteModeDeletesUndeclaredResources(t *testing.T) {
	e := newEnv(t)

	if _, err := e.deploy(t, "stray", incremental(strayVNetTemplate, nil)); err != nil {
		t.Fatal(err)
	}

	preview, err := e.whatIf(t, complete(keptVNetTemplate, nil))
	if err != nil {
		t.Fatal(err)
	}

	byName := changesByName(preview)
	if c := byName["stray"]; c == nil || *c.ChangeType != armresources.ChangeTypeDelete || c.Before == nil {
		t.Fatalf("complete what-if for stray = %+v, want Delete with before", c)
	}

	incrementalPreview, err := e.whatIf(t, incremental(keptVNetTemplate, nil))
	if err != nil {
		t.Fatal(err)
	}

	if c := changesByName(incrementalPreview)["stray"]; c == nil || *c.ChangeType != armresources.ChangeTypeIgnore {
		t.Fatalf("incremental what-if for stray = %+v, want Ignore", c)
	}

	res, err := e.deploy(t, "complete", complete(keptVNetTemplate, nil))
	if err != nil {
		t.Fatal(err)
	}

	if *res.Properties.ProvisioningState != armresources.ProvisioningStateSucceeded {
		t.Fatalf("state = %s", *res.Properties.ProvisioningState)
	}

	if e.vnetExists(t, "stray") || !e.vnetExists(t, "kept") {
		t.Fatalf("after complete: stray exists=%v kept exists=%v, want false true", e.vnetExists(t, "stray"), e.vnetExists(t, "kept"))
	}

	ops, err := armresources.NewDeploymentOperationsClient(testSub, sdkconfig.AzureCredential(), e.opts)
	if err != nil {
		t.Fatal(err)
	}

	page, err := ops.NewListPager(testRG, "complete", nil).NextPage(e.ctx)
	if err != nil {
		t.Fatal(err)
	}

	deleted := false

	for _, op := range page.Value {
		if *op.Properties.ProvisioningOperation == armresources.ProvisioningOperationDelete &&
			strings.HasSuffix(*op.Properties.TargetResource.ID, "/stray") {
			deleted = true
		}
	}

	if !deleted {
		t.Fatal("the deletion is not listed as a Delete deployment operation")
	}
}

func TestCompleteModeKeepsLockedResources(t *testing.T) {
	e := newEnv(t)

	if _, err := e.deploy(t, "stray", incremental(strayVNetTemplate, nil)); err != nil {
		t.Fatal(err)
	}

	locks, err := armlocks.NewManagementLocksClient(testSub, sdkconfig.AzureCredential(), e.opts)
	if err != nil {
		t.Fatal(err)
	}

	_, err = locks.CreateOrUpdateByScope(e.ctx,
		"/subscriptions/"+testSub+"/resourceGroups/"+testRG+"/providers/Microsoft.Network/virtualNetworks/stray", "keep",
		armlocks.ManagementLockObject{Properties: &armlocks.ManagementLockProperties{Level: to.Ptr(armlocks.LockLevelCanNotDelete)}}, nil)
	if err != nil {
		t.Fatal(err)
	}

	preview, err := e.whatIf(t, complete(keptVNetTemplate, nil))
	if err != nil {
		t.Fatal(err)
	}

	if c := changesByName(preview)["stray"]; c == nil || *c.ChangeType != armresources.ChangeTypeIgnore {
		t.Fatalf("what-if for a locked resource = %+v, want Ignore", c)
	}

	if _, err = e.deploy(t, "complete", complete(keptVNetTemplate, nil)); err != nil {
		t.Fatal(err)
	}

	if !e.vnetExists(t, "stray") {
		t.Fatal("a locked resource must survive a Complete deployment")
	}

	ops, err := armresources.NewDeploymentOperationsClient(testSub, sdkconfig.AzureCredential(), e.opts)
	if err != nil {
		t.Fatal(err)
	}

	page, err := ops.NewListPager(testRG, "complete", nil).NextPage(e.ctx)
	if err != nil {
		t.Fatal(err)
	}

	for _, op := range page.Value {
		if op.Properties.ProvisioningOperation != nil && *op.Properties.ProvisioningOperation == armresources.ProvisioningOperationDelete {
			t.Fatalf("a locked resource was recorded as a Delete operation: %+v", op.Properties.TargetResource)
		}
	}
}

func TestCompleteModeAtSubscriptionScopeIsRejected(t *testing.T) {
	e := newEnv(t)

	props := complete(`{"$schema":"https://schema.management.azure.com/schemas/2018-05-01/subscriptionDeploymentTemplate.json#",
		"contentVersion":"1.0.0.0","resources":[]}`, nil)

	_, err := e.deps.BeginCreateOrUpdateAtSubscriptionScope(e.ctx, "subcomplete",
		armresources.Deployment{Location: to.Ptr("eastus"), Properties: &props}, nil)

	var re *azcore.ResponseError
	if !errors.As(err, &re) || re.StatusCode != http.StatusBadRequest {
		t.Fatalf("err = %v, want 400", err)
	}
}

func TestWhatIfReportsPropertyDelta(t *testing.T) {
	e := newEnv(t)

	if _, err := e.deploy(t, "kept", incremental(keptVNetTemplate, nil)); err != nil {
		t.Fatal(err)
	}

	res, err := e.whatIf(t, incremental(keptVNetTemplate, map[string]any{"prefix": "10.70.0.0/16"}))
	if err != nil {
		t.Fatal(err)
	}

	c := changesByName(res)["kept"]
	if c == nil || *c.ChangeType != armresources.ChangeTypeModify || c.Before == nil || c.After == nil {
		t.Fatalf("change = %+v, want Modify with before and after", c)
	}

	if len(c.Delta) != 1 || *c.Delta[0].Path != "properties.addressSpace.addressPrefixes" ||
		*c.Delta[0].PropertyChangeType != armresources.PropertyChangeTypeArray {
		t.Fatalf("delta = %+v, want one Array change at properties.addressSpace.addressPrefixes", c.Delta)
	}

	idOnly := incremental(keptVNetTemplate, map[string]any{"prefix": "10.70.0.0/16"})

	poller, err := e.deps.BeginWhatIf(e.ctx, testRG, "preview", armresources.DeploymentWhatIf{
		Properties: &armresources.DeploymentWhatIfProperties{
			Mode: idOnly.Mode, Template: idOnly.Template, Parameters: idOnly.Parameters,
			WhatIfSettings: &armresources.DeploymentWhatIfSettings{ResultFormat: to.Ptr(armresources.WhatIfResultFormatResourceIDOnly)},
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	got, err := poller.PollUntilDone(e.ctx, pollFast)
	if err != nil {
		t.Fatal(err)
	}

	for _, ch := range got.Properties.Changes {
		if ch.Before != nil || ch.After != nil || ch.Delta != nil {
			t.Fatalf("ResourceIdOnly change carries payloads: %+v", ch)
		}
	}
}
