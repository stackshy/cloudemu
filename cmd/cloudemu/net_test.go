//go:build unix

package main

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/core"
	compute "google.golang.org/api/compute/v1"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestCLINet holds the `cloudemu net` rows.
func TestCLINet(t *testing.T) {
	runServeRows(t, []serveRow{
		{Name: "CL10", Leg: servetest.LegAWS, Run: cliNet},
		netIDsRow("azure", twoAzureVMs),
		netIDsRow("gcp", twoGCPInstances),
		netIDsRow("oci", twoOCIInstances),
		{
			Name: "cli/net-provider-not-running", Leg: servetest.LegOther,
			Opts: []servetest.Option{servetest.WithProviders(servetest.AWS)},
			Gap:  &servetest.Gap{Issues: []string{"H3"}, Symptom: `status 400, want \[404\]`},
			Run:  netProviderNotRunning,
		},
	})
}

// netIDsRow is one cloud of W03a-ids: with every cloud running, `cloudemu net
// can-connect` takes the instance ids that cloud's SDK returned and answers a
// verdict.
func netIDsRow(cloud string, two func(context.Context, *servetest.Instance) (string, string, error)) serveRow {
	return serveRow{
		Name: "cli/net-accepts-azure-gcp-oci-ids/" + cloud, Leg: servetest.LegOther,
		Opts: []servetest.Option{servetest.WithProviders(servetest.AWS, servetest.Azure, servetest.GCP, servetest.OCI)},
		Gap:  &servetest.Gap{Issues: []string{"H3"}, Symptom: `instance .* not found`},
		Run: func(t *testing.T, inst *servetest.Instance) error {
			ctx := t.Context()

			a, b, err := two(ctx, inst)
			if err != nil {
				return err
			}

			out, err := cloudemuVerb(ctx, inst, "net", "can-connect", a, b, "--port", "22")
			if err != nil {
				return err
			}

			if !strings.HasPrefix(out, "YES:") && !strings.HasPrefix(out, "NO:") {
				return fmt.Errorf("%w: can-connect of two %s instances = %q, want a verdict", errUnexpected, cloud, out)
			}

			return nil
		},
	}
}

// netProviderNotRunning asks for a provider serve does not run: 404 naming it.
func netProviderNotRunning(t *testing.T, inst *servetest.Instance) error {
	resp, err := rawCall(t.Context(), inst, http.MethodGet,
		inst.URL[servetest.AWS]+"/_cloudemu/net/can-connect?from=a&to=b&provider=gcp", "", nil)
	if err != nil {
		return err
	}

	if err := resp.want("can-connect with provider gcp", http.StatusNotFound); err != nil {
		return err
	}

	if msg, _ := resp.jsonField("error").(string); !strings.Contains(msg, "gcp") {
		return fmt.Errorf("%w: the 404 does not name gcp: %s", errUnexpected, resp.Body)
	}

	return nil
}

// cliNet is CL10: two EC2 instances in one subnet whose security group
// allows TCP 22 from the VPC; `cloudemu net can-connect` says YES on 22 and
// NO on a port the group does not open.
func cliNet(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	a, b, err := twoEC2Instances(ctx, inst)
	if err != nil {
		return err
	}

	for port, want := range map[string]string{"22": "YES", "3306": "NO"} {
		out, err := cloudemuVerb(ctx, inst, "net", "can-connect", a, b, "--port", port, "--protocol", "tcp")
		if err != nil {
			return err
		}

		if !strings.HasPrefix(out, want+":") {
			return fmt.Errorf("%w: can-connect on port %s = %q, want %s", errUnexpected, port, out, want)
		}
	}

	return nil
}

// twoEC2Instances creates a VPC, a subnet, a security group that allows TCP
// 22 from the VPC, and two instances in them.
func twoEC2Instances(ctx context.Context, inst *servetest.Instance) (string, string, error) {
	c := ec2.NewFromConfig(awsConfig(inst, "us-east-1", fakeAWSKey))

	vpc, err := c.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String("10.90.0.0/16")})
	if err != nil {
		return "", "", fmt.Errorf("CreateVpc: %w", err)
	}

	subnet, err := c.CreateSubnet(ctx, &ec2.CreateSubnetInput{VpcId: vpc.Vpc.VpcId, CidrBlock: aws.String("10.90.1.0/24")})
	if err != nil {
		return "", "", fmt.Errorf("CreateSubnet: %w", err)
	}

	sg, err := c.CreateSecurityGroup(ctx, &ec2.CreateSecurityGroupInput{
		GroupName: aws.String("cl10"), Description: aws.String("cl10"), VpcId: vpc.Vpc.VpcId,
	})
	if err != nil {
		return "", "", fmt.Errorf("CreateSecurityGroup: %w", err)
	}

	if _, err := c.AuthorizeSecurityGroupIngress(ctx, &ec2.AuthorizeSecurityGroupIngressInput{
		GroupId: sg.GroupId,
		IpPermissions: []ec2types.IpPermission{{
			IpProtocol: aws.String("tcp"), FromPort: aws.Int32(22), ToPort: aws.Int32(22),
			IpRanges: []ec2types.IpRange{{CidrIp: aws.String("10.90.0.0/16")}},
		}},
	}); err != nil {
		return "", "", fmt.Errorf("AuthorizeSecurityGroupIngress: %w", err)
	}

	run, err := c.RunInstances(ctx, &ec2.RunInstancesInput{
		ImageId: aws.String("ami-12345678"), InstanceType: ec2types.InstanceTypeT3Micro, MinCount: aws.Int32(2), MaxCount: aws.Int32(2),
		SubnetId: subnet.Subnet.SubnetId, SecurityGroupIds: []string{aws.ToString(sg.GroupId)},
	})
	if err != nil {
		return "", "", fmt.Errorf("RunInstances: %w", err)
	}

	if len(run.Instances) != 2 {
		return "", "", fmt.Errorf("%w: RunInstances started %d instances", errUnexpected, len(run.Instances))
	}

	return aws.ToString(run.Instances[0].InstanceId), aws.ToString(run.Instances[1].InstanceId), nil
}

