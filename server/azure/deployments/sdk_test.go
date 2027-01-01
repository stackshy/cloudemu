package deployments_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/storage/armstorage"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/server/authctx"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

const (
	testSub = "00000000-0000-0000-0000-0000000000d1"
	testRG  = "rg-deploy"
)

type env struct {
	ts   *httptest.Server
	opts *arm.ClientOptions
	deps *armresources.DeploymentsClient
	ctx  context.Context
}

func newEnv(t *testing.T, opts ...config.Option) *env {
	t.Helper()

	provider := cloudemu.NewAzure(append([]config.Option{config.WithAzureSubscriptions(testSub)}, opts...)...)
	ts := httptest.NewTLSServer(azureserver.New(azureserver.DriversFrom(provider)))
	t.Cleanup(ts.Close)

	return newEnvWithServer(t, ts)
}

func newEnvWithServer(t *testing.T, ts *httptest.Server) *env {
	t.Helper()

	clientOpts := &arm.ClientOptions{ClientOptions: azcore.ClientOptions{
		Cloud: cloud.Configuration{
			ActiveDirectoryAuthorityHost: "https://login.microsoftonline.com/",
			Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
				cloud.ResourceManager: {Endpoint: ts.URL, Audience: "https://management.azure.com"},
			},
		},
		Transport: ts.Client(),
		Retry:     policy.RetryOptions{MaxRetries: -1},
	}}

	deps, err := armresources.NewDeploymentsClient(testSub, sdkconfig.AzureCredential(), clientOpts)
	if err != nil {
		t.Fatalf("deployments client: %v", err)
	}

	e := &env{ts: ts, opts: clientOpts, deps: deps, ctx: context.Background()}

	rgs, err := armresources.NewResourceGroupsClient(testSub, sdkconfig.AzureCredential(), clientOpts)
	if err != nil {
		t.Fatalf("resource groups client: %v", err)
	}

	if _, err = rgs.CreateOrUpdate(e.ctx, testRG, armresources.ResourceGroup{Location: to.Ptr("eastus"),
		Tags: map[string]*string{"team": to.Ptr("core")}}, nil); err != nil {
		t.Fatalf("create resource group: %v", err)
	}

	return e
}

var pollFast = &runtime.PollUntilDoneOptions{Frequency: 10 * time.Millisecond}

func (e *env) deploy(t *testing.T, name string, props armresources.DeploymentProperties) (armresources.DeploymentsClientCreateOrUpdateResponse, error) {
	t.Helper()

	poller, err := e.deps.BeginCreateOrUpdate(e.ctx, testRG, name, armresources.Deployment{Properties: &props}, nil)
	if err != nil {
		return armresources.DeploymentsClientCreateOrUpdateResponse{}, err
	}

	return poller.PollUntilDone(e.ctx, pollFast)
}

func incremental(template string, params map[string]any) armresources.DeploymentProperties {
	var tpl any
	if err := json.Unmarshal([]byte(template), &tpl); err != nil {
		panic(err)
	}

	p := armresources.DeploymentProperties{Mode: to.Ptr(armresources.DeploymentModeIncremental), Template: tpl}

	if params != nil {
		wrapped := map[string]any{}
		for k, v := range params {
			wrapped[k] = map[string]any{"value": v}
		}

		p.Parameters = wrapped
	}

	return p
}

const storageVNetTemplate = `{
  "$schema": "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
  "contentVersion": "1.0.0.0",
  "parameters": {
    "location": {"type": "string", "defaultValue": "[resourceGroup().location]"},
    "storagePrefix": {"type": "string", "minLength": 2, "maxLength": 11},
    "addressPrefix": {"type": "string", "defaultValue": "10.10.0.0/16"},
    "subnetPrefix": {"type": "string", "defaultValue": "10.10.1.0/24"},
    "sku": {"type": "string", "defaultValue": "Standard_LRS", "allowedValues": ["Standard_LRS", "Standard_GRS"]}
  },
  "variables": {
    "storageName": "[toLower(concat(parameters('storagePrefix'), uniqueString(resourceGroup().id)))]",
    "vnetName": "[format('{0}-vnet', parameters('storagePrefix'))]"
  },
  "resources": [
    {
      "type": "Microsoft.Network/virtualNetworks",
      "apiVersion": "2023-04-01",
      "name": "[variables('vnetName')]",
      "location": "[parameters('location')]",
      "dependsOn": ["[resourceId('Microsoft.Storage/storageAccounts', variables('storageName'))]"],
      "properties": {
        "addressSpace": {"addressPrefixes": ["[parameters('addressPrefix')]"]},
        "subnets": [{"name": "default", "properties": {"addressPrefix": "[parameters('subnetPrefix')]"}}]
      }
    },
    {
      "type": "Microsoft.Storage/storageAccounts",
      "apiVersion": "2023-01-01",
      "name": "[variables('storageName')]",
      "location": "[parameters('location')]",
      "sku": {"name": "[parameters('sku')]"},
      "kind": "StorageV2",
      "tags": {"deployedBy": "[deployment().name]"},
      "properties": {}
    }
  ],
  "outputs": {
    "storageName": {"type": "string", "value": "[variables('storageName')]"},
    "vnetId": {"type": "string", "value": "[resourceId('Microsoft.Network/virtualNetworks', variables('vnetName'))]"},
    "location": {"type": "string", "value": "[parameters('location')]"},
    "blobEndpoint": {"type": "string", "value": "[reference(variables('storageName')).primaryEndpoints.blob]"}
  }
}`

