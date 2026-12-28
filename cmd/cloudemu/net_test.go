//go:build unix

package main

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"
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
		netVerdictRow("azure-nsg", azureNSGVerdicts),
		netVerdictRow("gcp-firewall", gcpFirewallVerdicts),
		netVerdictRow("oci-security-list", ociSecurityListVerdicts),
		{
			Name: "cli/net-provider-not-running", Leg: servetest.LegOther,
			Opts: []servetest.Option{servetest.WithProviders(servetest.AWS)},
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

// netVerdict is one question to `cloudemu net can-connect` and its answer.
type netVerdict struct {
	from, to, port string
	want           bool
}

// netVerdictRow is one cloud of W03a-verdicts: `cloudemu net can-connect` follows
// the packet rules that cloud's SDK wrote.
func netVerdictRow(kind string, setup func(context.Context, *servetest.Instance) ([]netVerdict, error)) serveRow {
	return serveRow{
		Name: "cli/net-nsg-firewall-security-list/" + kind, Leg: servetest.LegOther,
		Opts: []servetest.Option{servetest.WithProviders(servetest.AWS, servetest.Azure, servetest.GCP, servetest.OCI)},
		Run: func(t *testing.T, inst *servetest.Instance) error {
			ctx := t.Context()

			verdicts, err := setup(ctx, inst)
			if err != nil {
				return err
			}

			for _, v := range verdicts {
				out, err := cloudemuVerb(ctx, inst, "net", "can-connect", v.from, v.to, "--port", v.port, "--protocol", "tcp")
				if err != nil {
					return err
				}

				if got := strings.HasPrefix(out, "YES:"); got != v.want {
					return fmt.Errorf("%w: port %s: verdict %t, want %t: %s", errUnexpected, v.port, got, v.want, out)
				}
			}

			return nil
		},
	}
}

// azureNSGVerdicts puts two VMs in one subnet. The network security group on the
// interface of the second denies 22; that of the subnet denies 23.
func azureNSGVerdicts(ctx context.Context, inst *servetest.Instance) ([]netVerdict, error) {
	const rg, network, subnet = "rg-verdict", "verdict-vnet", "default"

	c, err := newAzureClients(ctx, inst)
	if err != nil {
		return nil, err
	}

	if err := c.group(ctx, rg); err != nil {
		return nil, err
	}

	if err := c.vnet(ctx, rg, network); err != nil {
		return nil, fmt.Errorf("vnet: %w", err)
	}

	onNIC, err := azureDenyNSG(ctx, inst, rg, "nic-nsg", "22")
	if err != nil {
		return nil, err
	}

	onSubnet, err := azureDenyNSG(ctx, inst, rg, "subnet-nsg", "23")
	if err != nil {
		return nil, err
	}

	subnets, err := armnetwork.NewSubnetsClient(azureSub, sdkconfig.AzureCredential(), azureOpts(inst))
	if err != nil {
		return nil, err
	}

	p, err := subnets.BeginCreateOrUpdate(ctx, rg, network, subnet, armnetwork.Subnet{
		Properties: &armnetwork.SubnetPropertiesFormat{
			AddressPrefix: to.Ptr("10.40.1.0/24"), NetworkSecurityGroup: &armnetwork.SecurityGroup{ID: onSubnet},
		},
	}, nil)
	if err != nil {
		return nil, fmt.Errorf("subnet: %w", err)
	}

	sub, err := p.PollUntilDone(ctx, azPollOpts())
	if err != nil {
		return nil, fmt.Errorf("subnet: %w", err)
	}

	from, err := azureVMInSubnet(ctx, inst, rg, "verdict-a", sub.ID, nil)
	if err != nil {
		return nil, err
	}

	dst, err := azureVMInSubnet(ctx, inst, rg, "verdict-b", sub.ID, onNIC)
	if err != nil {
		return nil, err
	}

	return []netVerdict{
		{from: from, to: dst, port: "22"},
		{from: from, to: dst, port: "23"},
		{from: from, to: dst, port: "443", want: true},
		{from: dst, to: from, port: "22", want: true},
	}, nil
}

// azureDenyNSG creates a network security group that denies one inbound port and
// returns its ARM id.
func azureDenyNSG(ctx context.Context, inst *servetest.Instance, rg, name, port string) (*string, error) {
	c, err := armnetwork.NewSecurityGroupsClient(azureSub, sdkconfig.AzureCredential(), azureOpts(inst))
	if err != nil {
		return nil, err
	}

	p, err := c.BeginCreateOrUpdate(ctx, rg, name, armnetwork.SecurityGroup{
		Location: to.Ptr("eastus"),
		Properties: &armnetwork.SecurityGroupPropertiesFormat{SecurityRules: []*armnetwork.SecurityRule{{
			Name: to.Ptr("deny-" + port),
			Properties: &armnetwork.SecurityRulePropertiesFormat{
				Priority: to.Ptr[int32](100), Direction: to.Ptr(armnetwork.SecurityRuleDirectionInbound),
				Access: to.Ptr(armnetwork.SecurityRuleAccessDeny), Protocol: to.Ptr(armnetwork.SecurityRuleProtocolTCP),
				SourceAddressPrefix: to.Ptr("*"), SourcePortRange: to.Ptr("*"),
				DestinationAddressPrefix: to.Ptr("*"), DestinationPortRange: to.Ptr(port),
			},
		}}},
	}, nil)
	if err != nil {
		return nil, fmt.Errorf("nsg %s: %w", name, err)
	}

	g, err := p.PollUntilDone(ctx, azPollOpts())
	if err != nil {
		return nil, fmt.Errorf("nsg %s: %w", name, err)
	}

	return g.ID, nil
}

// gcpFirewallVerdicts opens 80 to the instances with the tag web only.
func gcpFirewallVerdicts(ctx context.Context, inst *servetest.Instance) ([]netVerdict, error) {
	const network = "verdict-net"

	svc, err := compute.NewService(ctx, sdkconfig.GCP(inst.URL[servetest.GCP]+"/compute/v1/", nil, "")...)
	if err != nil {
		return nil, err
	}

	if err := gcpInsertNetwork(ctx, svc, defaultProject, network, true); err != nil {
		return nil, err
	}

	op, err := svc.Firewalls.Insert(defaultProject, &compute.Firewall{
		Name: "allow-web", Network: "global/networks/" + network, TargetTags: []string{"web"},
		SourceRanges: []string{"0.0.0.0/0"}, Allowed: []*compute.FirewallAllowed{{IPProtocol: "tcp", Ports: []string{"80"}}},
	}).Context(ctx).Do()
	if err != nil {
		return nil, fmt.Errorf("insert firewall: %w", err)
	}

	if _, err := svc.GlobalOperations.Wait(defaultProject, op.Name).Context(ctx).Do(); err != nil {
		return nil, fmt.Errorf("wait for the firewall: %w", err)
	}

	links := map[string]string{}

	for name, tags := range map[string][]string{"verdict-client": nil, "verdict-web": {"web"}, "verdict-other": {"db"}} {
		if err := gcpInsertVM(ctx, svc, defaultProject, &compute.Instance{
			Name: name, Tags: &compute.Tags{Items: tags},
			NetworkInterfaces: []*compute.NetworkInterface{{Network: "global/networks/" + network}},
		}); err != nil {
			return nil, err
		}

		vm, err := svc.Instances.Get(defaultProject, gcpZone, name).Context(ctx).Do()
		if err != nil {
			return nil, fmt.Errorf("get %s: %w", name, err)
		}

		links[name] = vm.SelfLink
	}

	return []netVerdict{
		{from: links["verdict-client"], to: links["verdict-web"], port: "80", want: true},
		{from: links["verdict-client"], to: links["verdict-other"], port: "80"},
		{from: links["verdict-client"], to: links["verdict-web"], port: "22"},
	}, nil
}

// ociSecurityListVerdicts uses the default security list of a VCN, which opens
// 22 and nothing else.
func ociSecurityListVerdicts(ctx context.Context, inst *servetest.Instance) ([]netVerdict, error) {
	a, b, err := twoOCIInstances(ctx, inst)
	if err != nil {
		return nil, err
	}

	return []netVerdict{{from: a, to: b, port: "22", want: true}, {from: a, to: b, port: "443"}}, nil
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

	if err := gcpInsertNetwork(ctx, svc, defaultProject, "net-ids", true); err != nil {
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
