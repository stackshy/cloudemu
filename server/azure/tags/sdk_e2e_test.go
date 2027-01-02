package tags_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

const (
	testSub   = "00000000-0000-0000-0000-000000000001"
	testScope = "subscriptions/" + testSub
)

func armClientOptions(ts *httptest.Server) *arm.ClientOptions {
	myCloud := cloud.Configuration{
		ActiveDirectoryAuthorityHost: "https://login.microsoftonline.com/",
		Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
			cloud.ResourceManager: {Endpoint: ts.URL, Audience: "https://management.azure.com"},
		},
	}

	return &arm.ClientOptions{
		ClientOptions: azcore.ClientOptions{
			Cloud:     myCloud,
			Transport: ts.Client(),
			Retry:     policy.RetryOptions{MaxRetries: -1},
		},
	}
}

func newClient(t *testing.T) *armresources.TagsClient {
	t.Helper()

	client, _ := newClientServer(t)

	return client
}

func newClientServer(t *testing.T) (*armresources.TagsClient, *httptest.Server) {
	t.Helper()

	cloudP := cloudemu.NewAzure(config.WithAzureSubscriptions(testSub))
	srv := azureserver.New(azureserver.DriversFrom(cloudP))

	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	ensureRG(t, ts, testSub, "rg-1")

	client, err := armresources.NewTagsClient(testSub, sdkconfig.AzureCredential(), armClientOptions(ts))
	if err != nil {
		t.Fatalf("new client: %v", err)
	}

	return client, ts
}

// armDo sends a raw ARM request and returns the status and decoded body.
func armDo(t *testing.T, ts *httptest.Server, method, path, body string) (int, map[string]any) {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), method, ts.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()

	out := map[string]any{}
	_ = json.NewDecoder(resp.Body).Decode(&out)

	return resp.StatusCode, out
}

func armTags(body map[string]any) map[string]string {
	out := map[string]string{}
	tags, _ := body["tags"].(map[string]any)

	for k, v := range tags {
		out[k], _ = v.(string)
	}

	return out
}