func TestDeployStorageAndVNetWithParametersVariablesAndOutputs(t *testing.T) {
	e := newEnv(t)

	res, err := e.deploy(t, "app", incremental(storageVNetTemplate, map[string]any{"storagePrefix": "cemu"}))
	if err != nil {
		t.Fatalf("deploy: %v", err)
	}

	props := res.Properties
	if props == nil || props.ProvisioningState == nil || *props.ProvisioningState != armresources.ProvisioningStateSucceeded {
		t.Fatalf("deployment properties = %+v, want Succeeded", props)
	}

	if *props.Mode != armresources.DeploymentModeIncremental || props.CorrelationID == nil || props.Duration == nil ||
		props.Timestamp == nil || props.TemplateHash == nil {
		t.Errorf("deployment is missing mode/correlationId/duration/timestamp/templateHash: %+v", props)
	}

	outs, ok := props.Outputs.(map[string]any)
	if !ok {
		t.Fatalf("outputs = %T %v", props.Outputs, props.Outputs)
	}

	storageName := outs["storageName"].(map[string]any)["value"].(string) //nolint:errcheck,forcetypeassert // test
	if !strings.HasPrefix(storageName, "cemu") || len(storageName) != len("cemu")+13 {
		t.Fatalf("storageName output = %q", storageName)
	}

	wantVNet := "/subscriptions/" + testSub + "/resourceGroups/" + testRG + "/providers/Microsoft.Network/virtualNetworks/cemu-vnet"
	if got := outs["vnetId"].(map[string]any)["value"]; got != wantVNet { //nolint:errcheck,forcetypeassert // test
		t.Errorf("vnetId output = %v, want %s", got, wantVNet)
	}

	if got := outs["location"].(map[string]any)["value"]; got != "eastus" { //nolint:errcheck,forcetypeassert // test
		t.Errorf("location output = %v, want the resource group's eastus", got)
	}

	if got := outs["blobEndpoint"].(map[string]any)["value"].(string); !strings.Contains(got, storageName) { //nolint:errcheck,forcetypeassert // test
		t.Errorf("blobEndpoint output = %q, want it to name the storage account", got)
	}

	if got := outs["storageName"].(map[string]any)["type"]; got != "String" { //nolint:errcheck,forcetypeassert // test
		t.Errorf("output type = %v, want String", got)
	}

	// dependsOn put the storage account first, whatever the template order.
	if len(props.OutputResources) != 2 || !strings.Contains(*props.OutputResources[0].ID, "storageAccounts") ||
		!strings.Contains(*props.OutputResources[1].ID, "virtualNetworks") {
		t.Errorf("outputResources = %+v, want storage account then vnet", props.OutputResources)
	}

	if p := props.Parameters.(map[string]any)["sku"].(map[string]any); p["value"] != "Standard_LRS" { //nolint:errcheck,forcetypeassert // test
		t.Errorf("parameters echo = %v, want the resolved default", props.Parameters)
	}

	// The resources are real: read them through their own clients.
	sa, err := armstorage.NewAccountsClient(testSub, sdkconfig.AzureCredential(), e.opts)
	if err != nil {
		t.Fatal(err)
	}

	acct, err := sa.GetProperties(e.ctx, testRG, storageName, nil)
	if err != nil {
		t.Fatalf("GET storage account: %v", err)
	}

	if *acct.Location != "eastus" || *acct.SKU.Name != armstorage.SKUNameStandardLRS || *acct.Tags["deployedBy"] != "app" {
		t.Errorf("storage account = %+v", acct.Account)
	}

	vn, err := armnetwork.NewVirtualNetworksClient(testSub, sdkconfig.AzureCredential(), e.opts)
	if err != nil {
		t.Fatal(err)
	}

	vnet, err := vn.Get(e.ctx, testRG, "cemu-vnet", nil)
	if err != nil {
		t.Fatalf("GET vnet: %v", err)
	}

	if *vnet.Properties.AddressSpace.AddressPrefixes[0] != "10.10.0.0/16" || len(vnet.Properties.Subnets) != 1 {
		t.Errorf("vnet = %+v", vnet.Properties)
	}
}

func TestGetListExistenceExportAndOperations(t *testing.T) {
	e := newEnv(t)

	if _, err := e.deploy(t, "first", incremental(storageVNetTemplate, map[string]any{"storagePrefix": "aa"})); err != nil {
		t.Fatal(err)
	}

	if _, err := e.deploy(t, "second", incremental(storageVNetTemplate, map[string]any{"storagePrefix": "bb"})); err != nil {
		t.Fatal(err)
	}

	got, err := e.deps.Get(e.ctx, testRG, "first", nil)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	wantID := "/subscriptions/" + testSub + "/resourceGroups/" + testRG + "/providers/Microsoft.Resources/deployments/first"
	if *got.ID != wantID || *got.Name != "first" || *got.Type != "Microsoft.Resources/deployments" {
		t.Errorf("Get = %s / %s / %s", *got.ID, *got.Name, *got.Type)
	}

	exists, err := e.deps.CheckExistence(e.ctx, testRG, "first", nil)
	if err != nil || !exists.Success {
		t.Errorf("CheckExistence(first) = %v, %v, want true", exists.Success, err)
	}

	exists, err = e.deps.CheckExistence(e.ctx, testRG, "nope", nil)
	if err != nil || exists.Success {
		t.Errorf("CheckExistence(nope) = %v, %v, want false", exists.Success, err)
	}

	var names []string

	pager := e.deps.NewListByResourceGroupPager(testRG, nil)
	for pager.More() {
		page, perr := pager.NextPage(e.ctx)
		if perr != nil {
			t.Fatal(perr)
		}

		for _, d := range page.Value {
			names = append(names, *d.Name)
		}
	}

	if len(names) != 2 || names[0] != "second" || names[1] != "first" {
		t.Errorf("list = %v, want [second first] newest first", names)
	}

	filtered := e.deps.NewListByResourceGroupPager(testRG, &armresources.DeploymentsClientListByResourceGroupOptions{
		Filter: to.Ptr("provisioningState eq 'Failed'"),
	})

	page, err := filtered.NextPage(e.ctx)
	if err != nil || len(page.Value) != 0 {
		t.Errorf("filtered list = %d, %v, want none", len(page.Value), err)
	}

	exported, err := e.deps.ExportTemplate(e.ctx, testRG, "first", nil)
	if err != nil {
		t.Fatalf("ExportTemplate: %v", err)
	}

	tpl, _ := exported.Template.(map[string]any)
	if tpl["contentVersion"] != "1.0.0.0" || len(tpl["resources"].([]any)) != 2 { //nolint:errcheck,forcetypeassert // test
		t.Errorf("exported template = %v", tpl)
	}

	var ops []*armresources.DeploymentOperation

	opsClient, err := armresources.NewDeploymentOperationsClient(testSub, sdkconfig.AzureCredential(), e.opts)
	if err != nil {
		t.Fatal(err)
	}

	list := opsClient.NewListPager(testRG, "first", nil)
	for list.More() {
		p, lerr := list.NextPage(e.ctx)
		if lerr != nil {
			t.Fatal(lerr)
		}

		ops = append(ops, p.Value...)
	}

	if len(ops) != 2 {
		t.Fatalf("operations = %d, want 2", len(ops))
	}

	for _, op := range ops {
		if *op.Properties.ProvisioningState != "Succeeded" || *op.Properties.ProvisioningOperation != armresources.ProvisioningOperationCreate ||
			op.Properties.TargetResource == nil || *op.Properties.TargetResource.ResourceType == "" {
			t.Errorf("operation = %+v", op.Properties)
		}
	}

	one, err := opsClient.Get(e.ctx, testRG, "first", *ops[0].OperationID, nil)
	if err != nil || *one.OperationID != *ops[0].OperationID {
		t.Errorf("operations Get = %v, %v", one.OperationID, err)
	}
}

