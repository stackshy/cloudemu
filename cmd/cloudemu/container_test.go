//go:build unix

package main

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v5"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/eventgrid/armeventgrid/v2"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/eventhub/armeventhub"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/kusto/armkusto"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resourcegraph/armresourcegraph"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/servicebus/armservicebus/v2"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/storage/armstorage"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/synapse/armsynapse"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/core"
	"github.com/oracle/oci-go-sdk/v65/identity"
	crmv1 "google.golang.org/api/cloudresourcemanager/v1"
	crm "google.golang.org/api/cloudresourcemanager/v3"
	"google.golang.org/api/pubsub/v1"

	"github.com/stackshy/cloudemu/v2/config"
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
		{Name: "azure/container/rg-lists", Run: azureResourceGroupLists},
		{Name: "azure/container/vm-missing-nic", Run: azureVMMissingNIC},
		{Name: "gcp/container/never-created-project", Run: gcpNeverCreatedProject},
		{Name: "gcp/container/pending-deletion", Run: gcpPendingDeletion},
		{Name: "gcp/container/lien", Run: gcpLien},
		{
			Name: "oci/container/non-empty-compartment", Opts: []servetest.Option{servetest.WithProviders(servetest.OCI)},
			Run: ociNonEmptyCompartment,
		},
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

// azureResourceGroupLists is G37: the resource list of a group and Resource
// Graph show the resources of every service in the group.
func azureResourceGroupLists(t *testing.T, inst *servetest.Instance) error {
	const rg = "rg-g37"

	ctx := t.Context()

	c, err := newAzureClients(ctx, inst)
	if err != nil {
		return err
	}

	if err := c.group(ctx, rg); err != nil {
		return err
	}

	if err := c.serviceBus(ctx, rg, "g37-bus-ns"); err != nil {
		return fmt.Errorf("service bus namespace: %w", err)
	}

	if err := createListedResources(ctx, inst, rg); err != nil {
		return err
	}

	listed, err := resourcesInGroup(ctx, inst, rg)
	if err != nil {
		return err
	}

	graph, err := graphRowsInGroup(ctx, inst, rg)
	if err != nil {
		return err
	}

	for _, typ := range []string{
		"microsoft.servicebus/namespaces/g37-bus-ns", "microsoft.eventhub/namespaces/g37-hub-ns",
		"microsoft.eventgrid/domains/g37-domain", "microsoft.kusto/clusters/g37kusto", "microsoft.synapse/workspaces/g37synapse",
	} {
		if !listed[typ] {
			return fmt.Errorf("%w: %s missing from list of the resource group", errMismatch, typ)
		}

		if !graph[typ] {
			return fmt.Errorf("%w: %s missing from list of Resource Graph", errMismatch, typ)
		}
	}

	return nil
}

// createListedResources creates an Event Hubs namespace, an Event Grid domain,
// a Kusto cluster and a Synapse workspace in rg.
func createListedResources(ctx context.Context, inst *servetest.Instance, rg string) error {
	cred, opts := sdkconfig.AzureCredential(), azureOpts(inst)

	hubs, err := armeventhub.NewNamespacesClient(azureSub, cred, opts)
	if err != nil {
		return err
	}

	hub, err := hubs.BeginCreateOrUpdate(ctx, rg, "g37-hub-ns", armeventhub.EHNamespace{Location: to.Ptr(azLocation)}, nil)
	if err := azWait(ctx, hub, err); err != nil {
		return fmt.Errorf("event hubs namespace: %w", err)
	}

	domains, err := armeventgrid.NewDomainsClient(azureSub, cred, opts)
	if err != nil {
		return err
	}

	domain, err := domains.BeginCreateOrUpdate(ctx, rg, "g37-domain", armeventgrid.Domain{Location: to.Ptr(azLocation)}, nil)
	if err := azWait(ctx, domain, err); err != nil {
		return fmt.Errorf("event grid domain: %w", err)
	}

	clusters, err := armkusto.NewClustersClient(azureSub, cred, opts)
	if err != nil {
		return err
	}

	cluster, err := clusters.BeginCreateOrUpdate(ctx, rg, "g37kusto", armkusto.Cluster{
		Location: to.Ptr(azLocation),
		SKU: &armkusto.AzureSKU{
			Name: to.Ptr(armkusto.AzureSKUNameStandardD11V2), Tier: to.Ptr(armkusto.AzureSKUTierStandard), Capacity: to.Ptr[int32](2),
		},
	}, nil)
	if err := azWait(ctx, cluster, err); err != nil {
		return fmt.Errorf("kusto cluster: %w", err)
	}

	workspaces, err := armsynapse.NewWorkspacesClient(azureSub, cred, opts)
	if err != nil {
		return err
	}

	workspace, err := workspaces.BeginCreateOrUpdate(ctx, rg, "g37synapse", armsynapse.Workspace{
		Location: to.Ptr(azLocation),
		Properties: &armsynapse.WorkspaceProperties{
			DefaultDataLakeStorage: &armsynapse.DataLakeStorageAccountDetails{
				AccountURL: to.Ptr("https://g37lake.dfs.core.windows.net"), Filesystem: to.Ptr("fs"),
			},
			SQLAdministratorLogin: to.Ptr("sqladmin"),
		},
	}, nil)
	if err := azWait(ctx, workspace, err); err != nil {
		return fmt.Errorf("synapse workspace: %w", err)
	}

	return nil
}

