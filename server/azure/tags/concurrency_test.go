package tags_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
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

// inProcess is an SDK transport that calls the server without a listener, so a
// handler that never returns fails its own call at the context deadline and
// leaves no server that cannot close.
type inProcess struct{ http.Handler }

func (p inProcess) Do(r *http.Request) (*http.Response, error) {
	done := make(chan *http.Response, 1)

	go func() {
		rec := httptest.NewRecorder()
		p.ServeHTTP(rec, r)
		done <- rec.Result()
	}()

	select {
	case resp := <-done:
		resp.Request = r
		return resp, nil
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
}

// TestTagsAtTagsScopeRejected: a tag set is not a taggable resource, so a scope
// that is itself a tags/default path is a 400 for every operation. It must not
// block: it used to wait on the handler's own lock, and every later request at
// a resource-group or resource scope with it.
func TestTagsAtTagsScopeRejected(t *testing.T) {
	srv := azureserver.New(azureserver.DriversFrom(cloudemu.NewAzure(config.WithAzureSubscriptions(testSub))))

	opts := armClientOptions(&httptest.Server{URL: "https://arm.test"})
	opts.Transport = inProcess{srv}

	client, err := armresources.NewTagsClient(testSub, sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}

	const rgScope = testScope + "/resourceGroups/rg-n"

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/"+rgScope+"?api-version=2021-04-01",
		strings.NewReader(`{"location":"eastus"}`)))

	if rec.Code >= http.StatusMultipleChoices {
		t.Fatalf("create resource group: %d", rec.Code)
	}

	ops := map[string]func(ctx context.Context, scope string) error{
		"GET": func(ctx context.Context, scope string) error {
			_, err := client.GetAtScope(ctx, scope, nil)
			return err
		},
		"PUT": func(ctx context.Context, scope string) error {
			_, err := client.CreateOrUpdateAtScope(ctx, scope, armresources.TagsResource{Properties: &armresources.Tags{}}, nil)
			return err
		},
		"PATCH": func(ctx context.Context, scope string) error {
			_, err := client.UpdateAtScope(ctx, scope, armresources.TagsPatchResource{Properties: &armresources.Tags{}}, nil)
			return err
		},
		"DELETE": func(ctx context.Context, scope string) error {
			_, err := client.DeleteAtScope(ctx, scope, nil)
			return err
		},
	}

	for _, scope := range []string{rgScope, testScope} {
		for name, op := range ops {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			err := op(ctx, scope+pathSuffixForTest)

			cancel()

			var respErr *azcore.ResponseError
			if !errors.As(err, &respErr) || respErr.StatusCode != http.StatusBadRequest {
				t.Errorf("%s tags of the tags at %s: %v, want 400", name, scope, err)
			}
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if _, err := client.GetAtScope(ctx, rgScope, nil); err != nil {
		t.Errorf("GetAtScope of the resource group afterwards: %v", err)
	}
}

// TestUpdateAtScopeFoldsTagNames: ARM tag names are case-insensitive, so a Merge
// or Delete that spells a name differently changes the existing tag. A merge
// keeps the casing it was given.
func TestUpdateAtScopeFoldsTagNames(t *testing.T) {
	client, ts := newClientServer(t)
	ctx := context.Background()

	const (
		rgScope   = testScope + "/resourceGroups/rg-1"
		acctScope = rgScope + "/providers/Microsoft.Storage/storageAccounts/acctfold"
	)

	if code, _ := armDo(t, ts, http.MethodPut, "/"+acctScope+"?api-version=2023-01-01",
		`{"location":"eastus","kind":"StorageV2","sku":{"name":"Standard_LRS"}}`); code >= http.StatusMultipleChoices {
		t.Fatalf("create storage account: %d", code)
	}

	patch := func(t *testing.T, scope string, op armresources.TagsPatchOperation, in, want map[string]string) {
		t.Helper()

		if _, err := client.UpdateAtScope(ctx, scope, armresources.TagsPatchResource{
			Operation: to.Ptr(op), Properties: &armresources.Tags{Tags: ptrs(in)},
		}, nil); err != nil {
			t.Fatalf("%s: %v", op, err)
		}

		got, err := client.GetAtScope(ctx, scope, nil)
		if err != nil {
			t.Fatalf("GetAtScope: %v", err)
		}

		assertTags(t, string(op), got.Properties, want)
	}

	for _, scope := range []string{testScope, rgScope, acctScope} {
		t.Run(scope, func(t *testing.T) {
			patch(t, scope, armresources.TagsPatchOperationReplace,
				map[string]string{"env": "dev", "team": "x"}, map[string]string{"env": "dev", "team": "x"})
			patch(t, scope, armresources.TagsPatchOperationMerge,
				map[string]string{"Env": "Prod"}, map[string]string{"Env": "Prod", "team": "x"})
			patch(t, scope, armresources.TagsPatchOperationDelete,
				map[string]string{"TEAM": "x"}, map[string]string{"Env": "Prod"})
		})
	}
}