func TestRedeployUpdatesTheDeployment(t *testing.T) {
	e := newEnv(t)

	if _, err := e.deploy(t, "app", incremental(storageVNetTemplate, map[string]any{"storagePrefix": "cemu"})); err != nil {
		t.Fatal(err)
	}

	res, err := e.deploy(t, "app", incremental(storageVNetTemplate, map[string]any{
		"storagePrefix": "cemu", "addressPrefix": "10.20.0.0/16", "subnetPrefix": "10.20.1.0/24",
	}))
	if err != nil {
		t.Fatal(err)
	}

	if *res.Properties.ProvisioningState != armresources.ProvisioningStateSucceeded {
		t.Fatalf("redeploy state = %s", *res.Properties.ProvisioningState)
	}

	vn, err := armnetwork.NewVirtualNetworksClient(testSub, sdkconfig.AzureCredential(), e.opts)
	if err != nil {
		t.Fatal(err)
	}

	vnet, err := vn.Get(e.ctx, testRG, "cemu-vnet", nil)
	if err != nil || *vnet.Properties.AddressSpace.AddressPrefixes[0] != "10.20.0.0/16" {
		t.Errorf("vnet after redeploy = %+v, %v", vnet.Properties, err)
	}
}

func TestUnsupportedResourceTypeFailsTheDeployment(t *testing.T) {
	e := newEnv(t)

	_, err := e.deploy(t, "bad", incremental(`{
	  "$schema": "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
	  "contentVersion": "1.0.0.0",
	  "resources": [
	    {"type": "Microsoft.Storage/storageAccounts", "apiVersion": "2023-01-01", "name": "okaccount1", "location": "eastus",
	     "sku": {"name": "Standard_LRS"}, "kind": "StorageV2", "properties": {}},
	    {"type": "Microsoft.NotARealService/widgets", "apiVersion": "2023-01-01", "name": "w1", "location": "eastus", "properties": {}},
	    {"type": "Microsoft.Network/virtualNetworks", "apiVersion": "2023-04-01", "name": "after", "location": "eastus",
	     "dependsOn": ["w1"], "properties": {"addressSpace": {"addressPrefixes": ["10.0.0.0/16"]}}}
	  ]}`, nil))
	if err == nil {
		t.Fatal("deployment of an unsupported resource type succeeded")
	}

	var respErr *azcore.ResponseError
	if !errors.As(err, &respErr) || respErr.ErrorCode != "DeploymentFailed" {
		t.Fatalf("error = %v, want a DeploymentFailed response error", err)
	}

	got, gerr := e.deps.Get(e.ctx, testRG, "bad", nil)
	if gerr != nil {
		t.Fatalf("Get after failure: %v", gerr)
	}

	if *got.Properties.ProvisioningState != armresources.ProvisioningStateFailed {
		t.Fatalf("state = %s, want Failed", *got.Properties.ProvisioningState)
	}

	if got.Properties.Error == nil || *got.Properties.Error.Code != "DeploymentFailed" ||
		!strings.Contains(*got.Properties.Error.Message, "At least one resource deployment operation failed") ||
		len(got.Properties.Error.Details) != 1 {
		t.Fatalf("error = %+v, want DeploymentFailed with one detail", got.Properties.Error)
	}

	detail := got.Properties.Error.Details[0]
	if !strings.Contains(*detail.Target, "Microsoft.NotARealService/widgets/w1") || *detail.Code == "" || *detail.Message == "" {
		t.Errorf("detail = %+v", detail)
	}

	// The independent resource deployed; the dependent one was skipped.
	sa, _ := armstorage.NewAccountsClient(testSub, sdkconfig.AzureCredential(), e.opts)
	if _, err = sa.GetProperties(e.ctx, testRG, "okaccount1", nil); err != nil {
		t.Errorf("independent storage account was not created: %v", err)
	}

	vn, _ := armnetwork.NewVirtualNetworksClient(testSub, sdkconfig.AzureCredential(), e.opts)
	if _, err = vn.Get(e.ctx, testRG, "after", nil); err == nil {
		t.Errorf("a resource that depends on the failed one was created")
	}

	opsClient, _ := armresources.NewDeploymentOperationsClient(testSub, sdkconfig.AzureCredential(), e.opts)
	list := opsClient.NewListPager(testRG, "bad", nil)

	page, err := list.NextPage(e.ctx)
	if err != nil {
		t.Fatal(err)
	}

	states := map[string]string{}
	for _, op := range page.Value {
		states[*op.Properties.TargetResource.ResourceName] = *op.Properties.ProvisioningState
	}

	if len(states) != 2 || states["okaccount1"] != "Succeeded" || states["w1"] != "Failed" {
		t.Errorf("operation states = %v, want okaccount1 Succeeded and w1 Failed", states)
	}
}

