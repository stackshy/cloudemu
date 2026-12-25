package tags_test

import (
	"context"
	"net/http"
	"strconv"
	"sync"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
)

const concurrentPatches = 40

// TestConcurrentUpdateAtScope: concurrent TagsClient.UpdateAtScope merges of
// distinct keys at one scope all land, and concurrent deletes of those keys
// leave the set empty. It runs at a subscription scope (the tag-set store) and
// at a resource scope (the resource's own tags).
func TestConcurrentUpdateAtScope(t *testing.T) {
	client, ts := newClientServer(t)

	const acctScope = "subscriptions/" + testSub + "/resourceGroups/rg-1/providers/Microsoft.Storage/storageAccounts/acctrace"

	if code, _ := armDo(t, ts, http.MethodPut, "/"+acctScope+"?api-version=2023-01-01",
		`{"location":"eastus","kind":"StorageV2","sku":{"name":"Standard_LRS"}}`); code >= http.StatusMultipleChoices {
		t.Fatalf("create storage account: %d", code)
	}

	for name, scope := range map[string]string{"subscription": testScope, "resource": acctScope} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()

			patchEach(t, client, scope, armresources.TagsPatchOperationMerge)

			want := map[string]string{}
			for i := range concurrentPatches {
				want["k"+strconv.Itoa(i)] = "v" + strconv.Itoa(i)
			}

			got, err := client.GetAtScope(ctx, scope, nil)
			if err != nil {
				t.Fatalf("GetAtScope after the merges: %v", err)
			}

			assertTags(t, "after concurrent merges", got.Properties, want)

			patchEach(t, client, scope, armresources.TagsPatchOperationDelete)

			got, err = client.GetAtScope(ctx, scope, nil)
			if err != nil {
				t.Fatalf("GetAtScope after the deletes: %v", err)
			}

			assertTags(t, "after concurrent deletes", got.Properties, map[string]string{})
		})
	}
}

// patchEach sends concurrentPatches UpdateAtScope calls with op at once, call
// i naming the single tag k<i>=v<i>.
func patchEach(t *testing.T, client *armresources.TagsClient, scope string, op armresources.TagsPatchOperation) {
	t.Helper()

	var wg sync.WaitGroup

	for i := range concurrentPatches {
		wg.Go(func() {
			n := strconv.Itoa(i)

			_, err := client.UpdateAtScope(context.Background(), scope, armresources.TagsPatchResource{
				Operation:  to.Ptr(op),
				Properties: &armresources.Tags{Tags: ptrs(map[string]string{"k" + n: "v" + n})},
			}, nil)
			if err != nil {
				t.Errorf("UpdateAtScope %s %d: %v", op, i, err)
			}
		})
	}

	wg.Wait()
}

// TestUpdateAtScopeRejectsUnknownOperation: a PATCH whose operation is not
// Merge, Replace or Delete is a 400 InvalidParameter at every scope and leaves
// the tags as they were.
func TestUpdateAtScopeRejectsUnknownOperation(t *testing.T) {
	client, ts := newClientServer(t)
	ctx := context.Background()

	const rgScope = "subscriptions/" + testSub + "/resourceGroups/rg-1"

	for _, scope := range []string{testScope, rgScope} {
		if _, err := client.CreateOrUpdateAtScope(ctx, scope, armresources.TagsResource{
			Properties: &armresources.Tags{Tags: ptrs(map[string]string{"keep": "me"})},
		}, nil); err != nil {
			t.Fatalf("put %s: %v", scope, err)
		}

		code, body := armDo(t, ts, http.MethodPatch, "/"+scope+pathSuffixForTest+"?api-version=2021-04-01",
			`{"operation":"Bogus","properties":{"tags":{"keep":""}}}`)
		if code != http.StatusBadRequest {
			t.Fatalf("%s: unknown operation = %d, want 400", scope, code)
		}

		if e, _ := body["error"].(map[string]any); e["code"] != "InvalidParameter" {
			t.Fatalf("%s: error = %v, want code InvalidParameter", scope, body["error"])
		}

		got, err := client.GetAtScope(ctx, scope, nil)
		if err != nil {
			t.Fatalf("get %s: %v", scope, err)
		}

		assertTags(t, scope+" after a rejected patch", got.Properties, map[string]string{"keep": "me"})
	}
}
