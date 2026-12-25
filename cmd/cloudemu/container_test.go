//go:build unix

package main

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/eventhub/armeventhub"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/servicebus/armservicebus/v2"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/storage/armstorage"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestServeContainers holds the parent rows: a child needs its parent, and a
// parent with children is deleted the way its cloud does it (cascade, or a
// refusal naming the dependency).
func TestServeContainers(t *testing.T) {
	runServeRows(t, []serveRow{
		{Name: "azure/container/missing-rg", Run: azureMissingResourceGroup},
		{Name: "azure/container/rg-cascade", Run: azureResourceGroupCascade},
		{Name: "aws/container/dependency-errors", Run: awsDependencyErrors},
		{Name: "azure/container/missing-parent", Run: azureMissingParent},
	})
}

// azureClients builds the ARM clients the container and lock rows use, in
// the default subscription.
type azureClients struct {
	groups   *armresources.ResourceGroupsClient
	accounts *armstorage.AccountsClient
	vnets    *armnetwork.VirtualNetworksClient
	sbus     *armservicebus.NamespacesClient
	hubs     *armeventhub.EventHubsClient
}

func newAzureClients(ctx context.Context, inst *servetest.Instance) (*azureClients, error) {
	if err := ensureAzureSubscription(ctx, inst, azureSub); err != nil {
		return nil, err
	}

	cred, opts := sdkconfig.AzureCredential(), azureOpts(inst)
	c := &azureClients{}

	var err error

	if c.groups, err = armresources.NewResourceGroupsClient(azureSub, cred, opts); err != nil {
		return nil, err
	}

	if c.accounts, err = armstorage.NewAccountsClient(azureSub, cred, opts); err != nil {
		return nil, err
	}

	if c.vnets, err = armnetwork.NewVirtualNetworksClient(azureSub, cred, opts); err != nil {
		return nil, err
	}

	if c.sbus, err = armservicebus.NewNamespacesClient(azureSub, cred, opts); err != nil {
		return nil, err
	}

	if c.hubs, err = armeventhub.NewEventHubsClient(azureSub, cred, opts); err != nil {
		return nil, err
	}

	return c, nil
}

func (c *azureClients) group(ctx context.Context, rg string) error {
	_, err := c.groups.CreateOrUpdate(ctx, rg, armresources.ResourceGroup{Location: to.Ptr("eastus")}, nil)
	if err != nil {
		return fmt.Errorf("create resource group %s: %w", rg, err)
	}

	return nil
}

func (c *azureClients) storageAccount(ctx context.Context, rg, name string) error {
	poller, err := c.accounts.BeginCreate(ctx, rg, name, armstorage.AccountCreateParameters{
		Location: to.Ptr("eastus"), Kind: to.Ptr(armstorage.KindStorageV2),
		SKU: &armstorage.SKU{Name: to.Ptr(armstorage.SKUNameStandardLRS)},
	}, nil)
	if err != nil {
		return err
	}

	_, err = poller.PollUntilDone(ctx, nil)

	return err
}

func (c *azureClients) vnet(ctx context.Context, rg, name string) error {
	poller, err := c.vnets.BeginCreateOrUpdate(ctx, rg, name, armnetwork.VirtualNetwork{
		Location: to.Ptr("eastus"),
		Properties: &armnetwork.VirtualNetworkPropertiesFormat{
			AddressSpace: &armnetwork.AddressSpace{AddressPrefixes: []*string{to.Ptr("10.40.0.0/16")}},
		},
	}, nil)
	if err != nil {
		return err
	}

	_, err = poller.PollUntilDone(ctx, nil)

	return err
}

func (c *azureClients) serviceBus(ctx context.Context, rg, name string) error {
	poller, err := c.sbus.BeginCreateOrUpdate(ctx, rg, name, armservicebus.SBNamespace{Location: to.Ptr("eastus")}, nil)
	if err != nil {
		return err
	}

	_, err = poller.PollUntilDone(ctx, nil)

	return err
}

// azureMissingResourceGroup is G30: a storage account in a resource group that
// does not exist answers 404 ResourceGroupNotFound.
func azureMissingResourceGroup(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	c, err := newAzureClients(ctx, inst)
	if err != nil {
		return err
	}

	return wantAPIError("storage account in a missing resource group", c.storageAccount(ctx, "rg-g30-missing", "g30account"),
		http.StatusNotFound, "ResourceGroupNotFound")
}