func TestDeleteRemovesTheDeploymentButNotItsResources(t *testing.T) {
	e := newEnv(t)

	res, err := e.deploy(t, "app", incremental(storageVNetTemplate, map[string]any{"storagePrefix": "cemu"}))
	if err != nil {
		t.Fatal(err)
	}

	storageName := res.Properties.Outputs.(map[string]any)["storageName"].(map[string]any)["value"].(string) //nolint:errcheck,forcetypeassert // test

	del, err := e.deps.BeginDelete(e.ctx, testRG, "app", nil)
	if err != nil {
		t.Fatalf("BeginDelete: %v", err)
	}

	if _, err = del.PollUntilDone(e.ctx, pollFast); err != nil {
		t.Fatalf("delete poll: %v", err)
	}

	var respErr *azcore.ResponseError
	if _, err = e.deps.Get(e.ctx, testRG, "app", nil); !errors.As(err, &respErr) || respErr.StatusCode != http.StatusNotFound ||
		respErr.ErrorCode != "DeploymentNotFound" {
		t.Errorf("Get after delete = %v, want 404 DeploymentNotFound", err)
	}

	exists, _ := e.deps.CheckExistence(e.ctx, testRG, "app", nil)
	if exists.Success {
		t.Errorf("CheckExistence after delete = true")
	}

	sa, _ := armstorage.NewAccountsClient(testSub, sdkconfig.AzureCredential(), e.opts)
	if _, err = sa.GetProperties(e.ctx, testRG, storageName, nil); err != nil {
		t.Errorf("deleting the deployment deleted its storage account: %v", err)
	}

	// Deleting a deployment that does not exist is a no-op.
	again, err := e.deps.BeginDelete(e.ctx, testRG, "app", nil)
	if err != nil {
		t.Fatalf("second delete: %v", err)
	}

	if _, err = again.PollUntilDone(e.ctx, pollFast); err != nil {
		t.Errorf("second delete poll: %v", err)
	}
}

func TestValidate(t *testing.T) {
	e := newEnv(t)

	ok, err := e.deps.BeginValidate(e.ctx, testRG, "v1",
		armresources.Deployment{Properties: ptr(incremental(storageVNetTemplate, map[string]any{"storagePrefix": "cemu"}))}, nil)
	if err != nil {
		t.Fatalf("BeginValidate: %v", err)
	}

	res, err := ok.PollUntilDone(e.ctx, pollFast)
	if err != nil {
		t.Fatalf("validate poll: %v", err)
	}

	if res.Error != nil || len(res.Properties.ValidatedResources) != 2 {
		t.Errorf("validate result = %+v", res)
	}

	// Validate creates nothing.
	if _, err = e.deps.Get(e.ctx, testRG, "v1", nil); err == nil {
		t.Errorf("validate stored a deployment")
	}

	_, err = e.deps.BeginValidate(e.ctx, testRG, "v2",
		armresources.Deployment{Properties: ptr(incremental(storageVNetTemplate, map[string]any{"storagePrefix": "x"}))}, nil)

	var respErr *azcore.ResponseError
	if !errors.As(err, &respErr) || respErr.ErrorCode != "InvalidTemplateDeployment" || respErr.StatusCode != http.StatusBadRequest {
		t.Errorf("validate of an invalid deployment = %v, want 400 InvalidTemplateDeployment", err)
	}
}

func ptr[T any](v T) *T { return &v }

func TestInvalidRequestsAreRejected(t *testing.T) {
	e := newEnv(t)

	cases := map[string]struct {
		props    armresources.DeploymentProperties
		wantCode string
		wantHTTP int
	}{
		"template link": {
			props: armresources.DeploymentProperties{Mode: to.Ptr(armresources.DeploymentModeIncremental),
				TemplateLink: &armresources.TemplateLink{URI: to.Ptr("https://example.invalid/t.json")}},
			wantCode: "NotImplemented", wantHTTP: http.StatusNotImplemented,
		},
		"no template": {
			props:    armresources.DeploymentProperties{Mode: to.Ptr(armresources.DeploymentModeIncremental)},
			wantCode: "InvalidRequestContent", wantHTTP: http.StatusBadRequest,
		},
		"missing parameter": {
			props:    incremental(storageVNetTemplate, nil),
			wantCode: "InvalidTemplateDeployment", wantHTTP: http.StatusBadRequest,
		},
		"unknown parameter": {
			props:    incremental(storageVNetTemplate, map[string]any{"storagePrefix": "cemu", "bogus": "x"}),
			wantCode: "InvalidTemplateDeployment", wantHTTP: http.StatusBadRequest,
		},
		"parameter not allowed": {
			props:    incremental(storageVNetTemplate, map[string]any{"storagePrefix": "cemu", "sku": "Premium_ZRS"}),
			wantCode: "InvalidTemplateDeployment", wantHTTP: http.StatusBadRequest,
		},
		"object as a resource name": {
			props: incremental(`{"$schema":"s","contentVersion":"1","resources":[
				{"type":"Microsoft.Storage/storageAccounts","apiVersion":"2023-01-01","name":"[createObject('a','b')]"}]}`, nil),
			wantCode: "InvalidTemplateDeployment", wantHTTP: http.StatusBadRequest,
		},
		"bad expression": {
			props: incremental(`{"$schema":"s","contentVersion":"1","resources":[],
				"outputs":{"o":{"type":"string","value":"[nosuchfunction()]"}}}`, nil),
			wantCode: "DeploymentOutputEvaluationFailed", wantHTTP: 0,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := e.deploy(t, "inv", tc.props)

			var respErr *azcore.ResponseError
			if !errors.As(err, &respErr) {
				t.Fatalf("error = %v, want a response error", err)
			}

			if respErr.ErrorCode != tc.wantCode || (tc.wantHTTP != 0 && respErr.StatusCode != tc.wantHTTP) {
				t.Errorf("error = %d %s, want %d %s", respErr.StatusCode, respErr.ErrorCode, tc.wantHTTP, tc.wantCode)
			}
		})
	}

	if _, err := e.deps.Get(e.ctx, testRG, "inv", nil); err != nil {
		// the output-evaluation case stores a Failed deployment; the rest store nothing
		var respErr *azcore.ResponseError
		if !errors.As(err, &respErr) || respErr.StatusCode != http.StatusNotFound {
			t.Errorf("Get inv = %v", err)
		}
	}
}