// resourcesInGroup returns the resource list of rg as lowercase type/name.
func resourcesInGroup(ctx context.Context, inst *servetest.Instance, rg string) (map[string]bool, error) {
	c, err := armresources.NewClient(azureSub, sdkconfig.AzureCredential(), azureOpts(inst))
	if err != nil {
		return nil, err
	}

	out := map[string]bool{}

	for pager := c.NewListByResourceGroupPager(rg, nil); pager.More(); {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("list the resources of %s: %w", rg, err)
		}

		for _, r := range page.Value {
			out[strings.ToLower(deref(r.Type)+"/"+deref(r.Name))] = true
		}
	}

	return out, nil
}

// graphRowsInGroup returns what Resource Graph lists in rg, as lowercase
// type/name.
func graphRowsInGroup(ctx context.Context, inst *servetest.Instance, rg string) (map[string]bool, error) {
	c, err := armresourcegraph.NewClient(sdkconfig.AzureCredential(), azureOpts(inst))
	if err != nil {
		return nil, err
	}

	res, err := c.Resources(ctx, armresourcegraph.QueryRequest{
		Subscriptions: []*string{to.Ptr(azureSub)}, Query: to.Ptr("Resources | where resourceGroup =~ '" + rg + "'"),
	}, nil)
	if err != nil {
		return nil, fmt.Errorf("query Resource Graph: %w", err)
	}

	rows, ok := res.Data.([]any)
	if !ok {
		return nil, fmt.Errorf("%w: Resource Graph data is %T, want rows", errMismatch, res.Data)
	}

	out := map[string]bool{}

	for _, row := range rows {
		m, _ := row.(map[string]any)
		out[strings.ToLower(fmt.Sprintf("%v/%v", m["type"], m["name"]))] = true
	}

	return out, nil
}

// azureVMMissingNIC creates a VM whose network interface does not exist.
func azureVMMissingNIC(t *testing.T, inst *servetest.Instance) error {
	const rg = "missing-nic-rg"

	ctx := t.Context()

	c, err := newAzureClients(ctx, inst)
	if err != nil {
		return err
	}

	if err := c.group(ctx, rg); err != nil {
		return err
	}

	vms, err := armcompute.NewVirtualMachinesClient(azureSub, sdkconfig.AzureCredential(), azureOpts(inst))
	if err != nil {
		return err
	}

	nic := "/subscriptions/" + azureSub + "/resourceGroups/" + rg + "/providers/Microsoft.Network/networkInterfaces/nope"

	_, err = vms.BeginCreateOrUpdate(ctx, rg, "vm", armcompute.VirtualMachine{
		Location: to.Ptr("eastus"),
		Properties: &armcompute.VirtualMachineProperties{
			HardwareProfile: &armcompute.HardwareProfile{VMSize: to.Ptr(armcompute.VirtualMachineSizeTypesStandardB1S)},
			OSProfile:       &armcompute.OSProfile{ComputerName: to.Ptr("vm"), AdminUsername: to.Ptr("azureuser")},
			NetworkProfile:  &armcompute.NetworkProfile{NetworkInterfaces: []*armcompute.NetworkInterfaceReference{{ID: to.Ptr(nic)}}},
			StorageProfile: &armcompute.StorageProfile{
				ImageReference: &armcompute.ImageReference{
					Publisher: to.Ptr("Canonical"), Offer: to.Ptr("0001-com-ubuntu-server-jammy"),
					SKU: to.Ptr("22_04-lts"), Version: to.Ptr("latest"),
				},
				OSDisk: &armcompute.OSDisk{CreateOption: to.Ptr(armcompute.DiskCreateOptionTypesFromImage)},
			},
		},
	}, nil)
	if err := wantAPIError("VM with a missing NIC", err, http.StatusBadRequest, "NetworkInterfaceNotFound"); err != nil {
		return err
	}

	if _, err = vms.Get(ctx, rg, "vm", nil); err == nil {
		return fmt.Errorf("%w: the refused VM exists", errUnexpected)
	}

	return nil
}

