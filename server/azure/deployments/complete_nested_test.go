package deployments_test

import (
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
)

// nestedVNetTemplate deploys "root" itself and "inner" and "outer" through
// nested deployments in each expression scope. "deep" sits in a nested
// deployment inside the inner one, the shape a Bicep module that uses a
// module compiles to.
const nestedVNetTemplate = `{
  "$schema": "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
  "contentVersion": "1.0.0.0",
  "parameters": {"outerName": {"type": "string", "defaultValue": "outer"}},
  "resources": [
    {"type": "Microsoft.Network/virtualNetworks", "apiVersion": "2023-04-01", "name": "root", "location": "eastus",
     "properties": {"addressSpace": {"addressPrefixes": ["10.1.0.0/16"]}}},
    {"type": "Microsoft.Resources/deployments", "apiVersion": "2022-09-01", "name": "innerdep",
     "properties": {"mode": "Incremental", "expressionEvaluationOptions": {"scope": "inner"},
       "parameters": {"n": {"value": "inner"}},
       "template": {
         "$schema": "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
         "contentVersion": "1.0.0.0",
         "parameters": {"n": {"type": "string"}},
         "resources": [
           {"type": "Microsoft.Network/virtualNetworks", "apiVersion": "2023-04-01", "name": "[parameters('n')]",
            "location": "eastus", "properties": {"addressSpace": {"addressPrefixes": ["10.2.0.0/16"]}}},
           {"type": "Microsoft.Resources/deployments", "apiVersion": "2022-09-01", "name": "deepdep",
            "properties": {"mode": "Incremental", "expressionEvaluationOptions": {"scope": "inner"},
              "template": {
                "$schema": "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
                "contentVersion": "1.0.0.0",
                "resources": [{"type": "Microsoft.Network/virtualNetworks", "apiVersion": "2023-04-01", "name": "deep",
                  "location": "eastus", "properties": {"addressSpace": {"addressPrefixes": ["10.4.0.0/16"]}}}]}}}]}}},
    {"type": "Microsoft.Resources/deployments", "apiVersion": "2022-09-01", "name": "outerdep",
     "properties": {"mode": "Incremental",
       "template": {
         "$schema": "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
         "contentVersion": "1.0.0.0",
         "resources": [{"type": "Microsoft.Network/virtualNetworks", "apiVersion": "2023-04-01",
           "name": "[parameters('outerName')]", "location": "eastus",
           "properties": {"addressSpace": {"addressPrefixes": ["10.3.0.0/16"]}}}]}}}
  ]
}`

var nestedVNets = []string{"root", "inner", "outer", "deep"}

func TestCompleteModeKeepsNestedDeploymentResources(t *testing.T) {
	e := newEnv(t)

	if _, err := e.deploy(t, "stray", incremental(strayVNetTemplate, nil)); err != nil {
		t.Fatal(err)
	}

	// The first run creates everything; the second finds it all in place and
	// must keep what the nested deployments own.
	for _, name := range []string{"first", "second"} {
		if _, err := e.deploy(t, name, complete(nestedVNetTemplate, nil)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}

		for _, vnet := range nestedVNets {
			if !e.vnetExists(t, vnet) {
				t.Fatalf("%s: Complete mode deleted %q, which the deployment itself declares", name, vnet)
			}
		}
	}

	if e.vnetExists(t, "stray") {
		t.Fatal("an undeclared resource survived a Complete deployment")
	}
}