func TestCopyLoopsConditionsAndNestedDeployment(t *testing.T) {
	e := newEnv(t)

	res, err := e.deploy(t, "loops", incremental(`{
	  "$schema": "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
	  "contentVersion": "1.0.0.0",
	  "parameters": {"count": {"type": "int", "defaultValue": 3}, "withVnet": {"type": "bool", "defaultValue": false}},
	  "resources": [
	    {"type": "Microsoft.Storage/storageAccounts", "apiVersion": "2023-01-01",
	     "name": "[concat('loopsa', copyIndex(1))]", "location": "eastus",
	     "sku": {"name": "Standard_LRS"}, "kind": "StorageV2", "properties": {},
	     "copy": {"name": "sa", "count": "[parameters('count')]"}},
	    {"condition": "[parameters('withVnet')]", "type": "Microsoft.Network/virtualNetworks", "apiVersion": "2023-04-01",
	     "name": "never", "location": "eastus", "properties": {"addressSpace": {"addressPrefixes": ["10.0.0.0/16"]}}},
	    {"type": "Microsoft.Resources/deployments", "apiVersion": "2022-09-01", "name": "inner",
	     "dependsOn": ["sa"],
	     "properties": {"mode": "Incremental", "expressionEvaluationOptions": {"scope": "inner"},
	       "parameters": {"vnetName": {"value": "[concat('vnet-', string(parameters('count')))]"}},
	       "template": {
	         "$schema": "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
	         "contentVersion": "1.0.0.0",
	         "parameters": {"vnetName": {"type": "string"}},
	         "resources": [{"type": "Microsoft.Network/virtualNetworks", "apiVersion": "2023-04-01",
	           "name": "[parameters('vnetName')]", "location": "eastus",
	           "properties": {"addressSpace": {"addressPrefixes": ["10.5.0.0/16"]}}}],
	         "outputs": {"made": {"type": "string", "value": "[parameters('vnetName')]"}}}}}
	  ],
	  "outputs": {"accounts": {"type": "array", "value": "[createArray('loopsa1','loopsa2','loopsa3')]"}}}`, nil))
	if err != nil {
		t.Fatalf("deploy: %v", err)
	}

	if len(res.Properties.OutputResources) != 4 {
		t.Errorf("outputResources = %d, want 3 storage accounts and the nested deployment", len(res.Properties.OutputResources))
	}

	sa, _ := armstorage.NewAccountsClient(testSub, sdkconfig.AzureCredential(), e.opts)
	for _, n := range []string{"loopsa1", "loopsa2", "loopsa3"} {
		if _, err = sa.GetProperties(e.ctx, testRG, n, nil); err != nil {
			t.Errorf("copy instance %s missing: %v", n, err)
		}
	}

	vn, _ := armnetwork.NewVirtualNetworksClient(testSub, sdkconfig.AzureCredential(), e.opts)
	if _, err = vn.Get(e.ctx, testRG, "never", nil); err == nil {
		t.Errorf("a resource whose condition is false was deployed")
	}

	if _, err = vn.Get(e.ctx, testRG, "vnet-3", nil); err != nil {
		t.Errorf("nested inner-scope deployment did not create its vnet: %v", err)
	}

	inner, err := e.deps.Get(e.ctx, testRG, "inner", nil)
	if err != nil {
		t.Fatalf("nested deployment is not readable: %v", err)
	}

	if *inner.Properties.ProvisioningState != armresources.ProvisioningStateSucceeded {
		t.Errorf("nested deployment state = %s", *inner.Properties.ProvisioningState)
	}
}

func TestNestedDeploymentFailurePropagates(t *testing.T) {
	e := newEnv(t)

	_, err := e.deploy(t, "outer", incremental(`{
	  "$schema": "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
	  "contentVersion": "1.0.0.0",
	  "resources": [
	    {"type": "Microsoft.Resources/deployments", "apiVersion": "2022-09-01", "name": "inner",
	     "properties": {"mode": "Incremental", "template": {
	       "$schema": "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
	       "contentVersion": "1.0.0.0",
	       "resources": [{"type": "Microsoft.NotARealService/widgets", "apiVersion": "1", "name": "w", "properties": {}}]}}}]}`, nil))
	if err == nil {
		t.Fatal("outer deployment succeeded although its nested deployment failed")
	}

	got, gerr := e.deps.Get(e.ctx, testRG, "outer", nil)
	if gerr != nil || *got.Properties.ProvisioningState != armresources.ProvisioningStateFailed {
		t.Errorf("outer = %+v, %v, want Failed", got.Properties, gerr)
	}
}

func TestWhatIf(t *testing.T) {
	e := newEnv(t)

	props := incremental(storageVNetTemplate, map[string]any{"storagePrefix": "cemu"})

	before, err := e.whatIf(t, props)
	if err != nil {
		t.Fatalf("whatIf: %v", err)
	}

	if len(before.Properties.Changes) != 2 {
		t.Fatalf("changes = %d, want 2", len(before.Properties.Changes))
	}

	for _, c := range before.Properties.Changes {
		if *c.ChangeType != armresources.ChangeTypeCreate {
			t.Errorf("before deploy: %s is %s, want Create", *c.ResourceID, *c.ChangeType)
		}
	}

	if _, err = e.deploy(t, "wi", props); err != nil {
		t.Fatal(err)
	}

	after, err := e.whatIf(t, props)
	if err != nil {
		t.Fatalf("whatIf after deploy: %v", err)
	}

	// The same template again changes nothing but the storage account's
	// deployedBy tag, which reads deployment().name ("wi" then "preview").
	for _, c := range after.Properties.Changes {
		want := armresources.ChangeTypeNoChange
		if strings.Contains(*c.ResourceID, "storageAccounts") {
			want = armresources.ChangeTypeModify

			if len(c.Delta) != 1 || *c.Delta[0].Path != "tags.deployedBy" {
				t.Errorf("storage delta = %+v, want only tags.deployedBy", c.Delta)
			}
		}

		if *c.ChangeType != want {
			t.Errorf("after deploy: %s is %s, want %s", *c.ResourceID, *c.ChangeType, want)
		}
	}
}

