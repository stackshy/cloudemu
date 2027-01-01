package deployments_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/storage/armstorage"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

const subRG = "rg-from-sub"

const subTemplate = `{
  "$schema": "https://schema.management.azure.com/schemas/2018-05-01/subscriptionDeploymentTemplate.json#",
  "contentVersion": "1.0.0.0",
  "parameters": {"rgName": {"type": "string", "defaultValue": "rg-from-sub"}},
  "resources": [
    {"type": "Microsoft.Resources/resourceGroups", "apiVersion": "2021-04-01",
     "name": "[parameters('rgName')]", "location": "eastus", "tags": {"made": "by-sub"}},
    {"type": "Microsoft.Resources/deployments", "apiVersion": "2022-09-01", "name": "inner",
     "resourceGroup": "[parameters('rgName')]",
     "dependsOn": ["[resourceId('Microsoft.Resources/resourceGroups', parameters('rgName'))]"],
     "properties": {"mode": "Incremental", "expressionEvaluationOptions": {"scope": "inner"},
       "template": {
         "$schema": "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
         "contentVersion": "1.0.0.0",
         "resources": [{"type": "Microsoft.Storage/storageAccounts", "apiVersion": "2023-01-01",
           "name": "subscopesa1", "location": "eastus", "sku": {"name": "Standard_LRS"}, "kind": "StorageV2", "properties": {}}],
         "outputs": {"made": {"type": "string", "value": "subscopesa1"}}}}}
  ],
  "outputs": {
    "group": {"type": "string", "value": "[resourceId('Microsoft.Resources/resourceGroups', parameters('rgName'))]"},
    "where": {"type": "string", "value": "[deployment().location]"}
  }
}`

func (e *env) subDeploy(t *testing.T, name, location, template string) (armresources.DeploymentsClientCreateOrUpdateAtSubscriptionScopeResponse, error) {
	t.Helper()

	props := incremental(template, nil)
	dep := armresources.Deployment{Properties: &props}

	if location != "" {
		dep.Location = to.Ptr(location)
	}

	poller, err := e.deps.BeginCreateOrUpdateAtSubscriptionScope(e.ctx, name, dep, nil)
	if err != nil {
		return armresources.DeploymentsClientCreateOrUpdateAtSubscriptionScopeResponse{}, err
	}

	return poller.PollUntilDone(e.ctx, pollFast)
}

