package resourcegroups_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// slowMember keeps a group delete running until release is closed.
type slowMember struct{ entered, release chan struct{} }

func (slowMember) Holds(context.Context, scope.Scope) (string, error) { return "", nil }

func (s slowMember) Purge(context.Context, scope.Scope) error {
	close(s.entered)
	<-s.release

	return nil
}

func mustDo(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatal(err)
	}
}

// TestConcurrentWriteDuringDelete: while a group is Deleting, a write into it
// gets 409 ResourceGroupBeingDeleted, and a read shows the state.
func TestConcurrentWriteDuringDelete(t *testing.T) {
	cloud := cloudemu.NewAzure(config.WithAzureSubscriptions(subID))
	slow := slowMember{make(chan struct{}), make(chan struct{})}
	registry := containers.NewRegistry(containers.Cascade)
	registry.Register(slow)
	cloud.ResourceGroups.SetMembers(registry)

	ts := httptest.NewTLSServer(azureserver.NewFromProvider(cloud))
	t.Cleanup(ts.Close)

	ctx, opts := t.Context(), armOpts(ts)

	groups, err := armresources.NewResourceGroupsClient(subID, sdkconfig.AzureCredential(), opts)
	mustDo(t, err)

	networks, err := armnetwork.NewVirtualNetworksClient(subID, sdkconfig.AzureCredential(), opts)
	mustDo(t, err)

	_, err = groups.CreateOrUpdate(ctx, "busy", armresources.ResourceGroup{Location: to.Ptr("eastus")}, nil)
	mustDo(t, err)

	deleted := make(chan error, 1)

	go func() {
		poller, err := groups.BeginDelete(ctx, "busy", nil)
		if err == nil {
			_, err = poller.PollUntilDone(ctx, nil)
		}

		deleted <- err
	}()

	<-slow.entered

	_, err = networks.BeginCreateOrUpdate(ctx, "busy", "late", armnetwork.VirtualNetwork{
		Location: to.Ptr("eastus"),
		Properties: &armnetwork.VirtualNetworkPropertiesFormat{
			AddressSpace: &armnetwork.AddressSpace{AddressPrefixes: []*string{to.Ptr("10.0.0.0/16")}},
		},
	}, nil)

	var respErr *azcore.ResponseError
	if !errors.As(err, &respErr) || respErr.StatusCode != http.StatusConflict || respErr.ErrorCode != "ResourceGroupBeingDeleted" {
		t.Errorf("create during the delete = %v, want 409 ResourceGroupBeingDeleted", err)
	}

	got, err := groups.Get(ctx, "busy", nil)
	if err != nil || got.Properties == nil || *got.Properties.ProvisioningState != "Deleting" {
		t.Errorf("group during the delete = %+v, %v; want Deleting", got.ResourceGroup, err)
	}

	close(slow.release)
	mustDo(t, <-deleted)

	if _, err = groups.Get(ctx, "busy", nil); !errors.As(err, &respErr) || respErr.StatusCode != http.StatusNotFound {
		t.Errorf("group after the delete = %v, want 404", err)
	}
}