func (e *env) whatIf(t *testing.T, props armresources.DeploymentProperties) (armresources.WhatIfOperationResult, error) {
	t.Helper()

	poller, err := e.deps.BeginWhatIf(e.ctx, testRG, "preview", armresources.DeploymentWhatIf{
		Properties: &armresources.DeploymentWhatIfProperties{Mode: props.Mode, Template: props.Template, Parameters: props.Parameters},
	}, nil)
	if err != nil {
		return armresources.WhatIfOperationResult{}, err
	}

	res, err := poller.PollUntilDone(e.ctx, pollFast)

	return res.WhatIfOperationResult, err
}

func TestCancelOfFinishedDeploymentIsRefused(t *testing.T) {
	e := newEnv(t)

	if _, err := e.deploy(t, "done", incremental(`{"$schema":"s","contentVersion":"1","resources":[]}`, nil)); err != nil {
		t.Fatal(err)
	}

	_, err := e.deps.Cancel(e.ctx, testRG, "done", nil)

	var respErr *azcore.ResponseError
	if !errors.As(err, &respErr) || respErr.ErrorCode != "DeploymentCannotBeCancelled" || respErr.StatusCode != http.StatusConflict {
		t.Errorf("Cancel = %v, want 409 DeploymentCannotBeCancelled", err)
	}

	_, err = e.deps.Cancel(e.ctx, testRG, "ghost", nil)
	if !errors.As(err, &respErr) || respErr.StatusCode != http.StatusNotFound {
		t.Errorf("Cancel of a missing deployment = %v, want 404", err)
	}
}