func (e *env) raw(t *testing.T, method, path string, body string) (int, string) {
	t.Helper()

	req, err := http.NewRequestWithContext(e.ctx, method, e.ts.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := e.ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	b, _ := io.ReadAll(resp.Body)

	return resp.StatusCode, string(b)
}

func TestSubscriptionScopeDeployCreatesGroupAndNestedDeployment(t *testing.T) {
	e := newEnv(t)

	res, err := e.subDeploy(t, "sub1", "westus2", subTemplate)
	if err != nil {
		t.Fatalf("deploy: %v", err)
	}

	if got := *res.Properties.ProvisioningState; got != armresources.ProvisioningStateSucceeded {
		t.Fatalf("state = %s", got)
	}

	if res.Location == nil || *res.Location != "westus2" {
		t.Errorf("location = %v", res.Location)
	}

	wantID := "/subscriptions/" + testSub + "/providers/Microsoft.Resources/deployments/sub1"
	if *res.ID != wantID {
		t.Errorf("id = %s, want %s", *res.ID, wantID)
	}

	out := res.Properties.Outputs.(map[string]any)
	if v := out["where"].(map[string]any)["value"]; v != "westus2" {
		t.Errorf("deployment().location = %v", v)
	}

	if v := out["group"].(map[string]any)["value"]; v != "/subscriptions/"+testSub+"/resourceGroups/"+subRG {
		t.Errorf("group id output = %v", v)
	}

	rgs, _ := armresources.NewResourceGroupsClient(testSub, sdkconfig.AzureCredential(), e.opts)
	g, err := rgs.Get(e.ctx, subRG, nil)
	if err != nil || *g.Tags["made"] != "by-sub" {
		t.Fatalf("resource group not created: %v", err)
	}

	sa, _ := armstorage.NewAccountsClient(testSub, sdkconfig.AzureCredential(), e.opts)
	if _, err = sa.GetProperties(e.ctx, subRG, "subscopesa1", nil); err != nil {
		t.Errorf("nested deployment did not create the account: %v", err)
	}

	inner, err := e.deps.Get(e.ctx, subRG, "inner", nil)
	if err != nil || *inner.Properties.ProvisioningState != armresources.ProvisioningStateSucceeded {
		t.Errorf("nested resource-group deployment: %v", err)
	}
}

func TestSubscriptionScopeLifecycle(t *testing.T) {
	e := newEnv(t)

	if _, err := e.subDeploy(t, "life", "eastus", subTemplate); err != nil {
		t.Fatal(err)
	}

	ex, err := e.deps.CheckExistenceAtSubscriptionScope(e.ctx, "life", nil)
	if err != nil || !ex.Success {
		t.Errorf("exists = %v, %v", ex.Success, err)
	}

	got, err := e.deps.GetAtSubscriptionScope(e.ctx, "life", nil)
	if err != nil || *got.Name != "life" || *got.Type != "Microsoft.Resources/deployments" {
		t.Fatalf("get: %v", err)
	}

	pager := e.deps.NewListAtSubscriptionScopePager(nil)
	n := 0

	for pager.More() {
		pg, perr := pager.NextPage(e.ctx)
		if perr != nil {
			t.Fatal(perr)
		}

		n += len(pg.Value)
	}

	if n != 1 {
		t.Errorf("list = %d, want 1", n)
	}

	opPager := armOps(e)
	if len(opPager) != 2 {
		t.Errorf("operations = %d, want the resource group and the nested deployment", len(opPager))
	}

	exp, err := e.deps.ExportTemplateAtSubscriptionScope(e.ctx, "life", nil)
	if err != nil || exp.Template == nil {
		t.Errorf("export: %v", err)
	}

	if _, err = e.deps.CancelAtSubscriptionScope(e.ctx, "life", nil); err == nil {
		t.Errorf("cancel of a finished deployment succeeded")
	}

	del, err := e.deps.BeginDeleteAtSubscriptionScope(e.ctx, "life", nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err = del.PollUntilDone(e.ctx, pollFast); err != nil {
		t.Fatalf("delete poll: %v", err)
	}

	if ex, _ = e.deps.CheckExistenceAtSubscriptionScope(e.ctx, "life", nil); ex.Success {
		t.Errorf("deployment still exists after delete")
	}

	rgs, _ := armresources.NewResourceGroupsClient(testSub, sdkconfig.AzureCredential(), e.opts)
	if _, err = rgs.Get(e.ctx, subRG, nil); err != nil {
		t.Errorf("deleting a deployment removed its resource group: %v", err)
	}
}

func armOps(e *env) []*armresources.DeploymentOperation {
	c, _ := armresources.NewDeploymentOperationsClient(testSub, sdkconfig.AzureCredential(), e.opts)
	pg := c.NewListAtSubscriptionScopePager("life", nil)

	var all []*armresources.DeploymentOperation

	for pg.More() {
		p, err := pg.NextPage(e.ctx)
		if err != nil {
			return nil
		}

		all = append(all, p.Value...)
	}

	return all
}

func TestSubscriptionScopeLocationRules(t *testing.T) {
	e := newEnv(t)

	if _, err := e.subDeploy(t, "loc", "", subTemplate); err == nil || !strings.Contains(err.Error(), "location") {
		t.Errorf("missing location: %v", err)
	}

	if _, err := e.subDeploy(t, "loc", "nowhere", subTemplate); err == nil || !strings.Contains(err.Error(), "LocationNotAvailable") {
		t.Errorf("unknown region: %v", err)
	}

	if _, err := e.subDeploy(t, "loc", "eastus", subTemplate); err != nil {
		t.Fatal(err)
	}

	if _, err := e.subDeploy(t, "loc", "eastus", subTemplate); err != nil {
		t.Errorf("redeploy in the same location: %v", err)
	}

	if _, err := e.subDeploy(t, "loc", "westus", subTemplate); err == nil || !strings.Contains(err.Error(), "InvalidDeploymentLocation") {
		t.Errorf("different location for a used name: %v", err)
	}
}

func TestSubscriptionScopeValidateAndWhatIf(t *testing.T) {
	e := newEnv(t)

	props := incremental(subTemplate, nil)
	dep := armresources.Deployment{Location: to.Ptr("eastus"), Properties: &props}

	vp, err := e.deps.BeginValidateAtSubscriptionScope(e.ctx, "chk", dep, nil)
	if err != nil {
		t.Fatalf("validate: %v", err)
	}

	vr, err := vp.PollUntilDone(e.ctx, pollFast)
	if err != nil || len(vr.Properties.ValidatedResources) != 2 {
		t.Fatalf("validate result: %v", err)
	}

	bad := incremental(`{"$schema":"https://schema.management.azure.com/schemas/2018-05-01/subscriptionDeploymentTemplate.json#",
	  "contentVersion":"1.0.0.0","resources":[{"type":"Microsoft.Resources/resourceGroups","apiVersion":"2021-04-01","name":"[bogus()]","location":"eastus"}]}`, nil)
	if _, err = e.deps.BeginValidateAtSubscriptionScope(e.ctx, "chk", armresources.Deployment{Location: to.Ptr("eastus"), Properties: &bad}, nil); err == nil {
		t.Errorf("validate of an invalid template succeeded")
	}

	preview := func() string {
		wp, werr := e.deps.BeginWhatIfAtSubscriptionScope(e.ctx, "chk", armresources.DeploymentWhatIf{
			Location:   to.Ptr("eastus"),
			Properties: &armresources.DeploymentWhatIfProperties{Mode: props.Mode, Template: props.Template},
		}, nil)
		if werr != nil {
			t.Fatalf("whatIf: %v", werr)
		}

		wr, werr := wp.PollUntilDone(e.ctx, pollFast)
		if werr != nil {
			t.Fatalf("whatIf poll: %v", werr)
		}

		return string(*wr.Properties.Changes[0].ChangeType)
	}

	if got := preview(); got != "Create" {
		t.Errorf("first whatIf = %s", got)
	}

	if _, err = e.subDeploy(t, "real", "eastus", subTemplate); err != nil {
		t.Fatal(err)
	}

	if got := preview(); got != "NoChange" {
		t.Errorf("whatIf after deploy = %s", got)
	}
}

func TestSubscriptionScopeRejectsResourceGroupTypesWithoutGroup(t *testing.T) {
	e := newEnv(t)

	tpl := `{"$schema":"https://schema.management.azure.com/schemas/2018-05-01/subscriptionDeploymentTemplate.json#",
	  "contentVersion":"1.0.0.0","resources":[{"type":"Microsoft.Storage/storageAccounts","apiVersion":"2023-01-01",
	  "name":"nogroupsa","location":"eastus","sku":{"name":"Standard_LRS"},"kind":"StorageV2","properties":{}}]}`

	if _, err := e.subDeploy(t, "nogroup", "eastus", tpl); err == nil || !strings.Contains(err.Error(), "InvalidTemplateDeployment") {
		t.Errorf("storage account at subscription scope: %v", err)
	}

	// resourceGroup() has no current group at subscription scope.
	rgFn := `{"$schema":"https://schema.management.azure.com/schemas/2018-05-01/subscriptionDeploymentTemplate.json#",
	  "contentVersion":"1.0.0.0","resources":[],"outputs":{"x":{"type":"string","value":"[resourceGroup().name]"}}}`
	if _, err := e.subDeploy(t, "rgfn", "eastus", rgFn); err == nil {
		t.Errorf("resourceGroup() at subscription scope was accepted")
	}
}

func TestSubscriptionScopeNestedDeploymentWithSubscriptionID(t *testing.T) {
	e := newEnv(t)

	tpl := strings.Replace(subTemplate, `"resourceGroup": "[parameters('rgName')]",`,
		`"subscriptionId": "`+testSub+`", "resourceGroup": "[parameters('rgName')]",`, 1)
	if _, err := e.subDeploy(t, "withsub", "eastus", tpl); err != nil {
		t.Fatalf("explicit subscriptionId: %v", err)
	}

	other := strings.Replace(subTemplate, `"resourceGroup": "[parameters('rgName')]",`,
		`"subscriptionId": "00000000-0000-0000-0000-0000000000ee", "resourceGroup": "[parameters('rgName')]",`, 1)

	res, err := e.subDeploy(t, "othersub", "eastus", other)
	if err == nil && *res.Properties.ProvisioningState == armresources.ProvisioningStateSucceeded {
		t.Errorf("a nested deployment into a resource group of another subscription succeeded")
	}
}

func TestScopesAreIsolatedOverHTTP(t *testing.T) {
	e := newEnv(t)

	if _, err := e.subDeploy(t, "same", "eastus", subTemplate); err != nil {
		t.Fatal(err)
	}

	rgTpl := `{"$schema":"https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
	  "contentVersion":"1.0.0.0","resources":[]}`
	if _, err := e.deploy(t, "same", incremental(rgTpl, nil)); err != nil {
		t.Fatal(err)
	}

	names := func(path string) []string {
		code, body := e.raw(t, http.MethodGet, path+"?api-version=2021-04-01", "")
		if code != http.StatusOK {
			t.Fatalf("GET %s = %d %s", path, code, body)
		}

		var out struct {
			Value []struct {
				ID string `json:"id"`
			} `json:"value"`
		}

		_ = json.Unmarshal([]byte(body), &out)

		ids := make([]string, 0, len(out.Value))
		for _, v := range out.Value {
			ids = append(ids, v.ID)
		}

		return ids
	}

	sub := names("/subscriptions/" + testSub + "/providers/Microsoft.Resources/deployments")
	if len(sub) != 1 || strings.Contains(strings.ToLower(sub[0]), "resourcegroups") {
		t.Errorf("subscription list = %v", sub)
	}

	rg := names("/subscriptions/" + testSub + "/resourcegroups/" + testRG + "/providers/Microsoft.Resources/deployments")
	if len(rg) != 1 || !strings.Contains(rg[0], "/resourceGroups/"+testRG+"/") {
		t.Errorf("resource-group list = %v", rg)
	}

	del, err := e.deps.BeginDeleteAtSubscriptionScope(e.ctx, "same", nil)
	if err != nil {
		t.Fatal(err)
	}

	_, _ = del.PollUntilDone(e.ctx, pollFast)

	if _, err = e.deps.Get(e.ctx, testRG, "same", nil); err != nil {
		t.Errorf("deleting the subscription deployment removed the resource-group one: %v", err)
	}
}

func TestSubscriptionScopeURLsNeverContainEmptyGroup(t *testing.T) {
	e := newEnv(t)
	base := "/subscriptions/" + testSub + "/providers/Microsoft.Resources/deployments/urls"

	body := `{"location":"eastus","properties":{"mode":"Incremental","template":` + subTemplate + `}}`

	for _, tc := range []struct{ method, path, hdr string }{
		{http.MethodPut, base, "Azure-AsyncOperation"},
		{http.MethodPost, base + "/whatIf", "Location"},
		{http.MethodDelete, base, "Location"},
	} {
		req, _ := http.NewRequestWithContext(e.ctx, tc.method, e.ts.URL+tc.path+"?api-version=2021-04-01", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")

		resp, err := e.ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}

		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()

		h := resp.Header.Get(tc.hdr)
		if h == "" {
			t.Fatalf("%s %s: no %s header (status %d: %s)", tc.method, tc.path, tc.hdr, resp.StatusCode, raw)
		}

		if strings.Contains(strings.ToLower(h), "resourcegroups//") || strings.Contains(strings.ToLower(h), "resourcegroups/providers") {
			t.Errorf("%s header has an empty resource group: %s", tc.hdr, h)
		}

		poll, err := http.NewRequestWithContext(e.ctx, http.MethodGet, h, nil)
		if err != nil {
			t.Fatal(err)
		}

		pr, err := e.ts.Client().Do(poll)
		if err != nil {
			t.Fatal(err)
		}

		pr.Body.Close()

		if pr.StatusCode != http.StatusOK {
			t.Errorf("poll %s = %d", h, pr.StatusCode)
		}
	}
}

// az CLI splices the template into the body as a bare `template:` key (real ARM
// parses that leniently), at both scopes.
func TestAzCLIUnquotedTemplateKeyIsAccepted(t *testing.T) {
	e := newEnv(t)
	tpl := `{"$schema":"https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",` +
		`"contentVersion":"1.0.0.0","resources":[]}`

	body := `{"properties": {"parameters": {}, "mode": "Incremental", template:` + tpl + `}}`

	code, out := e.raw(t, http.MethodPost, "/subscriptions/"+testSub+"/resourcegroups/"+testRG+
		"/providers/Microsoft.Resources/deployments/az1/validate?api-version=2025-04-01", body)
	if code != http.StatusOK {
		t.Errorf("group validate = %d %s", code, out)
	}

	subBody := `{"location": "eastus", "properties": {"mode": "Incremental", template:` + tpl + `}}`

	code, out = e.raw(t, http.MethodPost, "/subscriptions/"+testSub+
		"/providers/Microsoft.Resources/deployments/az1/validate?api-version=2025-04-01", subBody)
	if code != http.StatusOK {
		t.Errorf("subscription validate = %d %s", code, out)
	}
}