// gcpCreateTopic creates a topic and returns the status of the answer.
func gcpCreateTopic(ctx context.Context, svc *pubsub.Service, project, topic string) (int, error) {
	out, err := svc.Projects.Topics.Create("projects/"+project+"/topics/"+topic, &pubsub.Topic{}).Context(ctx).Do()
	if err != nil {
		return httpStatusOf(err), err
	}

	return out.HTTPStatusCode, nil
}

// gcpNeverCreatedProject is G32: a topic in a project nobody created is refused.
func gcpNeverCreatedProject(t *testing.T, inst *servetest.Instance) error {
	svc, err := pubsub.NewService(t.Context(), gcpOpts(inst, "/")...)
	if err != nil {
		return err
	}

	code, err := gcpCreateTopic(t.Context(), svc, "g32-never-created", "lost-topic")
	if err == nil {
		return fmt.Errorf("%w: create in a project nobody created answered %d", errUnexpected, code)
	}

	return wantAPIError("topic in a project nobody created", err, http.StatusNotFound, "")
}

// gcpPendingDeletion is G33: a deleted project takes no topic until it is
// restored, and then it has what it had before.
func gcpPendingDeletion(t *testing.T, inst *servetest.Instance) error {
	const project = "g33-pending"

	ctx := t.Context()

	if err := gcpEnsureProject(ctx, inst, project); err != nil {
		return err
	}

	projects, err := crm.NewService(ctx, gcpOpts(inst, "/")...)
	if err != nil {
		return err
	}

	svc, err := pubsub.NewService(ctx, gcpOpts(inst, "/")...)
	if err != nil {
		return err
	}

	if _, err := gcpCreateTopic(ctx, svc, project, "before"); err != nil {
		return err
	}

	if _, err := projects.Projects.Delete("projects/" + project).Context(ctx).Do(); err != nil {
		return fmt.Errorf("delete the project: %w", err)
	}

	code, err := gcpCreateTopic(ctx, svc, project, "while")
	if err == nil {
		return fmt.Errorf("%w: create in a deleted project answered %d", errUnexpected, code)
	}

	if err := wantAPIError("topic in a deleted project", err, http.StatusNotFound, ""); err != nil {
		return err
	}

	if _, err := projects.Projects.Undelete("projects/"+project, &crm.UndeleteProjectRequest{}).Context(ctx).Do(); err != nil {
		return fmt.Errorf("undelete the project: %w", err)
	}

	list, err := svc.Projects.Topics.List("projects/" + project).Context(ctx).Do()
	if err != nil {
		return fmt.Errorf("list the topics after the undelete: %w", err)
	}

	if len(list.Topics) != 1 || list.Topics[0].Name != "projects/"+project+"/topics/before" {
		return fmt.Errorf("%w: topics after the undelete = %+v", errUnexpected, list.Topics)
	}

	return nil
}