func TestDeletingTheResourceGroupDropsItsDeployments(t *testing.T) {
	e := newEnv(t)

	if _, err := e.deploy(t, "app", incremental(storageVNetTemplate, map[string]any{"storagePrefix": "cemu"})); err != nil {
		t.Fatal(err)
	}

	rgs, _ := armresources.NewResourceGroupsClient(testSub, sdkconfig.AzureCredential(), e.opts)

	del, err := rgs.BeginDelete(e.ctx, testRG, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err = del.PollUntilDone(e.ctx, pollFast); err != nil {
		t.Fatal(err)
	}

	if _, err = rgs.CreateOrUpdate(e.ctx, testRG, armresources.ResourceGroup{Location: to.Ptr("eastus")}, nil); err != nil {
		t.Fatal(err)
	}

	pager := e.deps.NewListByResourceGroupPager(testRG, nil)

	page, err := pager.NextPage(e.ctx)
	if err != nil || len(page.Value) != 0 {
		t.Errorf("deployments after group delete and recreate = %d, %v, want none", len(page.Value), err)
	}
}

func TestDeploymentIntoMissingResourceGroupIs404(t *testing.T) {
	e := newEnv(t)

	poller, err := e.deps.BeginCreateOrUpdate(e.ctx, "no-such-rg", "d", armresources.Deployment{
		Properties: ptr(incremental(`{"$schema":"s","contentVersion":"1","resources":[]}`, nil)),
	}, nil)

	var respErr *azcore.ResponseError
	if err == nil {
		_, err = poller.PollUntilDone(e.ctx, pollFast)
	}

	if !errors.As(err, &respErr) || respErr.StatusCode != http.StatusNotFound || respErr.ErrorCode != "ResourceGroupNotFound" {
		t.Errorf("deploy into a missing group = %v, want 404 ResourceGroupNotFound", err)
	}
}

func TestReferenceToLaterResourceIsAnImplicitDependency(t *testing.T) {
	e := newEnv(t)

	_, err := e.deploy(t, "implicit", incremental(`{
	  "$schema": "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
	  "contentVersion": "1.0.0.0",
	  "resources": [
	    {"type": "Microsoft.Network/virtualNetworks", "apiVersion": "2023-04-01", "name": "tagged", "location": "eastus",
	     "tags": {"blob": "[reference('sa1000x').primaryEndpoints.blob]"},
	     "properties": {"addressSpace": {"addressPrefixes": ["10.0.0.0/16"]}}},
	    {"type": "Microsoft.Storage/storageAccounts", "apiVersion": "2023-01-01", "name": "sa1000x", "location": "eastus",
	     "sku": {"name": "Standard_LRS"}, "kind": "StorageV2", "properties": {}}
	  ]}`, nil))
	if err != nil {
		t.Fatalf("deploy: %v", err)
	}

	vn, _ := armnetwork.NewVirtualNetworksClient(testSub, sdkconfig.AzureCredential(), e.opts)

	got, err := vn.Get(e.ctx, testRG, "tagged", nil)
	if err != nil || !strings.Contains(*got.Tags["blob"], "sa1000x") {
		t.Errorf("vnet = %+v, %v, want its blob tag filled from the storage account", got.Tags, err)
	}
}

const providersTemplate = `{
  "$schema": "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
  "contentVersion": "1.0.0.0",
  "resources": [],
  "outputs": {
    "computeApiVersion": {"type": "string", "value": "[providers('Microsoft.Compute','virtualMachineScaleSets').apiVersions[0]]"},
    "computeNamespace": {"type": "string", "value": "[providers('Microsoft.Compute').namespace]"},
    "computeTypeCount": {"type": "int", "value": "[length(providers('Microsoft.Compute').resourceTypes)]"}
  }
}`

func TestDeployProvidersFunction(t *testing.T) {
	e := newEnv(t)

	res, err := e.deploy(t, "providers", incremental(providersTemplate, nil))
	if err != nil {
		t.Fatalf("deploy: %v", err)
	}

	outs, ok := res.Properties.Outputs.(map[string]any)
	if !ok {
		t.Fatalf("outputs = %T %v", res.Properties.Outputs, res.Properties.Outputs)
	}

	apiVersion := outs["computeApiVersion"].(map[string]any)["value"].(string) //nolint:errcheck,forcetypeassert // test
	if !strings.HasPrefix(apiVersion, "20") {
		t.Errorf("computeApiVersion = %q, want a dated api-version", apiVersion)
	}

	if got := outs["computeNamespace"].(map[string]any)["value"]; got != "Microsoft.Compute" { //nolint:errcheck,forcetypeassert // test
		t.Errorf("computeNamespace = %v", got)
	}

	if got, _ := outs["computeTypeCount"].(map[string]any)["value"].(float64); got < 1 { //nolint:errcheck,forcetypeassert // test
		t.Errorf("computeTypeCount = %v, want at least one type", got)
	}

	if _, err = e.deploy(t, "providers-bad", incremental(`{
      "$schema": "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
      "contentVersion": "1.0.0.0",
      "resources": [],
      "outputs": {"x": {"type": "string", "value": "[providers('Microsoft.Nope','things').apiVersions[0]]"}}
    }`, nil)); err == nil {
		t.Error("providers() for an unknown namespace should fail the deployment")
	}
}

func TestDeployNewTemplateFunctionsAndListKeys(t *testing.T) {
	e := newEnv(t)

	tpl := `{
	  "$schema": "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
	  "contentVersion": "1.0.0.0",
	  "resources": [
	    {
	      "type": "Microsoft.Storage/storageAccounts",
	      "apiVersion": "2023-01-01",
	      "name": "stfuncs1234",
	      "location": "eastus",
	      "kind": "StorageV2",
	      "sku": {"name": "Standard_LRS"}
	    }
	  ],
	  "outputs": {
	    "u": {"type": "string", "value": "[uri('https://a/','b')]"},
	    "env": {"type": "string", "value": "[environment().name]"},
	    "cidr": {"type": "string", "value": "[cidrSubnet('10.10.0.0/16',24,2)]"},
	    "filtered": {"type": "array", "value": "[filter(createArray(1,2,3,4),lambda('n',greater(lambdaVariables('n'),2)))]"},
	    "key": {"type": "string", "value": "[listKeys(resourceId('Microsoft.Storage/storageAccounts','stfuncs1234'),'2023-01-01').keys[0].value]"}
	  }
	}`

	res, err := e.deploy(t, "newfuncs", incremental(tpl, nil))
	if err != nil {
		t.Fatalf("deploy: %v", err)
	}

	outs, ok := res.Properties.Outputs.(map[string]any)
	if !ok {
		t.Fatalf("outputs = %T %v", res.Properties.Outputs, res.Properties.Outputs)
	}

	if got := outs["u"].(map[string]any)["value"]; got != "https://a/b" { //nolint:errcheck,forcetypeassert // test
		t.Errorf("u = %v, want https://a/b", got)
	}

	if got := outs["env"].(map[string]any)["value"]; got != "AzureCloud" { //nolint:errcheck,forcetypeassert // test
		t.Errorf("env = %v, want AzureCloud", got)
	}

	if got := outs["cidr"].(map[string]any)["value"]; got != "10.10.2.0/24" { //nolint:errcheck,forcetypeassert // test
		t.Errorf("cidr = %v, want 10.10.2.0/24", got)
	}

	if got := outs["filtered"].(map[string]any)["value"]; !reflect.DeepEqual(got, []any{float64(3), float64(4)}) { //nolint:errcheck,forcetypeassert // test
		t.Errorf("filtered = %#v, want [3 4]", got)
	}

	if key, _ := outs["key"].(map[string]any)["value"].(string); key == "" { //nolint:errcheck,forcetypeassert // test
		t.Errorf("key is empty, outputs = %v", outs["key"])
	}

	refRes, err := e.deploy(t, "references-copy", incremental(`{
	  "$schema": "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
	  "contentVersion": "1.0.0.0",
	  "resources": [
	    {
	      "type": "Microsoft.Storage/storageAccounts",
	      "apiVersion": "2023-01-01",
	      "name": "[concat('stref',copyIndex())]",
	      "location": "eastus",
	      "kind": "StorageV2",
	      "sku": {"name": "Standard_LRS"},
	      "copy": {"name": "stCopy", "count": 2}
	    }
	  ],
	  "outputs": {
	    "count": {"type": "int", "value": "[length(references('stCopy'))]"}
	  }
	}`, nil))
	if err != nil {
		t.Fatalf("deploy references-copy: %v", err)
	}

	refOuts, ok := refRes.Properties.Outputs.(map[string]any)
	if !ok {
		t.Fatalf("references-copy outputs = %T %v", refRes.Properties.Outputs, refRes.Properties.Outputs)
	}

	if got := refOuts["count"].(map[string]any)["value"]; got != float64(2) { //nolint:errcheck,forcetypeassert // test
		t.Errorf("references-copy count = %#v, want 2", got)
	}

	emptyRefRes, err := e.deploy(t, "references-empty", incremental(`{
	  "$schema": "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
	  "contentVersion": "1.0.0.0",
	  "resources": [
	    {
	      "type": "Microsoft.Storage/storageAccounts",
	      "apiVersion": "2023-01-01",
	      "name": "[concat('stzero',copyIndex())]",
	      "location": "eastus",
	      "kind": "StorageV2",
	      "sku": {"name": "Standard_LRS"},
	      "copy": {"name": "zeroCopy", "count": 0}
	    },
	    {
	      "type": "Microsoft.Storage/storageAccounts",
	      "apiVersion": "2023-01-01",
	      "name": "[concat('stskip',copyIndex())]",
	      "location": "eastus",
	      "kind": "StorageV2",
	      "sku": {"name": "Standard_LRS"},
	      "condition": false,
	      "copy": {"name": "skipCopy", "count": 2}
	    }
	  ],
	  "outputs": {
	    "zero": {"type": "array", "value": "[references('zeroCopy')]"},
	    "skip": {"type": "array", "value": "[references('skipCopy')]"}
	  }
	}`, nil))
	if err != nil {
		t.Fatalf("deploy references-empty: %v", err)
	}

	emptyOuts, ok := emptyRefRes.Properties.Outputs.(map[string]any)
	if !ok {
		t.Fatalf("references-empty outputs = %T %v", emptyRefRes.Properties.Outputs, emptyRefRes.Properties.Outputs)
	}

	for _, name := range []string{"zero", "skip"} {
		entry, hasKey := emptyOuts[name].(map[string]any)
		if !hasKey {
			t.Fatalf("references-empty output %q missing or wrong type: %#v", name, emptyOuts[name])
		}

		if got := entry["value"]; !reflect.DeepEqual(got, []any{}) {
			t.Errorf("references-empty %s = %#v, want []", name, got)
		}
	}
}

func TestDeployerUsesAuthenticatedPrincipal(t *testing.T) {
	p := cloudemu.NewAzure(config.WithAzureSubscriptions(testSub))
	srv := azureserver.New(azureserver.DriversFrom(p))
	wrapped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := authctx.WithAzurePrincipal(r.Context(), authctx.AzurePrincipal{ObjectID: "oid-123"})
		srv.ServeHTTP(w, r.WithContext(ctx))
	})

	ts := httptest.NewTLSServer(wrapped)
	t.Cleanup(ts.Close)

	e := newEnvWithServer(t, ts)
	res, err := e.deploy(t, "deployer-oid", incremental(`{
	  "$schema": "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
	  "contentVersion": "1.0.0.0",
	  "resources": [],
	  "outputs": {
	    "oid": {"type": "string", "value": "[deployer().objectId]"}
	  }
	}`, nil))
	if err != nil {
		t.Fatalf("deploy deployer-oid: %v", err)
	}

	outs, ok := res.Properties.Outputs.(map[string]any)
	if !ok {
		t.Fatalf("outputs = %T %v", res.Properties.Outputs, res.Properties.Outputs)
	}

	if got := outs["oid"].(map[string]any)["value"]; got != "oid-123" { //nolint:errcheck,forcetypeassert // test
		t.Errorf("deployer().objectId = %#v, want oid-123", got)
	}
}

