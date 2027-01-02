package notificationhubs_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/notificationhubs/armnotificationhubs"
)

const otherRG = "rg-alpha"

func wantARMError(t *testing.T, op string, err error, status int, code string) {
	t.Helper()

	var respErr *azcore.ResponseError
	if !errors.As(err, &respErr) || respErr.StatusCode != status || respErr.ErrorCode != code {
		t.Fatalf("%s: err = %v, want %d %s", op, err, status, code)
	}
}

func mkHub(t *testing.T, hubs *armnotificationhubs.Client, ns, hub string, props *armnotificationhubs.NotificationHubProperties) {
	t.Helper()

	_, err := hubs.CreateOrUpdate(context.Background(), testRG, ns, hub, armnotificationhubs.NotificationHubCreateOrUpdateParameters{
		Location: to.Ptr("eastus"), Properties: props,
	}, nil)
	if err != nil {
		t.Fatalf("hub CreateOrUpdate: %v", err)
	}
}

func TestSDKHubNeedsNamespace(t *testing.T) {
	cf := newFactory(t)
	hubs := cf.NewClient()
	ctx := context.Background()
	params := armnotificationhubs.NotificationHubCreateOrUpdateParameters{Location: to.Ptr("eastus")}

	_, err := hubs.CreateOrUpdate(ctx, testRG, "ghost", "hub1", params, nil)
	wantARMError(t, "hub under a missing namespace", err, http.StatusNotFound, "ParentResourceNotFound")

	if !strings.Contains(err.Error(), "Parent resource 'ghost' not found") {
		t.Errorf("message = %v", err)
	}

	_, err = hubs.NewListPager(testRG, "ghost", nil).NextPage(ctx)
	wantARMError(t, "list under a missing namespace", err, http.StatusNotFound, "ParentResourceNotFound")

	mkNamespace(t, cf.NewNamespacesClient(), otherRG, "elsewhere", "eastus", armnotificationhubs.SKUNameFree)

	_, err = hubs.CreateOrUpdate(ctx, testRG, "elsewhere", "hub1", params, nil)
	wantARMError(t, "namespace of another group", err, http.StatusNotFound, "ParentResourceNotFound")
}

func TestSDKNamespaceNameTaken(t *testing.T) {
	cf := newFactory(t)
	ns := cf.NewNamespacesClient()
	ctx := context.Background()

	mkNamespace(t, ns, testRG, "shared-ns", "eastus", armnotificationhubs.SKUNameStandard)

	put := func(rg, name, location string) error {
		_, err := ns.CreateOrUpdate(ctx, rg, name, armnotificationhubs.NamespaceCreateOrUpdateParameters{
			Location: to.Ptr(location), SKU: &armnotificationhubs.SKU{Name: to.Ptr(armnotificationhubs.SKUNameFree)},
		}, nil)

		return err
	}

	wantARMError(t, "PUT in another group", put(otherRG, "Shared-NS", "eastus"), http.StatusConflict, "Conflict")
	wantARMError(t, "PUT in another region", put(testRG, "shared-ns", "westus"), http.StatusConflict, "InvalidResourceLocation")

	// Deleting it from a group that does not have it does nothing.
	poller, err := ns.BeginDelete(ctx, otherRG, "shared-ns", nil)
	if err != nil {
		t.Fatalf("delete in another group: %v", err)
	}

	if _, err = poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("delete in another group: %v", err)
	}

	got, err := ns.Get(ctx, testRG, "shared-ns", nil)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if *got.SKU.Name != armnotificationhubs.SKUNameStandard || !strings.Contains(*got.ID, "/resourceGroups/"+testRG+"/") {
		t.Fatalf("original changed: sku=%s id=%s", *got.SKU.Name, *got.ID)
	}

	avail, err := ns.CheckAvailability(ctx, armnotificationhubs.CheckAvailabilityParameters{Name: to.Ptr("SHARED-ns")}, nil)
	if err != nil || *avail.IsAvailiable {
		t.Fatalf("CheckAvailability of a taken name = %v, %v", avail.IsAvailiable, err)
	}
}