// gcpLien: a lien keeps its project from being deleted.
func gcpLien(t *testing.T, inst *servetest.Instance) error {
	const project = "g44-lien"

	ctx := t.Context()

	if err := gcpEnsureProject(ctx, inst, project); err != nil {
		return err
	}

	svc, err := crmv1.NewService(ctx, gcpOpts(inst, "/")...)
	if err != nil {
		return err
	}

	lien, err := svc.Liens.Create(&crmv1.Lien{
		Parent: "projects/" + project, Restrictions: []string{"resourcemanager.projects.delete"}, Reason: "keep", Origin: "row",
	}).Context(ctx).Do()
	if err != nil {
		return fmt.Errorf("create the lien: %w", err)
	}

	_, err = svc.Projects.Delete(project).Context(ctx).Do()
	if err := wantAPIError("delete a project with a lien", err, http.StatusBadRequest, ""); err != nil {
		return err
	}

	if !strings.Contains(err.Error(), "Remove the lien to allow deletion") {
		return fmt.Errorf("%w: delete a project with a lien: %w", errUnexpected, err)
	}

	if _, err := svc.Liens.Delete(lien.Name).Context(ctx).Do(); err != nil {
		return fmt.Errorf("delete the lien: %w", err)
	}

	if _, err := svc.Projects.Delete(project).Context(ctx).Do(); err != nil {
		return fmt.Errorf("delete the project without a lien: %w", err)
	}

	return nil
}

// ociNonEmptyCompartment: the delete of a compartment that holds a VCN is
// accepted and fails, so the compartment is ACTIVE and the VCN reachable. It
// goes once the VCN is deleted.
func ociNonEmptyCompartment(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	iam, err := ociIdentity(inst)
	if err != nil {
		return err
	}

	net, err := ociNetwork(inst)
	if err != nil {
		return err
	}

	id, vcn, err := ociCompartmentWithVCN(ctx, inst, "g34-net")
	if err != nil {
		return err
	}

	deleteIn := func(want identity.CompartmentLifecycleStateEnum) error {
		req := identity.DeleteCompartmentRequest{CompartmentId: &id, RequestMetadata: ociNoRetry()}
		if _, err := iam.DeleteCompartment(ctx, req); err != nil {
			return fmt.Errorf("delete the compartment: %w", err)
		}

		got, err := iam.GetCompartment(ctx, identity.GetCompartmentRequest{CompartmentId: &id, RequestMetadata: ociNoRetry()})
		if err != nil {
			return fmt.Errorf("get the compartment: %w", err)
		}

		if got.LifecycleState != want {
			return fmt.Errorf("%w: the compartment is %s, want %s", errUnexpected, got.LifecycleState, want)
		}

		return nil
	}

	if err := deleteIn(identity.CompartmentLifecycleStateActive); err != nil {
		return err
	}

	if _, err := net.GetVcn(ctx, core.GetVcnRequest{VcnId: &vcn, RequestMetadata: ociNoRetry()}); err != nil {
		return fmt.Errorf("get the VCN after the failed delete: %w", err)
	}

	if _, err := net.DeleteVcn(ctx, core.DeleteVcnRequest{VcnId: &vcn, RequestMetadata: ociNoRetry()}); err != nil {
		return fmt.Errorf("delete the VCN: %w", err)
	}

	return deleteIn(identity.CompartmentLifecycleStateDeleted)
}

// ociCompartmentWithVCN creates a compartment and a VCN in it.
func ociCompartmentWithVCN(ctx context.Context, inst *servetest.Instance, name string) (compartment, vcn string, err error) {
	iam, err := ociIdentity(inst)
	if err != nil {
		return "", "", err
	}

	net, err := ociNetwork(inst)
	if err != nil {
		return "", "", err
	}

	made, err := iam.CreateCompartment(ctx, identity.CreateCompartmentRequest{
		CreateCompartmentDetails: identity.CreateCompartmentDetails{
			CompartmentId: common.String(config.DefaultTenancyOCID), Name: &name, Description: common.String("holds a VCN"),
		},
		RequestMetadata: ociNoRetry(),
	})
	if err != nil {
		return "", "", fmt.Errorf("create the compartment: %w", err)
	}

	in, err := net.CreateVcn(ctx, core.CreateVcnRequest{
		CreateVcnDetails: core.CreateVcnDetails{CompartmentId: made.Id, CidrBlock: common.String("10.91.0.0/16")},
		RequestMetadata:  ociNoRetry(),
	})
	if err != nil {
		return "", "", fmt.Errorf("create the VCN: %w", err)
	}

	return *made.Id, *in.Id, nil
}