func TestWhatIfCompleteReportsNestedResources(t *testing.T) {
	e := newEnv(t)

	if _, err := e.deploy(t, "first", complete(nestedVNetTemplate, nil)); err != nil {
		t.Fatal(err)
	}

	if _, err := e.deploy(t, "stray", incremental(strayVNetTemplate, nil)); err != nil {
		t.Fatal(err)
	}

	res, err := e.whatIf(t, complete(nestedVNetTemplate, nil))
	if err != nil {
		t.Fatal(err)
	}

	byName := changesByName(res)

	for _, vnet := range nestedVNets {
		if c := byName[vnet]; c == nil || *c.ChangeType != armresources.ChangeTypeNoChange {
			t.Errorf("%s: change = %+v, want NoChange", vnet, c)
		}
	}

	if c := byName["stray"]; c == nil || *c.ChangeType != armresources.ChangeTypeDelete {
		t.Errorf("stray: change = %+v, want Delete", c)
	}

	for _, c := range res.Properties.Changes {
		if strings.Contains(strings.ToLower(*c.ResourceID), "/microsoft.resources/deployments/") {
			t.Errorf("nested deployment reported as a change: %s %s", *c.ResourceID, *c.ChangeType)
		}
	}
}

// loopVNetTemplate deploys "count" vnets from a copy loop inside a nested
// deployment.
const loopVNetTemplate = `{
  "$schema": "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
  "contentVersion": "1.0.0.0",
  "parameters": {"count": {"type": "int"}},
  "resources": [
    {"type": "Microsoft.Resources/deployments", "apiVersion": "2022-09-01", "name": "loopdep",
     "properties": {"mode": "Incremental", "expressionEvaluationOptions": {"scope": "inner"},
       "parameters": {"count": {"value": "[parameters('count')]"}},
       "template": {
         "$schema": "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
         "contentVersion": "1.0.0.0",
         "parameters": {"count": {"type": "int"}},
         "resources": [{"type": "Microsoft.Network/virtualNetworks", "apiVersion": "2023-04-01",
           "name": "[concat('vnc-', copyIndex())]", "location": "eastus",
           "copy": {"name": "vnets", "count": "[parameters('count')]"},
           "properties": {"addressSpace": {"addressPrefixes": ["10.8.0.0/16"]}}}]}}}
  ]
}`

func TestCompleteModeDeletesResourceDroppedFromNestedLoop(t *testing.T) {
	e := newEnv(t)

	if _, err := e.deploy(t, "two", complete(loopVNetTemplate, map[string]any{"count": 2})); err != nil {
		t.Fatal(err)
	}

	if !e.vnetExists(t, "vnc-1") {
		t.Fatal("the copy loop did not create vnc-1")
	}

	one := map[string]any{"count": 1}

	preview, err := e.whatIf(t, complete(loopVNetTemplate, one))
	if err != nil {
		t.Fatal(err)
	}

	byName := changesByName(preview)
	if c := byName["vnc-1"]; c == nil || *c.ChangeType != armresources.ChangeTypeDelete {
		t.Fatalf("what-if for vnc-1 = %+v, want Delete", c)
	}

	if c := byName["vnc-0"]; c == nil || *c.ChangeType != armresources.ChangeTypeNoChange {
		t.Fatalf("what-if for vnc-0 = %+v, want NoChange", c)
	}

	if _, err = e.deploy(t, "one", complete(loopVNetTemplate, one)); err != nil {
		t.Fatal(err)
	}

	if e.vnetExists(t, "vnc-1") || !e.vnetExists(t, "vnc-0") {
		t.Fatal("Complete mode must delete vnc-1, dropped from the loop, and keep vnc-0")
	}
}

func TestDeploymentModeIsCaseInsensitive(t *testing.T) {
	e := newEnv(t)

	for name, mode := range map[string]string{"lower": "incremental", "mixed": "inCREmental", "complete": "complete"} {
		p := incremental(keptVNetTemplate, nil)
		p.Mode = to.Ptr(armresources.DeploymentMode(mode))

		res, err := e.deploy(t, name, p)
		if err != nil {
			t.Fatalf("mode %q: %v", mode, err)
		}

		want := armresources.DeploymentModeIncremental
		if strings.EqualFold(mode, "complete") {
			want = armresources.DeploymentModeComplete
		}

		if res.Properties.Mode == nil || *res.Properties.Mode != want {
			t.Errorf("mode %q stored as %v, want %s", mode, res.Properties.Mode, want)
		}
	}
}
