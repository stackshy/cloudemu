package azure_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v5"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/storage/armstorage"

	cloudemu "github.com/stackshy/cloudemu/v2"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

const moveSub = "00000000-0000-0000-0000-0000000000e1"

type moveCred struct{}

func (moveCred) GetToken(context.Context, policy.TokenRequestOptions) (azcore.AccessToken, error) {
	return azcore.AccessToken{Token: "fake", ExpiresOn: time.Now().Add(time.Hour)}, nil
}

type moveEnv struct {
	opts      *arm.ClientOptions
	rgs       *armresources.ResourceGroupsClient
	resources *armresources.Client
	accounts  *armstorage.AccountsClient
	nsgs      *armnetwork.SecurityGroupsClient
	disks     *armcompute.DisksClient
}

func newMoveEnv(t *testing.T) *moveEnv {
	t.Helper()

	ts := httptest.NewTLSServer(azureserver.NewFromProvider(cloudemu.NewAzure()))
	t.Cleanup(ts.Close)

	opts := &arm.ClientOptions{ClientOptions: azcore.ClientOptions{
		Cloud: cloud.Configuration{
			ActiveDirectoryAuthorityHost: "https://login.microsoftonline.com/",
			Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
				cloud.ResourceManager: {Endpoint: ts.URL, Audience: "https://management.azure.com"},
			},
		},
		Transport: ts.Client(),
		Retry:     policy.RetryOptions{MaxRetries: -1},
	}}

	e := &moveEnv{opts: opts}

	var err error
	if e.rgs, err = armresources.NewResourceGroupsClient(moveSub, moveCred{}, opts); err != nil {
		t.Fatal(err)
	}

	if e.resources, err = armresources.NewClient(moveSub, moveCred{}, opts); err != nil {
		t.Fatal(err)
	}

	if e.accounts, err = armstorage.NewAccountsClient(moveSub, moveCred{}, opts); err != nil {
		t.Fatal(err)
	}

	if e.nsgs, err = armnetwork.NewSecurityGroupsClient(moveSub, moveCred{}, opts); err != nil {
		t.Fatal(err)
	}

	if e.disks, err = armcompute.NewDisksClient(moveSub, moveCred{}, opts); err != nil {
		t.Fatal(err)
	}

	for _, rg := range []string{"src", "dst"} {
		if _, err = e.rgs.CreateOrUpdate(context.Background(), rg, armresources.ResourceGroup{Location: to.Ptr("eastus")}, nil); err != nil {
			t.Fatal(err)
		}
	}

	return e
}

var movePoll = &runtime.PollUntilDoneOptions{Frequency: 10 * time.Millisecond}

func groupID(rg string) string { return "/subscriptions/" + moveSub + "/resourceGroups/" + rg }