func TestTemplateFunctionRegressionsSDK(t *testing.T) {
	e := newEnv(t)

	res, err := e.deploy(t, "fn-regressions", incremental(`{
	  "$schema": "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
	  "contentVersion": "1.0.0.0",
	  "resources": [
	    {
	      "type": "Microsoft.Web/sites",
	      "apiVersion": "2023-12-01",
	      "name": "app1",
	      "location": "eastus",
	      "kind": "functionapp",
	      "properties": {
	        "siteConfig": {
	          "linuxFxVersion": "Node|20",
	          "appSettings": [{"name": "ENV", "value": "prod"}]
	        }
	      }
	    }
	  ],
	  "outputs": {
	    "zonesWestUS2": {"type": "array", "value": "[pickZones('Microsoft.Compute','virtualMachines','westus2')]"},
	    "zonesCdn": {"type": "array", "value": "[pickZones('Microsoft.Cdn','profiles','westus2')]"},
	    "zonesWestUS": {"type": "array", "value": "[pickZones('Microsoft.Compute','virtualMachines','westus')]"},
	    "uriScripts": {"type": "string", "value": "[uri('https://example.com/templates/','/scripts:v1.sh')]"},
	    "uriDigits": {"type": "string", "value": "[uri('https://example.com/templates/','/2027:release.sh')]"},
	    "flat": {"type": "array", "value": "[flatten(createArray(createArray(1,2),createArray(3,4)))]"},
	    "intersectBig": {"type": "array", "value": "[intersection(createArray(9007199254740992),createArray(9007199254740993))]"},
	    "appEnv": {"type": "string", "value": "[list(resourceId('Microsoft.Web/sites/config','app1','appsettings'),'2023-12-01').properties.ENV]"}
	  }
	}`, nil))
	if err != nil {
		t.Fatalf("deploy fn-regressions: %v", err)
	}

	outs, ok := res.Properties.Outputs.(map[string]any)
	if !ok {
		t.Fatalf("outputs = %T %v", res.Properties.Outputs, res.Properties.Outputs)
	}

	for name, want := range map[string]any{
		"zonesWestUS2": []any{"1"},
		"zonesCdn":     []any{},
		"zonesWestUS":  []any{},
		"uriScripts":   "https://example.com/templates/scripts:v1.sh",
		"uriDigits":    "https://example.com/templates/2027:release.sh",
		"flat":         []any{float64(1), float64(2), float64(3), float64(4)},
		"intersectBig": []any{},
		"appEnv":       "prod",
	} {
		entry, hasKey := outs[name].(map[string]any)
		if !hasKey {
			t.Fatalf("output %q missing or wrong type: %#v", name, outs[name])
		}

		if got := entry["value"]; !reflect.DeepEqual(got, want) {
			t.Errorf("output %s = %#v, want %#v", name, got, want)
		}
	}

	for name, expr := range map[string]string{
		"flatten-mixed": "[flatten(createArray(createArray(1,2),3))]",
		"cidrhost-31":   "[cidrHost('10.0.0.0/31',0)]",
		"cidrhost-32":   "[cidrHost('10.0.0.0/32',0)]",
	} {
		t.Run(name, func(t *testing.T) {
			_, derr := e.deploy(t, name, incremental(`{
			  "$schema": "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
			  "contentVersion": "1.0.0.0",
			  "resources": [],
			  "outputs": {"bad": {"type": "array", "value": "`+expr+`"}}
			}`, nil))
			if derr == nil {
				t.Errorf("%s should fail deployment", expr)
			}
		})
	}
}
