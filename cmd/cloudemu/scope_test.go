//go:build unix

package main

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/core"
	"github.com/oracle/oci-go-sdk/v65/identity"
	compute "google.golang.org/api/compute/v1"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestServeScope holds the scope rows: a resource lives in its region,
// subscription, project or compartment and is not visible from another, and
// global services are visible from every region.
func TestServeScope(t *testing.T) {
	runServeRows(t, []serveRow{
		{Name: "aws/scope/region", Run: awsRegionScope},
		{Name: "aws/scope/iam-global", Run: awsIAMGlobal},
		{
			Name: "azure/scope/subscription",
			Opts: []servetest.Option{servetest.WithFlags("--azure-subscription", scopeSubA, "--azure-subscription", scopeSubB)},
			Run:  azureSubscriptionScope,
		},
		{Name: "gcp/scope/project", Run: gcpProjectScope},
		{Name: "oci/scope/compartment", Opts: []servetest.Option{servetest.WithProviders(servetest.OCI)}, Run: ociCompartmentScope},
	})
}

// awsRegionScope is G20: a queue made in us-east-1 is not listed or found in
// eu-west-1.
func awsRegionScope(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	east := sqs.NewFromConfig(awsConfig(inst, "us-east-1", fakeAWSKey))
	west := sqs.NewFromConfig(awsConfig(inst, "eu-west-1", fakeAWSKey))

	if _, err := east.CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: aws.String("g20-queue")}); err != nil {
		return fmt.Errorf("CreateQueue: %w", err)
	}

	if _, err := east.GetQueueUrl(ctx, &sqs.GetQueueUrlInput{QueueName: aws.String("g20-queue")}); err != nil {
		return fmt.Errorf("GetQueueUrl in us-east-1: %w", err)
	}

	list, err := west.ListQueues(ctx, &sqs.ListQueuesInput{})
	if err != nil {
		return fmt.Errorf("ListQueues in eu-west-1: %w", err)
	}

	if len(list.QueueUrls) != 0 {
		return fmt.Errorf("%w: eu-west-1 lists %v, want no queue", errUnexpected, list.QueueUrls)
	}

	if _, err := west.GetQueueUrl(ctx, &sqs.GetQueueUrlInput{QueueName: aws.String("g20-queue")}); err == nil {
		return fmt.Errorf("%w: eu-west-1 finds the us-east-1 queue", errUnexpected)
	}

	return nil
}

// awsIAMGlobal is G21a: IAM is global, so a role made through us-east-1 is
// read through any region.
func awsIAMGlobal(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	if _, err := iam.NewFromConfig(awsConfig(inst, "us-east-1", fakeAWSKey)).CreateRole(ctx, &iam.CreateRoleInput{
		RoleName: aws.String("g21a-role"), AssumeRolePolicyDocument: aws.String(trustEC2),
	}); err != nil {
		return fmt.Errorf("CreateRole: %w", err)
	}

	for _, region := range []string{"eu-west-1", "ap-southeast-2"} {
		out, err := iam.NewFromConfig(awsConfig(inst, region, fakeAWSKey)).GetRole(ctx, &iam.GetRoleInput{RoleName: aws.String("g21a-role")})
		if err != nil {
			return fmt.Errorf("GetRole through %s: %w", region, err)
		}

		if aws.ToString(out.Role.RoleName) != "g21a-role" {
			return fmt.Errorf("%w: GetRole through %s = %q", errUnexpected, region, aws.ToString(out.Role.RoleName))
		}
	}

	return nil
}

// Two subscriptions passed with --azure-subscription.
const (
	scopeSubA = "aaaaaaaa-0000-0000-0000-000000000001"
	scopeSubB = "bbbbbbbb-0000-0000-0000-000000000002"
)

// azureSubscriptionScope is G22: a resource group made in subscription A is
// not read or listed in subscription B.
func azureSubscriptionScope(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	for _, sub := range []string{scopeSubA, scopeSubB} {
		if err := ensureAzureSubscription(ctx, inst, sub); err != nil {
			return err
		}
	}

	rgA, err := armresources.NewResourceGroupsClient(scopeSubA, sdkconfig.AzureCredential(), azureOpts(inst))
	if err != nil {
		return err
	}

	rgB, err := armresources.NewResourceGroupsClient(scopeSubB, sdkconfig.AzureCredential(), azureOpts(inst))
	if err != nil {
		return err
	}

	if _, err := rgA.CreateOrUpdate(ctx, "rg-g22", armresources.ResourceGroup{Location: to.Ptr("eastus")}, nil); err != nil {
		return fmt.Errorf("create in A: %w", err)
	}

	if _, err := rgA.Get(ctx, "rg-g22", nil); err != nil {
		return fmt.Errorf("get in A: %w", err)
	}

	_, err = rgB.Get(ctx, "rg-g22", nil)
	if err := wantAPIError("get in B", err, http.StatusNotFound, "ResourceGroupNotFound"); err != nil {
		return err
	}

	for pager := rgB.NewListPager(nil); pager.More(); {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return fmt.Errorf("list in B: %w", err)
		}

		for _, g := range page.Value {
			if g.Name != nil && *g.Name == "rg-g22" {
				return fmt.Errorf("%w: subscription B lists rg-g22", errUnexpected)
			}
		}
	}

	return nil
}