// azureResourceGroupCascade is G31: deleting a resource group with a storage
// account, a VNet and a Service Bus namespace deletes them all.
func azureResourceGroupCascade(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	c, err := newAzureClients(ctx, inst)
	if err != nil {
		return err
	}

	const rg = "rg-g31"

	if err := c.group(ctx, rg); err != nil {
		return err
	}

	if err := c.storageAccount(ctx, rg, "g31account"); err != nil {
		return fmt.Errorf("storage account: %w", err)
	}

	if err := c.vnet(ctx, rg, "g31-vnet"); err != nil {
		return fmt.Errorf("vnet: %w", err)
	}

	if err := c.serviceBus(ctx, rg, "g31-bus-ns"); err != nil {
		return fmt.Errorf("service bus namespace: %w", err)
	}

	poller, err := c.groups.BeginDelete(ctx, rg, nil)
	if err != nil {
		return fmt.Errorf("delete resource group: %w", err)
	}

	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		return fmt.Errorf("poll resource group delete: %w", err)
	}

	_, err = c.groups.Get(ctx, rg, nil)
	if err := wantAPIError("get deleted resource group", err, http.StatusNotFound, ""); err != nil {
		return err
	}

	_, accErr := c.accounts.GetProperties(ctx, rg, "g31account", nil)
	_, netErr := c.vnets.Get(ctx, rg, "g31-vnet", nil)
	_, sbErr := c.sbus.Get(ctx, rg, "g31-bus-ns", nil)

	for name, err := range map[string]error{"storage account": accErr, "vnet": netErr, "service bus namespace": sbErr} {
		if err := wantAPIError(name+" after the group delete", err, http.StatusNotFound, ""); err != nil {
			return err
		}
	}

	return nil
}

// awsDependencyErrors is G35: deleting a parent that still has children is
// refused with the cloud's dependency error.
func awsDependencyErrors(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	cfg := awsConfig(inst, "us-east-1", fakeAWSKey)
	ec2c := ec2.NewFromConfig(cfg)

	vpc, err := ec2c.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String("10.50.0.0/16")})
	if err != nil {
		return fmt.Errorf("CreateVpc: %w", err)
	}

	if _, err := ec2c.CreateSubnet(ctx, &ec2.CreateSubnetInput{VpcId: vpc.Vpc.VpcId, CidrBlock: aws.String("10.50.1.0/24")}); err != nil {
		return fmt.Errorf("CreateSubnet: %w", err)
	}

	_, err = ec2c.DeleteVpc(ctx, &ec2.DeleteVpcInput{VpcId: vpc.Vpc.VpcId})
	if err := wantAPIError("DeleteVpc with a subnet", err, http.StatusBadRequest, "DependencyViolation"); err != nil {
		return err
	}

	s3c := awsS3(inst)
	if _, err := s3c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String("g35-bucket")}); err != nil {
		return fmt.Errorf("CreateBucket: %w", err)
	}

	if _, err := s3c.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String("g35-bucket"), Key: aws.String("k"), Body: strings.NewReader("v"),
	}); err != nil {
		return fmt.Errorf("PutObject: %w", err)
	}

	_, err = s3c.DeleteBucket(ctx, &s3.DeleteBucketInput{Bucket: aws.String("g35-bucket")})
	if err := wantAPIError("DeleteBucket with an object", err, http.StatusConflict, "BucketNotEmpty"); err != nil {
		return err
	}

	iamc := iam.NewFromConfig(cfg)
	if _, err := iamc.CreateRole(ctx, &iam.CreateRoleInput{
		RoleName: aws.String("g35-role"), AssumeRolePolicyDocument: aws.String(trustEC2),
	}); err != nil {
		return fmt.Errorf("CreateRole: %w", err)
	}

	if _, err := iamc.PutRolePolicy(ctx, &iam.PutRolePolicyInput{
		RoleName: aws.String("g35-role"), PolicyName: aws.String("inline"),
		PolicyDocument: aws.String(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:*","Resource":"*"}]}`),
	}); err != nil {
		return fmt.Errorf("PutRolePolicy: %w", err)
	}

	_, err = iamc.DeleteRole(ctx, &iam.DeleteRoleInput{RoleName: aws.String("g35-role")})

	return wantAPIError("DeleteRole with an inline policy", err, http.StatusConflict, "DeleteConflict")
}

// azureMissingParent is G36: an event hub under a namespace that does not
// exist answers 404.
func azureMissingParent(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	c, err := newAzureClients(ctx, inst)
	if err != nil {
		return err
	}

	if err := c.group(ctx, "rg-g36"); err != nil {
		return err
	}

	_, err = c.hubs.CreateOrUpdate(ctx, "rg-g36", "g36-missing-ns", "g36-hub", armeventhub.Eventhub{}, nil)

	return wantAPIError("event hub under a missing namespace", err, http.StatusNotFound, "")
}