func TestSDKPatchNamespaceAndHub(t *testing.T) {
	cf := newFactory(t)
	ns, hubs := cf.NewNamespacesClient(), cf.NewClient()
	ctx := context.Background()

	mkNamespace(t, ns, testRG, "my-namespace", "eastus", armnotificationhubs.SKUNameFree)

	patched, err := ns.Patch(ctx, testRG, "my-namespace", armnotificationhubs.NamespacePatchParameters{
		Tags: map[string]*string{"env": to.Ptr("prod")},
	}, nil)
	if err != nil {
		t.Fatalf("Namespaces.Patch: %v", err)
	}

	if *patched.SKU.Name != armnotificationhubs.SKUNameFree || patched.Tags["env"] == nil {
		t.Fatalf("patched = %+v", patched)
	}

	patched, err = ns.Patch(ctx, testRG, "my-namespace", armnotificationhubs.NamespacePatchParameters{
		SKU: &armnotificationhubs.SKU{Name: to.Ptr(armnotificationhubs.SKUNameBasic)},
	}, nil)
	if err != nil || *patched.SKU.Name != armnotificationhubs.SKUNameBasic || patched.Tags["env"] == nil {
		t.Fatalf("sku patch = %+v, %v", patched, err)
	}

	mkHub(t, hubs, "my-namespace", "hub1", &armnotificationhubs.NotificationHubProperties{
		RegistrationTTL: to.Ptr("P1D"),
		GCMCredential: &armnotificationhubs.GCMCredential{
			Properties: &armnotificationhubs.GCMCredentialProperties{GoogleAPIKey: to.Ptr("key-1")},
		},
	})

	hub, err := hubs.Patch(ctx, testRG, "my-namespace", "hub1", &armnotificationhubs.ClientPatchOptions{
		Parameters: &armnotificationhubs.NotificationHubPatchParameters{
			Tags: map[string]*string{"team": to.Ptr("push")},
			Properties: &armnotificationhubs.NotificationHubProperties{
				BaiduCredential: &armnotificationhubs.BaiduCredential{
					Properties: &armnotificationhubs.BaiduCredentialProperties{BaiduAPIKey: to.Ptr("key-2")},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("Client.Patch: %v", err)
	}

	if hub.Tags["team"] == nil || hub.Properties.RegistrationTTL == nil || *hub.Properties.RegistrationTTL != "P1D" {
		t.Fatalf("patched hub = %+v", hub.NotificationHubResource)
	}

	same, err := hubs.Patch(ctx, testRG, "my-namespace", "hub1", nil)
	if err != nil || same.Tags["team"] == nil {
		t.Fatalf("patch without a body = %+v, %v", same.NotificationHubResource, err)
	}

	creds, err := hubs.GetPnsCredentials(ctx, testRG, "my-namespace", "hub1", nil)
	if err != nil {
		t.Fatalf("GetPnsCredentials: %v", err)
	}

	if creds.Properties.GCMCredential == nil || creds.Properties.BaiduCredential == nil {
		t.Fatalf("credentials = %+v, want both platforms", creds.Properties)
	}

	_, err = ns.Patch(ctx, testRG, "ghost", armnotificationhubs.NamespacePatchParameters{}, nil)
	wantARMError(t, "patch a missing namespace", err, http.StatusNotFound, "ResourceNotFound")

	_, err = hubs.Patch(ctx, testRG, "my-namespace", "ghost", nil)
	wantARMError(t, "patch a missing hub", err, http.StatusNotFound, "ResourceNotFound")
}

func TestSDKHubAvailabilityAndRules(t *testing.T) {
	cf := newFactory(t)
	ns, hubs := cf.NewNamespacesClient(), cf.NewClient()
	ctx := context.Background()

	mkNamespace(t, ns, testRG, "my-namespace", "eastus", armnotificationhubs.SKUNameFree)
	mkHub(t, hubs, "my-namespace", "hub1", nil)

	for name, want := range map[string]bool{"hub1": false, "hub2": true} {
		res, err := hubs.CheckNotificationHubAvailability(ctx, testRG, "my-namespace",
			armnotificationhubs.CheckAvailabilityParameters{Name: to.Ptr(name)}, nil)
		if err != nil || *res.IsAvailiable != want {
			t.Errorf("availability of %s = %v, %v, want %v", name, res.IsAvailiable, err, want)
		}
	}

	page, err := hubs.NewListAuthorizationRulesPager(testRG, "my-namespace", "hub1", nil).NextPage(ctx)
	if err != nil || len(page.Value) != 2 || *page.Value[0].Name != "DefaultFullSharedAccessSignature" {
		t.Fatalf("hub rules = %+v, %v, want the two default rules", page.Value, err)
	}

	for range 2 { // the second delete finds nothing and is 204
		if _, err = ns.DeleteAuthorizationRule(ctx, testRG, "my-namespace", "RootManageSharedAccessKey", nil); err != nil {
			t.Fatalf("DeleteAuthorizationRule: %v", err)
		}
	}

	_, err = ns.ListKeys(ctx, testRG, "my-namespace", "RootManageSharedAccessKey", nil)
	wantARMError(t, "keys of a deleted rule", err, http.StatusNotFound, "ResourceNotFound")

	_, err = ns.NewListAuthorizationRulesPager(testRG, "ghost", nil).NextPage(ctx)
	wantARMError(t, "rules of a missing namespace", err, http.StatusNotFound, "ParentResourceNotFound")
}