// gcpProjectScope is G23: a network made in project p1 is not read or listed
// in project p2.
func gcpProjectScope(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	for _, p := range []string{"g23-p1", "g23-p2"} {
		if err := sdkconfig.EnsureGCPProject(ctx, gcpOpts(inst, ""), p); err != nil {
			return err
		}
	}

	svc, err := compute.NewService(ctx, sdkconfig.GCP(inst.URL[servetest.GCP]+"/compute/v1/", nil, "")...)
	if err != nil {
		return err
	}

	if err := gcpInsertNetwork(ctx, svc, "g23-p1", "g23-net"); err != nil {
		return err
	}

	if _, err := svc.Networks.Get("g23-p1", "g23-net").Context(ctx).Do(); err != nil {
		return fmt.Errorf("get in p1: %w", err)
	}

	_, err = svc.Networks.Get("g23-p2", "g23-net").Context(ctx).Do()
	if err := wantAPIError("get in p2", err, http.StatusNotFound, ""); err != nil {
		return err
	}

	list, err := svc.Networks.List("g23-p2").Context(ctx).Do()
	if err != nil {
		return fmt.Errorf("list in p2: %w", err)
	}

	for _, n := range list.Items {
		if n.Name == "g23-net" {
			return fmt.Errorf("%w: project p2 lists g23-net", errUnexpected)
		}
	}

	return nil
}

// gcpInsertNetwork creates a custom-mode network and waits for its global
// operation.
func gcpInsertNetwork(ctx context.Context, svc *compute.Service, project, name string) error {
	op, err := svc.Networks.Insert(project, &compute.Network{Name: name, AutoCreateSubnetworks: false,
		ForceSendFields: []string{"AutoCreateSubnetworks"}}).Context(ctx).Do()
	if err != nil {
		return fmt.Errorf("insert network %s in %s: %w", name, project, err)
	}

	for op.Status != "DONE" {
		if op, err = svc.GlobalOperations.Wait(project, op.Name).Context(ctx).Do(); err != nil {
			return fmt.Errorf("wait for %s: %w", name, err)
		}
	}

	if op.Error != nil && len(op.Error.Errors) > 0 {
		return fmt.Errorf("%w: insert network %s: %s", errUnexpected, name, op.Error.Errors[0].Message)
	}

	return nil
}

// ociCompartmentScope is G24: a VCN is listed only in its own compartment.
func ociCompartmentScope(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	idc, vn, err := ociClients(inst)
	if err != nil {
		return err
	}

	comp := func(name string) (string, error) {
		out, err := idc.CreateCompartment(ctx, identity.CreateCompartmentRequest{CreateCompartmentDetails: identity.CreateCompartmentDetails{
			CompartmentId: common.String(config.DefaultTenancyOCID), Name: common.String(name), Description: common.String(name),
		}})
		if err != nil {
			return "", fmt.Errorf("CreateCompartment %s: %w", name, err)
		}

		return *out.Id, nil
	}

	c1, err := comp("g24-c1")
	if err != nil {
		return err
	}

	c2, err := comp("g24-c2")
	if err != nil {
		return err
	}

	vcn, err := vn.CreateVcn(ctx, core.CreateVcnRequest{CreateVcnDetails: core.CreateVcnDetails{
		CompartmentId: common.String(c1), CidrBlock: common.String("10.30.0.0/16"), DisplayName: common.String("g24-vcn"),
	}})
	if err != nil {
		return fmt.Errorf("CreateVcn: %w", err)
	}

	listed := func(compartment string) (bool, error) {
		out, err := vn.ListVcns(ctx, core.ListVcnsRequest{CompartmentId: common.String(compartment)})
		if err != nil {
			return false, fmt.Errorf("ListVcns: %w", err)
		}

		return slices.ContainsFunc(out.Items, func(v core.Vcn) bool { return *v.Id == *vcn.Id }), nil
	}

	if in1, err := listed(c1); err != nil || !in1 {
		return fmt.Errorf("%w: compartment 1 does not list the VCN (%v)", errUnexpected, err)
	}

	if in2, err := listed(c2); err != nil || in2 {
		return fmt.Errorf("%w: compartment 2 lists the VCN of compartment 1 (%v)", errUnexpected, err)
	}

	return nil
}

// ociClients are oci-go-sdk identity and virtual network clients for the OCI
// listener.
func ociClients(inst *servetest.Instance) (identity.IdentityClient, core.VirtualNetworkClient, error) {
	p, err := ociProvider()
	if err != nil {
		return identity.IdentityClient{}, core.VirtualNetworkClient{}, err
	}

	idc, err := identity.NewIdentityClientWithConfigurationProvider(p)
	if err != nil {
		return identity.IdentityClient{}, core.VirtualNetworkClient{}, err
	}

	idc.Host = inst.URL[servetest.OCI]

	vn, err := core.NewVirtualNetworkClientWithConfigurationProvider(p)
	if err != nil {
		return identity.IdentityClient{}, core.VirtualNetworkClient{}, err
	}

	vn.Host = inst.URL[servetest.OCI]

	return idc, vn, nil
}