// seed creates a network security group and a managed disk in group src, plus
// a storage account (a type that cannot be moved), and returns their ids.
func (e *moveEnv) seed(t *testing.T) (nsgID, diskID, acctID string) {
	t.Helper()

	ctx := context.Background()

	np, err := e.nsgs.BeginCreateOrUpdate(ctx, "src", "movensg1", armnetwork.SecurityGroup{
		Location: to.Ptr("eastus"),
		Tags:     map[string]*string{"owner": to.Ptr("me")},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	nsg, err := np.PollUntilDone(ctx, movePoll)
	if err != nil {
		t.Fatal(err)
	}

	dp, err := e.disks.BeginCreateOrUpdate(ctx, "src", "movedisk1", armcompute.Disk{
		Location: to.Ptr("eastus"),
		Properties: &armcompute.DiskProperties{
			CreationData: &armcompute.CreationData{CreateOption: to.Ptr(armcompute.DiskCreateOptionEmpty)},
			DiskSizeGB:   to.Ptr(int32(8)),
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	disk, err := dp.PollUntilDone(ctx, movePoll)
	if err != nil {
		t.Fatal(err)
	}

	ap, err := e.accounts.BeginCreate(ctx, "src", "moveacct1", armstorage.AccountCreateParameters{
		Kind: to.Ptr(armstorage.KindStorageV2), Location: to.Ptr("eastus"),
		SKU: &armstorage.SKU{Name: to.Ptr(armstorage.SKUNameStandardLRS)},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	acct, err := ap.PollUntilDone(ctx, movePoll)
	if err != nil {
		t.Fatal(err)
	}

	return *nsg.ID, *disk.ID, *acct.ID
}

func respCode(err error) (int, string) {
	var re *azcore.ResponseError
	if errors.As(err, &re) {
		return re.StatusCode, re.ErrorCode
	}

	return 0, ""
}

func TestMoveResourcesBetweenGroups(t *testing.T) {
	e := newMoveEnv(t)
	ctx := context.Background()
	nsgID, diskID, _ := e.seed(t)

	p, err := e.resources.BeginMoveResources(ctx, "src", armresources.MoveInfo{
		Resources: []*string{&nsgID, &diskID}, TargetResourceGroup: to.Ptr(groupID("dst")),
	}, nil)
	if err != nil {
		t.Fatalf("move: %v", err)
	}

	if _, err = p.PollUntilDone(ctx, movePoll); err != nil {
		t.Fatalf("move poll: %v", err)
	}

	if _, err = e.nsgs.Get(ctx, "src", "movensg1", nil); err == nil {
		t.Error("the nsg is still readable in the source group")
	}

	moved, err := e.nsgs.Get(ctx, "dst", "movensg1", nil)
	if err != nil {
		t.Fatalf("the nsg is not readable in the target group: %v", err)
	}

	if got := moved.Tags["owner"]; got == nil || *got != "me" {
		t.Errorf("tags after move = %v, want owner=me", moved.Tags)
	}

	if want := groupID("dst") + "/providers/Microsoft.Network/networkSecurityGroups/movensg1"; *moved.ID != want {
		t.Errorf("moved id = %s, want %s", *moved.ID, want)
	}

	d, err := e.disks.Get(ctx, "dst", "movedisk1", nil)
	if err != nil {
		t.Fatalf("the disk is not readable in the target group: %v", err)
	}

	if d.Properties == nil || d.Properties.DiskSizeGB == nil || *d.Properties.DiskSizeGB != 8 {
		t.Errorf("disk size after move = %+v, want 8", d.Properties)
	}

	if _, err = e.disks.Get(ctx, "src", "movedisk1", nil); err == nil {
		t.Error("the disk is still readable in the source group")
	}

	var inDst int

	pager := e.resources.NewListByResourceGroupPager("dst", nil)
	for pager.More() {
		page, perr := pager.NextPage(ctx)
		if perr != nil {
			t.Fatal(perr)
		}

		inDst += len(page.Value)
	}

	if inDst < 2 {
		t.Errorf("target group lists %d resources, want at least 2", inDst)
	}
}

func TestValidateMoveResourcesDoesNotMove(t *testing.T) {
	e := newMoveEnv(t)
	ctx := context.Background()
	nsgID, _, _ := e.seed(t)

	p, err := e.resources.BeginValidateMoveResources(ctx, "src", armresources.MoveInfo{
		Resources: []*string{&nsgID}, TargetResourceGroup: to.Ptr(groupID("dst")),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err = p.PollUntilDone(ctx, movePoll); err != nil {
		t.Fatalf("validate: %v", err)
	}

	if _, err = e.nsgs.Get(ctx, "src", "movensg1", nil); err != nil {
		t.Errorf("validation moved the nsg: %v", err)
	}

	if _, err = e.nsgs.Get(ctx, "dst", "movensg1", nil); err == nil {
		t.Error("validation created the nsg in the target group")
	}
}

func TestMoveResourcesErrors(t *testing.T) {
	e := newMoveEnv(t)
	ctx := context.Background()
	nsgID, _, acctID := e.seed(t)

	missing := groupID("src") + "/providers/Microsoft.Network/networkSecurityGroups/nope"
	child := nsgID + "/securityRules/r1"
	foreign := groupID("dst") + "/providers/Microsoft.Network/networkSecurityGroups/other"

	tests := []struct {
		name     string
		validate bool
		info     armresources.MoveInfo
		status   int
		code     string
	}{
		{"unknown source group", false, armresources.MoveInfo{
			Resources: []*string{&nsgID}, TargetResourceGroup: to.Ptr(groupID("dst"))},
			http.StatusNotFound, "ResourceGroupNotFound"},
		{"unknown target group", false, armresources.MoveInfo{
			Resources: []*string{&acctID}, TargetResourceGroup: to.Ptr(groupID("ghost"))},
			http.StatusNotFound, "ResourceGroupNotFound"},
		{"no resources", false, armresources.MoveInfo{TargetResourceGroup: to.Ptr(groupID("dst"))},
			http.StatusBadRequest, "InvalidRequestContent"},
		{"missing resource", true, armresources.MoveInfo{
			Resources: []*string{&missing}, TargetResourceGroup: to.Ptr(groupID("dst"))},
			http.StatusConflict, "ResourceNotFound"},
		{"unsupported type", true, armresources.MoveInfo{
			Resources: []*string{&acctID}, TargetResourceGroup: to.Ptr(groupID("dst"))},
			http.StatusConflict, "ResourceMoveProviderValidationFailed"},
		{"child resource", false, armresources.MoveInfo{
			Resources: []*string{&child}, TargetResourceGroup: to.Ptr(groupID("dst"))},
			http.StatusConflict, "ResourceMoveProviderValidationFailed"},
		{"resource of another group", true, armresources.MoveInfo{
			Resources: []*string{&foreign}, TargetResourceGroup: to.Ptr(groupID("dst"))},
			http.StatusConflict, "ResourceMoveProviderValidationFailed"},
		{"same group", true, armresources.MoveInfo{
			Resources: []*string{&nsgID}, TargetResourceGroup: to.Ptr(groupID("src"))},
			http.StatusConflict, "ResourceMoveProviderValidationFailed"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src := "src"
			if tt.name == "unknown source group" {
				src = "ghost"
			}

			var err error

			if tt.validate {
				var p *runtime.Poller[armresources.ClientValidateMoveResourcesResponse]
				if p, err = e.resources.BeginValidateMoveResources(ctx, src, tt.info, nil); err == nil {
					_, err = p.PollUntilDone(ctx, movePoll)
				}
			} else {
				var p *runtime.Poller[armresources.ClientMoveResourcesResponse]
				if p, err = e.resources.BeginMoveResources(ctx, src, tt.info, nil); err == nil {
					_, err = p.PollUntilDone(ctx, movePoll)
				}
			}

			status, code := respCode(err)
			if status != tt.status || code != tt.code {
				t.Fatalf("got %d %q (%v), want %d %q", status, code, err, tt.status, tt.code)
			}
		})
	}

	if _, err := e.nsgs.Get(ctx, "src", "movensg1", nil); err != nil {
		t.Errorf("a rejected move changed the source: %v", err)
	}
}