// ensureRG creates a resource group so tests can PUT resources into it. Real
// Azure requires the group to exist first (the emulator enforces this via a
// pre-dispatch gate), so tests must provision it before their resource ops.
func ensureRG(t *testing.T, ts *httptest.Server, sub, rg string) {
	t.Helper()

	url := ts.URL + "/subscriptions/" + sub + "/resourcegroups/" + rg + "?api-version=2021-04-01"

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPut, url,
		strings.NewReader(`{"location":"eastus"}`))
	if err != nil {
		t.Fatalf("ensureRG new request: %v", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("ensureRG PUT %s: %v", url, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("ensureRG %s: unexpected status %d", url, resp.StatusCode)
	}
}

func tagsOf(props *armresources.Tags) map[string]string {
	out := map[string]string{}
	if props == nil {
		return out
	}

	for k, v := range props.Tags {
		if v != nil {
			out[k] = *v
		}
	}

	return out
}

func ptrs(m map[string]string) map[string]*string {
	out := make(map[string]*string, len(m))
	for k, v := range m {
		out[k] = to.Ptr(v)
	}

	return out
}

func assertTags(t *testing.T, label string, got *armresources.Tags, want map[string]string) {
	t.Helper()

	have := tagsOf(got)
	if len(have) != len(want) {
		t.Fatalf("%s: tags = %v, want %v", label, have, want)
	}

	for k, v := range want {
		if have[k] != v {
			t.Fatalf("%s: tag %q = %q, want %q (all: %v)", label, k, have[k], v, have)
		}
	}
}

// TestSDKTagsAtScopeLifecycle exercises the full armresources TagsClient surface
// against the emulator: PUT sets, GET returns, PATCH Merge/Replace/Delete apply
// their documented semantics, and DELETE clears.
func TestSDKTagsAtScopeLifecycle(t *testing.T) {
	client := newClient(t)
	ctx := context.Background()

	// PUT sets the tag set.
	put, err := client.CreateOrUpdateAtScope(ctx, testScope, armresources.TagsResource{
		Properties: &armresources.Tags{Tags: ptrs(map[string]string{"env": "prod", "team": "core"})},
	}, nil)
	if err != nil {
		t.Fatalf("CreateOrUpdateAtScope: %v", err)
	}

	assertTags(t, "put", put.Properties, map[string]string{"env": "prod", "team": "core"})

	if put.Name == nil || *put.Name != "default" {
		t.Errorf("put name = %v, want default", put.Name)
	}

	if put.Type == nil || *put.Type != "Microsoft.Resources/tags" {
		t.Errorf("put type = %v, want Microsoft.Resources/tags", put.Type)
	}

	// GET returns what PUT stored.
	got, err := client.GetAtScope(ctx, testScope, nil)
	if err != nil {
		t.Fatalf("GetAtScope: %v", err)
	}

	assertTags(t, "get", got.Properties, map[string]string{"env": "prod", "team": "core"})

	// PATCH Merge adds a key and overwrites an existing one, keeping the rest.
	merged, err := client.UpdateAtScope(ctx, testScope, armresources.TagsPatchResource{
		Operation:  to.Ptr(armresources.TagsPatchOperationMerge),
		Properties: &armresources.Tags{Tags: ptrs(map[string]string{"team": "platform", "cost": "eng"})},
	}, nil)
	if err != nil {
		t.Fatalf("UpdateAtScope Merge: %v", err)
	}

	assertTags(t, "merge", merged.Properties, map[string]string{"env": "prod", "team": "platform", "cost": "eng"})

	// PATCH Delete removes the named tags regardless of the supplied value; keys
	// not named remain. Here "env" is deleted even though the value is wrong,
	// while "team" (unnamed) survives.
	deleted, err := client.UpdateAtScope(ctx, testScope, armresources.TagsPatchResource{
		Operation:  to.Ptr(armresources.TagsPatchOperationDelete),
		Properties: &armresources.Tags{Tags: ptrs(map[string]string{"cost": "eng", "env": "wrong-value"})},
	}, nil)
	if err != nil {
		t.Fatalf("UpdateAtScope Delete: %v", err)
	}

	assertTags(t, "delete-op", deleted.Properties, map[string]string{"team": "platform"})

	// PATCH Replace swaps the whole set.
	replaced, err := client.UpdateAtScope(ctx, testScope, armresources.TagsPatchResource{
		Operation:  to.Ptr(armresources.TagsPatchOperationReplace),
		Properties: &armresources.Tags{Tags: ptrs(map[string]string{"only": "one"})},
	}, nil)
	if err != nil {
		t.Fatalf("UpdateAtScope Replace: %v", err)
	}

	assertTags(t, "replace", replaced.Properties, map[string]string{"only": "one"})

	// DELETE clears the set; a subsequent GET returns an empty set.
	if _, err := client.DeleteAtScope(ctx, testScope, nil); err != nil {
		t.Fatalf("DeleteAtScope: %v", err)
	}

	cleared, err := client.GetAtScope(ctx, testScope, nil)
	if err != nil {
		t.Fatalf("GetAtScope after delete: %v", err)
	}

	assertTags(t, "cleared", cleared.Properties, map[string]string{})
}

// TestSDKTagsAtScopeIsolatedByScope verifies two scopes keep independent tag
// sets: a resource-id scope and a subscription scope do not bleed into each
// other.
func TestSDKTagsAtScopeIsolatedByScope(t *testing.T) {
	client, ts := newClientServer(t)
	ctx := context.Background()

	const resScope = "subscriptions/" + testSub +
		"/resourceGroups/rg-1/providers/Microsoft.Storage/storageAccounts/acct1"

	if code, _ := armDo(t, ts, http.MethodPut, "/"+resScope+"?api-version=2023-01-01",
		`{"location":"eastus","kind":"StorageV2","sku":{"name":"Standard_LRS"}}`); code >= 300 {
		t.Fatalf("create storage account: %d", code)
	}

	if _, err := client.CreateOrUpdateAtScope(ctx, testScope, armresources.TagsResource{
		Properties: &armresources.Tags{Tags: ptrs(map[string]string{"level": "sub"})},
	}, nil); err != nil {
		t.Fatalf("put sub scope: %v", err)
	}

	if _, err := client.CreateOrUpdateAtScope(ctx, resScope, armresources.TagsResource{
		Properties: &armresources.Tags{Tags: ptrs(map[string]string{"level": "resource"})},
	}, nil); err != nil {
		t.Fatalf("put resource scope: %v", err)
	}

	subGot, err := client.GetAtScope(ctx, testScope, nil)
	if err != nil {
		t.Fatalf("get sub scope: %v", err)
	}

	assertTags(t, "sub-scope", subGot.Properties, map[string]string{"level": "sub"})

	resGot, err := client.GetAtScope(ctx, resScope, nil)
	if err != nil {
		t.Fatalf("get resource scope: %v", err)
	}

	assertTags(t, "resource-scope", resGot.Properties, map[string]string{"level": "resource"})
}

// TestSDKTagsAtScopeAreResourceTags is the AZRM-07 regression: the tags at a
// resource or resource-group scope are that resource's own tags, so a Tags API
// write shows on the resource GET, a resource write shows on the Tags API GET,
// and a missing resource is a 404 rather than a detached tag set.
func TestSDKTagsAtScopeAreResourceTags(t *testing.T) {
	client, ts := newClientServer(t)
	ctx := context.Background()

	const (
		rgScope   = "subscriptions/" + testSub + "/resourceGroups/rg-1"
		acctScope = rgScope + "/providers/Microsoft.Storage/storageAccounts/acct2"
		acctPath  = "/" + acctScope + "?api-version=2023-01-01"
	)

	if code, _ := armDo(t, ts, http.MethodPut, acctPath,
		`{"location":"eastus","kind":"StorageV2","sku":{"name":"Standard_LRS"},"tags":{"team":"a"}}`); code >= 300 {
		t.Fatalf("create storage account: %d", code)
	}

	got, err := client.GetAtScope(ctx, acctScope, nil)
	if err != nil {
		t.Fatalf("get account tags: %v", err)
	}

	assertTags(t, "tags API reads resource tags", got.Properties, map[string]string{"team": "a"})

	if _, err := client.UpdateAtScope(ctx, acctScope, armresources.TagsPatchResource{
		Operation:  to.Ptr(armresources.TagsPatchOperationMerge),
		Properties: &armresources.Tags{Tags: ptrs(map[string]string{"cost": "42"})},
	}, nil); err != nil {
		t.Fatalf("merge: %v", err)
	}

	_, acct := armDo(t, ts, http.MethodGet, acctPath, "")
	if tags := armTags(acct); len(tags) != 2 || tags["cost"] != "42" || tags["team"] != "a" {
		t.Fatalf("account GET tags after merge = %v, want team=a cost=42", tags)
	}

	if _, err := client.UpdateAtScope(ctx, acctScope, armresources.TagsPatchResource{
		Operation:  to.Ptr(armresources.TagsPatchOperationDelete),
		Properties: &armresources.Tags{Tags: ptrs(map[string]string{"team": ""})},
	}, nil); err != nil {
		t.Fatalf("delete op: %v", err)
	}

	_, acct = armDo(t, ts, http.MethodGet, acctPath, "")
	if tags := armTags(acct); len(tags) != 1 || tags["cost"] != "42" {
		t.Fatalf("account GET tags after delete op = %v, want cost=42", tags)
	}

	if _, err := client.CreateOrUpdateAtScope(ctx, rgScope, armresources.TagsResource{
		Properties: &armresources.Tags{Tags: ptrs(map[string]string{"owner": "me"})},
	}, nil); err != nil {
		t.Fatalf("put rg tags: %v", err)
	}

	_, rg := armDo(t, ts, http.MethodGet, "/"+rgScope+"?api-version=2021-04-01", "")
	if tags := armTags(rg); tags["owner"] != "me" {
		t.Fatalf("resource group GET tags = %v, want owner=me", tags)
	}

	if code, _ := armDo(t, ts, http.MethodGet, "/"+rgScope+
		"/providers/Microsoft.Storage/storageAccounts/missing"+pathSuffixForTest+"?api-version=2021-04-01", ""); code != http.StatusNotFound {
		t.Fatalf("tags at a missing resource = %d, want 404", code)
	}
}

const pathSuffixForTest = "/providers/Microsoft.Resources/tags/default"

// TestSDKDeleteTagsAtScopeClearsResourceTags checks that DeleteAtScope clears
// tags on DNS zones, container groups and Container Apps resources, while a
// PATCH without tags leaves them untouched.
func TestSDKDeleteTagsAtScopeClearsResourceTags(t *testing.T) {
	client, ts := newClientServer(t)
	ctx := context.Background()

	const rgScope = "subscriptions/" + testSub + "/resourceGroups/rg-1"

	envScope := rgScope + "/providers/Microsoft.App/managedEnvironments/env1"

	cases := []struct {
		name       string
		scope      string
		apiVersion string
		createBody string
	}{
		{
			name:       "dnsZone",
			scope:      rgScope + "/providers/Microsoft.Network/dnsZones/example.com",
			apiVersion: "2018-05-01",
			createBody: `{"location":"global","tags":{"k":"v"}}`,
		},
		{
			name:       "containerGroup",
			scope:      rgScope + "/providers/Microsoft.ContainerInstance/containerGroups/cg1",
			apiVersion: "2023-05-01",
			createBody: `{"location":"eastus","tags":{"k":"v"},"properties":{"osType":"Linux",` +
				`"containers":[{"name":"app","properties":{"image":"busybox","resources":{"requests":{"cpu":1,"memoryInGB":1}}}}]}}`,
		},
		{
			name:       "managedEnvironment",
			scope:      envScope,
			apiVersion: "2023-05-01",
			createBody: `{"location":"eastus","tags":{"k":"v"},"properties":{}}`,
		},
		{
			name:       "containerApp",
			scope:      rgScope + "/providers/Microsoft.App/containerApps/app1",
			apiVersion: "2023-05-01",
			createBody: `{"location":"eastus","tags":{"k":"v"},"properties":{"environmentId":"/` + envScope + `"}}`,
		},
		{
			name:       "containerAppsJob",
			scope:      rgScope + "/providers/Microsoft.App/jobs/job1",
			apiVersion: "2023-05-01",
			createBody: `{"location":"eastus","tags":{"k":"v"},` +
				`"properties":{"environmentId":"/` + envScope + `","configuration":{"replicaTimeout":60}}}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resPath := "/" + tc.scope + "?api-version=" + tc.apiVersion
			if code, _ := armDo(t, ts, http.MethodPut, resPath, tc.createBody); code >= 300 {
				t.Fatalf("create %s: %d", tc.name, code)
			}

			// A PATCH without a tags field must leave existing tags intact.
			if code, _ := armDo(t, ts, http.MethodPatch, resPath, `{}`); code >= 300 {
				t.Fatalf("empty patch %s: %d", tc.name, code)
			}

			_, afterEmptyPatch := armDo(t, ts, http.MethodGet, resPath, "")
			if tags := armTags(afterEmptyPatch); len(tags) != 1 || tags["k"] != "v" {
				t.Fatalf("GET after empty PATCH = %v, want k=v", tags)
			}

			// DeleteAtScope clears all tags.
			if _, err := client.DeleteAtScope(ctx, tc.scope, nil); err != nil {
				t.Fatalf("DeleteAtScope: %v", err)
			}

			_, afterDelete := armDo(t, ts, http.MethodGet, resPath, "")
			if tags := armTags(afterDelete); len(tags) != 0 {
				t.Fatalf("GET after DeleteAtScope = %v, want empty", tags)
			}

			got, err := client.GetAtScope(ctx, tc.scope, nil)
			if err != nil {
				t.Fatalf("GetAtScope after DeleteAtScope: %v", err)
			}

			assertTags(t, "GetAtScope after DeleteAtScope", got.Properties, map[string]string{})
		})
	}
}

// TestSDKTagsAtScopeDropAndReplaceOnMergingResources checks that Tags API
// Delete (dropping one of two keys), Replace, and CreateOrUpdateAtScope drop
// removed keys even on resources whose direct PATCH merges non-empty tag maps.
func TestSDKTagsAtScopeDropAndReplaceOnMergingResources(t *testing.T) {
	client, ts := newClientServer(t)
	ctx := context.Background()

	const rgScope = "subscriptions/" + testSub + "/resourceGroups/rg-1"

	envScope := rgScope + "/providers/Microsoft.App/managedEnvironments/env-merge"

	cases := []struct {
		name       string
		scope      string
		apiVersion string
		createBody string
	}{
		{
			name:       "dnsZone",
			scope:      rgScope + "/providers/Microsoft.Network/dnsZones/merge.example.com",
			apiVersion: "2018-05-01",
			createBody: `{"location":"global","tags":{"a":"1","b":"2"}}`,
		},
		{
			name:       "containerGroup",
			scope:      rgScope + "/providers/Microsoft.ContainerInstance/containerGroups/cg-merge",
			apiVersion: "2023-05-01",
			createBody: `{"location":"eastus","tags":{"a":"1","b":"2"},"properties":{"osType":"Linux",` +
				`"containers":[{"name":"app","properties":{"image":"busybox","resources":{"requests":{"cpu":1,"memoryInGB":1}}}}]}}`,
		},
		{
			name:       "managedEnvironment",
			scope:      envScope,
			apiVersion: "2023-05-01",
			createBody: `{"location":"eastus","tags":{"a":"1","b":"2"},"properties":{}}`,
		},
		{
			name:       "containerApp",
			scope:      rgScope + "/providers/Microsoft.App/containerApps/app-merge",
			apiVersion: "2023-05-01",
			createBody: `{"location":"eastus","tags":{"a":"1","b":"2"},"properties":{"environmentId":"/` + envScope + `"}}`,
		},
		{
			name:       "containerAppsJob",
			scope:      rgScope + "/providers/Microsoft.App/jobs/job-merge",
			apiVersion: "2023-05-01",
			createBody: `{"location":"eastus","tags":{"a":"1","b":"2"},` +
				`"properties":{"environmentId":"/` + envScope + `","configuration":{"replicaTimeout":60}}}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resPath := "/" + tc.scope + "?api-version=" + tc.apiVersion
			if code, _ := armDo(t, ts, http.MethodPut, resPath, tc.createBody); code >= 300 {
				t.Fatalf("create %s: %d", tc.name, code)
			}

			// Delete one of two keys.
			if _, err := client.UpdateAtScope(ctx, tc.scope, armresources.TagsPatchResource{
				Operation:  to.Ptr(armresources.TagsPatchOperationDelete),
				Properties: &armresources.Tags{Tags: ptrs(map[string]string{"a": "1"})},
			}, nil); err != nil {
				t.Fatalf("UpdateAtScope Delete: %v", err)
			}

			assertResourceAndScopeTags(t, ctx, client, ts, "after Delete", tc.scope, resPath, map[string]string{"b": "2"})

			// Replace with a different key.
			if _, err := client.UpdateAtScope(ctx, tc.scope, armresources.TagsPatchResource{
				Operation:  to.Ptr(armresources.TagsPatchOperationReplace),
				Properties: &armresources.Tags{Tags: ptrs(map[string]string{"c": "3"})},
			}, nil); err != nil {
				t.Fatalf("UpdateAtScope Replace: %v", err)
			}

			assertResourceAndScopeTags(t, ctx, client, ts, "after Replace", tc.scope, resPath, map[string]string{"c": "3"})

			// CreateOrUpdateAtScope replaces with another set.
			if _, err := client.CreateOrUpdateAtScope(ctx, tc.scope, armresources.TagsResource{
				Properties: &armresources.Tags{Tags: ptrs(map[string]string{"d": "4"})},
			}, nil); err != nil {
				t.Fatalf("CreateOrUpdateAtScope: %v", err)
			}

			assertResourceAndScopeTags(t, ctx, client, ts, "after CreateOrUpdateAtScope", tc.scope, resPath, map[string]string{"d": "4"})
		})
	}
}

func assertResourceAndScopeTags(
	t *testing.T, ctx context.Context, client *armresources.TagsClient, ts *httptest.Server,
	label, scope, resPath string, want map[string]string,
) {
	t.Helper()

	_, body := armDo(t, ts, http.MethodGet, resPath, "")
	if got := armTags(body); len(got) != len(want) {
		t.Fatalf("%s: resource GET tags = %v, want %v", label, got, want)
	} else {
		for k, v := range want {
			if got[k] != v {
				t.Fatalf("%s: resource GET tags = %v, want %v", label, got, want)
			}
		}
	}

	gotScope, err := client.GetAtScope(ctx, scope, nil)
	if err != nil {
		t.Fatalf("%s: GetAtScope: %v", label, err)
	}

	assertTags(t, label+" GetAtScope", gotScope.Properties, want)
}