// twoAzureVMs creates two VMs with armcompute and returns their ARM ids.
func twoAzureVMs(ctx context.Context, inst *servetest.Instance) (string, string, error) {
	const rg = "rg-net"

	ids := make([]string, 0, 2)

	for _, name := range []string{"net-a", "net-b"} {
		vms, err := createAzureVM(ctx, inst, rg, name)
		if err != nil {
			return "", "", err
		}

		vm, err := vms.Get(ctx, rg, name, nil)
		if err != nil {
			return "", "", fmt.Errorf("get %s: %w", name, err)
		}

		ids = append(ids, deref(vm.ID))
	}

	return ids[0], ids[1], nil
}

// twoGCPInstances inserts two instances in one network and returns their
// selfLinks.
func twoGCPInstances(ctx context.Context, inst *servetest.Instance) (string, string, error) {
	svc, err := compute.NewService(ctx, sdkconfig.GCP(inst.URL[servetest.GCP]+"/compute/v1/", nil, "")...)
	if err != nil {
		return "", "", err
	}

	if err := gcpInsertNetwork(ctx, svc, defaultProject, "net-ids"); err != nil {
		return "", "", err
	}

	links := make([]string, 0, 2)

	for _, name := range []string{"net-a", "net-b"} {
		if err := gcpInsertInstance(ctx, svc, defaultProject, name, "net-ids"); err != nil {
			return "", "", err
		}

		vm, err := svc.Instances.Get(defaultProject, gcpZone, name).Context(ctx).Do()
		if err != nil {
			return "", "", fmt.Errorf("get %s: %w", name, err)
		}

		links = append(links, vm.SelfLink)
	}

	return links[0], links[1], nil
}

// twoOCIInstances launches two instances in one subnet and returns their
// OCIDs.
func twoOCIInstances(ctx context.Context, inst *servetest.Instance) (string, string, error) {
	n, err := ociNetwork(inst)
	if err != nil {
		return "", "", err
	}

	vcn, err := n.CreateVcn(ctx, core.CreateVcnRequest{
		CreateVcnDetails: core.CreateVcnDetails{
			CompartmentId: common.String(config.DefaultTenancyOCID), CidrBlock: common.String("10.95.0.0/16"),
		},
		RequestMetadata: ociNoRetry(),
	})
	if err != nil {
		return "", "", fmt.Errorf("create VCN: %w", err)
	}

	subnet, err := n.CreateSubnet(ctx, core.CreateSubnetRequest{
		CreateSubnetDetails: core.CreateSubnetDetails{
			CompartmentId: common.String(config.DefaultTenancyOCID), VcnId: vcn.Id, CidrBlock: common.String("10.95.1.0/24"),
		},
		RequestMetadata: ociNoRetry(),
	})
	if err != nil {
		return "", "", fmt.Errorf("create subnet: %w", err)
	}

	ids := make([]string, 0, 2)

	for _, name := range []string{"net-a", "net-b"} {
		id, err := launchOCIInstance(ctx, inst, deref(subnet.Id), name)
		if err != nil {
			return "", "", err
		}

		ids = append(ids, id)
	}

	return ids[0], ids[1], nil
}

// launchOCIInstance launches a one-OCPU flexible instance in a subnet and
// returns its OCID.
func launchOCIInstance(ctx context.Context, inst *servetest.Instance, subnetID, name string) (string, error) {
	c, _, err := ociCompute(inst)
	if err != nil {
		return "", err
	}

	tenancy := common.String(config.DefaultTenancyOCID)

	images, err := c.ListImages(ctx, core.ListImagesRequest{CompartmentId: tenancy, RequestMetadata: ociNoRetry()})
	if err != nil {
		return "", fmt.Errorf("list images: %w", err)
	}

	vm, err := c.LaunchInstance(ctx, core.LaunchInstanceRequest{
		LaunchInstanceDetails: core.LaunchInstanceDetails{
			CompartmentId: tenancy, AvailabilityDomain: common.String(iscsiRowAD), DisplayName: common.String(name),
			Shape:             common.String(iscsiRowShape),
			ShapeConfig:       &core.LaunchInstanceShapeConfigDetails{Ocpus: common.Float32(1), MemoryInGBs: common.Float32(16)},
			SourceDetails:     core.InstanceSourceViaImageDetails{ImageId: images.Items[0].Id},
			CreateVnicDetails: &core.CreateVnicDetails{SubnetId: common.String(subnetID)},
		},
		RequestMetadata: ociNoRetry(),
	})
	if err != nil {
		return "", fmt.Errorf("launch %s: %w", name, err)
	}

	return deref(vm.Id), nil
}
