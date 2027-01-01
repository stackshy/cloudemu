package librarytest

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// Networking Enhancement Tests
func TestVPCPeering(t *testing.T) {
	ctx := context.Background()
	awsP := cloudemu.NewAWS()
	azureP := cloudemu.NewAzure()
	gcpP := cloudemu.NewGCP()

	providers := []struct {
		name string
		d    netdriver.Networking
	}{
		{"AWS", awsP.VPC},
		{"Azure", azureP.VNet},
		{"GCP", gcpP.VPC},
	}

	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			vpc1, err := p.d.CreateVPC(ctx, netdriver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
			if err != nil {
				t.Fatalf("CreateVPC 1: %v", err)
			}
			vpc2, err := p.d.CreateVPC(ctx, netdriver.VPCConfig{CIDRBlock: "10.1.0.0/16"})
			if err != nil {
				t.Fatalf("CreateVPC 2: %v", err)
			}

			// Create peering
			peering, err := p.d.CreatePeeringConnection(ctx, netdriver.PeeringConfig{
				RequesterVPC: vpc1.ID,
				AccepterVPC:  vpc2.ID,
				Tags:         map[string]string{"env": "test"},
			})
			if err != nil {
				t.Fatalf("CreatePeeringConnection: %v", err)
			}
			if peering.Status != "pending-acceptance" {
				t.Errorf("expected pending-acceptance, got %s", peering.Status)
			}

			// Accept
			err = p.d.AcceptPeeringConnection(ctx, peering.ID)
			if err != nil {
				t.Fatalf("AcceptPeeringConnection: %v", err)
			}

			// Describe
			peers, err := p.d.DescribePeeringConnections(ctx, []string{peering.ID})
			if err != nil {
				t.Fatalf("DescribePeeringConnections: %v", err)
			}
			if len(peers) != 1 {
				t.Fatalf("expected 1 peering, got %d", len(peers))
			}
			if peers[0].Status != "active" {
				t.Errorf("expected active, got %s", peers[0].Status)
			}

			// Delete
			err = p.d.DeletePeeringConnection(ctx, peering.ID)
			if err != nil {
				t.Fatalf("DeletePeeringConnection: %v", err)
			}
		})
	}
}

func TestNATGateway(t *testing.T) {
	ctx := context.Background()
	awsP := cloudemu.NewAWS()
	azureP := cloudemu.NewAzure()
	gcpP := cloudemu.NewGCP()

	providers := []struct {
		name string
		d    netdriver.Networking
	}{
		{"AWS", awsP.VPC},
		{"Azure", azureP.VNet},
		{"GCP", gcpP.VPC},
	}

	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			vpcInfo, err := p.d.CreateVPC(ctx, netdriver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
			if err != nil {
				t.Fatalf("CreateVPC: %v", err)
			}

			subnet, err := p.d.CreateSubnet(ctx, netdriver.SubnetConfig{
				VPCID:     vpcInfo.ID,
				CIDRBlock: "10.0.1.0/24",
			})
			if err != nil {
				t.Fatalf("CreateSubnet: %v", err)
			}

			// A private NAT gateway needs no Elastic IP, so this cross-provider CRUD
			// check stays uniform: AWS requires an AllocationId only for a public one.
			nat, err := p.d.CreateNATGateway(ctx, netdriver.NATGatewayConfig{
				SubnetID:         subnet.ID,
				ConnectivityType: "private",
				Tags:             map[string]string{"env": "test"},
			})
			if err != nil {
				t.Fatalf("CreateNATGateway: %v", err)
			}
			if nat.SubnetID != subnet.ID {
				t.Errorf("expected subnet %s, got %s", subnet.ID, nat.SubnetID)
			}

			// Describe
			nats, err := p.d.DescribeNATGateways(ctx, []string{nat.ID})
			if err != nil {
				t.Fatalf("DescribeNATGateways: %v", err)
			}
			if len(nats) != 1 {
				t.Fatalf("expected 1 NAT gateway, got %d", len(nats))
			}

			// Delete
			err = p.d.DeleteNATGateway(ctx, nat.ID)
			if err != nil {
				t.Fatalf("DeleteNATGateway: %v", err)
			}
		})
	}
}

func TestFlowLogs(t *testing.T) {
	ctx := context.Background()
	awsP := cloudemu.NewAWS()
	azureP := cloudemu.NewAzure()
	gcpP := cloudemu.NewGCP()

	providers := []struct {
		name string
		d    netdriver.Networking
	}{
		{"AWS", awsP.VPC},
		{"Azure", azureP.VNet},
		{"GCP", gcpP.VPC},
	}

	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			vpcInfo, err := p.d.CreateVPC(ctx, netdriver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
			if err != nil {
				t.Fatalf("CreateVPC: %v", err)
			}

			fl, err := p.d.CreateFlowLog(ctx, netdriver.FlowLogConfig{
				ResourceID:   vpcInfo.ID,
				ResourceType: "VPC",
				TrafficType:  "ALL",
				Tags:         map[string]string{"env": "test"},
			})
			if err != nil {
				t.Fatalf("CreateFlowLog: %v", err)
			}
			if fl.Status != "ACTIVE" {
				t.Errorf("expected ACTIVE, got %s", fl.Status)
			}

			// Describe
			fls, err := p.d.DescribeFlowLogs(ctx, []string{fl.ID})
			if err != nil {
				t.Fatalf("DescribeFlowLogs: %v", err)
			}
			if len(fls) != 1 {
				t.Fatalf("expected 1 flow log, got %d", len(fls))
			}

			// GetFlowLogRecords
			records, err := p.d.GetFlowLogRecords(ctx, fl.ID, 10)
			if err != nil {
				t.Fatalf("GetFlowLogRecords: %v", err)
			}
			// May be empty initially, that's ok
			_ = records

			// Delete
			err = p.d.DeleteFlowLog(ctx, fl.ID)
			if err != nil {
				t.Fatalf("DeleteFlowLog: %v", err)
			}
		})
	}
}

func TestRouteTables(t *testing.T) {
	ctx := context.Background()
	awsP := cloudemu.NewAWS()
	azureP := cloudemu.NewAzure()
	gcpP := cloudemu.NewGCP()

	providers := []struct {
		name string
		d    netdriver.Networking
	}{
		{"AWS", awsP.VPC},
		{"Azure", azureP.VNet},
		{"GCP", gcpP.VPC},
	}

	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			vpcInfo, err := p.d.CreateVPC(ctx, netdriver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
			if err != nil {
				t.Fatalf("CreateVPC: %v", err)
			}

			rt, err := p.d.CreateRouteTable(ctx, netdriver.RouteTableConfig{
				VPCID: vpcInfo.ID,
				Tags:  map[string]string{"env": "test"},
			})
			if err != nil {
				t.Fatalf("CreateRouteTable: %v", err)
			}
			if rt.VPCID != vpcInfo.ID {
				t.Errorf("expected VPC %s, got %s", vpcInfo.ID, rt.VPCID)
			}

			// Create route. The AWS provider validates that the gateway target
			// exists, so attach a real internet gateway to point the route at.
			igw, err := p.d.CreateInternetGateway(ctx, netdriver.InternetGatewayConfig{})
			if err != nil {
				t.Fatalf("CreateInternetGateway: %v", err)
			}
			if err = p.d.AttachInternetGateway(ctx, igw.ID, vpcInfo.ID); err != nil {
				t.Fatalf("AttachInternetGateway: %v", err)
			}

			err = p.d.CreateRoute(ctx, rt.ID, "0.0.0.0/0", igw.ID, "gateway")
			if err != nil {
				t.Fatalf("CreateRoute: %v", err)
			}

			// Describe
			rts, err := p.d.DescribeRouteTables(ctx, []string{rt.ID})
			if err != nil {
				t.Fatalf("DescribeRouteTables: %v", err)
			}
			if len(rts) != 1 {
				t.Fatalf("expected 1 route table, got %d", len(rts))
			}
			if len(rts[0].Routes) < 1 {
				t.Errorf("expected at least 1 route, got %d", len(rts[0].Routes))
			}

			// Delete route
			err = p.d.DeleteRoute(ctx, rt.ID, "0.0.0.0/0")
			if err != nil {
				t.Fatalf("DeleteRoute: %v", err)
			}

			// Delete route table
			err = p.d.DeleteRouteTable(ctx, rt.ID)
			if err != nil {
				t.Fatalf("DeleteRouteTable: %v", err)
			}
		})
	}
}

func TestNetworkACLs(t *testing.T) {
	ctx := context.Background()
	awsP := cloudemu.NewAWS()
	azureP := cloudemu.NewAzure()
	gcpP := cloudemu.NewGCP()

	providers := []struct {
		name string
		d    netdriver.Networking
	}{
		{"AWS", awsP.VPC},
		{"Azure", azureP.VNet},
		{"GCP", gcpP.VPC},
	}

	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			vpcInfo, err := p.d.CreateVPC(ctx, netdriver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
			if err != nil {
				t.Fatalf("CreateVPC: %v", err)
			}

			acl, err := p.d.CreateNetworkACL(ctx, vpcInfo.ID, map[string]string{"env": "test"})
			if err != nil {
				t.Fatalf("CreateNetworkACL: %v", err)
			}
			if acl.VPCID != vpcInfo.ID {
				t.Errorf("expected VPC %s, got %s", vpcInfo.ID, acl.VPCID)
			}

			// Add rule
			err = p.d.AddNetworkACLRule(ctx, acl.ID, &netdriver.NetworkACLRule{
				RuleNumber: 100,
				Protocol:   "tcp",
				Action:     "allow",
				CIDR:       "0.0.0.0/0",
				FromPort:   80,
				ToPort:     80,
				Egress:     false,
			})
			if err != nil {
				t.Fatalf("AddNetworkACLRule: %v", err)
			}

			// Describe
			acls, err := p.d.DescribeNetworkACLs(ctx, []string{acl.ID})
			if err != nil {
				t.Fatalf("DescribeNetworkACLs: %v", err)
			}
			if len(acls) != 1 {
				t.Fatalf("expected 1 ACL, got %d", len(acls))
			}
			if len(acls[0].Rules) < 1 {
				t.Errorf("expected at least 1 rule, got %d", len(acls[0].Rules))
			}

			// Remove rule
			err = p.d.RemoveNetworkACLRule(ctx, acl.ID, 100, false)
			if err != nil {
				t.Fatalf("RemoveNetworkACLRule: %v", err)
			}

			// Delete ACL
			err = p.d.DeleteNetworkACL(ctx, acl.ID)
			if err != nil {
				t.Fatalf("DeleteNetworkACL: %v", err)
			}
		})
	}
}

func TestInternetGatewayAWS(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()

	// Create VPC first.
	vpc, err := p.VPC.CreateVPC(ctx, netdriver.VPCConfig{
		CIDRBlock: "10.0.0.0/16",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Create internet gateway.
	igw, err := p.VPC.CreateInternetGateway(ctx, netdriver.InternetGatewayConfig{
		Tags: map[string]string{"env": "test"},
	})
	if err != nil {
		t.Fatal(err)
	}

	if igw.State != "detached" {
		t.Errorf("expected detached, got %s", igw.State)
	}

	// Attach to VPC.
	if err := p.VPC.AttachInternetGateway(ctx, igw.ID, vpc.ID); err != nil {
		t.Fatal(err)
	}

	// Describe and verify attached state.
	igws, err := p.VPC.DescribeInternetGateways(ctx, []string{igw.ID})
	if err != nil {
		t.Fatal(err)
	}

	if len(igws) != 1 {
		t.Fatalf("expected 1 igw, got %d", len(igws))
	}

	if igws[0].State != "attached" {
		t.Errorf("expected attached, got %s", igws[0].State)
	}

	if igws[0].VpcID != vpc.ID {
		t.Errorf("expected vpc %s, got %s", vpc.ID, igws[0].VpcID)
	}

	// Cannot delete while attached.
	err = p.VPC.DeleteInternetGateway(ctx, igw.ID)
	if err == nil {
		t.Error("expected error deleting attached igw")
	}

	// Detach then delete.
	if err := p.VPC.DetachInternetGateway(ctx, igw.ID, vpc.ID); err != nil {
		t.Fatal(err)
	}

	if err := p.VPC.DeleteInternetGateway(ctx, igw.ID); err != nil {
		t.Fatal(err)
	}

	// Verify gone: only the account/region's seeded default internet gateway
	// (attached to the seeded default VPC) remains.
	igws, err = p.VPC.DescribeInternetGateways(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}

	if len(igws) != 1 {
		t.Errorf("expected 1 igw (the seeded default), got %d", len(igws))
	}
}

func TestElasticIPAWS(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()

	// Allocate EIP.
	eip, err := p.VPC.AllocateAddress(ctx, netdriver.ElasticIPConfig{
		Tags: map[string]string{"env": "test"},
	})
	if err != nil {
		t.Fatal(err)
	}

	if eip.PublicIP == "" {
		t.Error("expected public IP")
	}

	if eip.AllocationID == "" {
		t.Error("expected allocation ID")
	}

	// An instance that does not exist is refused.
	_, err = p.VPC.AssociateAddress(
		ctx, eip.AllocationID, netdriver.AssociateAddressInput{InstanceID: "i-12345"},
	)
	if !cerrors.IsNotFound(err) {
		t.Errorf("associate with an unknown instance: %v, want NotFound", err)
	}

	instances, err := p.EC2.RunInstances(ctx, computedriver.InstanceConfig{ImageID: "ami-test", InstanceType: "t2.micro"}, 1)
	if err != nil {
		t.Fatal(err)
	}

	instanceID := instances[0].ID

	// Associate with instance.
	assocID, err := p.VPC.AssociateAddress(
		ctx, eip.AllocationID, netdriver.AssociateAddressInput{InstanceID: instanceID},
	)
	if err != nil {
		t.Fatal(err)
	}

	if assocID == "" {
		t.Error("expected association ID")
	}

	// Describe and verify association.
	eips, err := p.VPC.DescribeAddresses(
		ctx, []string{eip.AllocationID},
	)
	if err != nil {
		t.Fatal(err)
	}

	if len(eips) != 1 {
		t.Fatalf("expected 1 eip, got %d", len(eips))
	}

	if eips[0].InstanceID != instanceID {
		t.Errorf("expected %s, got %s", instanceID, eips[0].InstanceID)
	}

	// Cannot release while associated.
	err = p.VPC.ReleaseAddress(ctx, eip.AllocationID)
	if err == nil {
		t.Error("expected error releasing associated eip")
	}

	// Disassociate then release.
	if err := p.VPC.DisassociateAddress(ctx, assocID); err != nil {
		t.Fatal(err)
	}

	if err := p.VPC.ReleaseAddress(ctx, eip.AllocationID); err != nil {
		t.Fatal(err)
	}

	// Verify gone.
	eips, err = p.VPC.DescribeAddresses(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}

	if len(eips) != 0 {
		t.Errorf("expected 0 eips, got %d", len(eips))
	}
}

func TestRouteTableAssociationAWS(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()

	// Create VPC, subnet, route table.
	vpc, err := p.VPC.CreateVPC(ctx, netdriver.VPCConfig{
		CIDRBlock: "10.0.0.0/16",
	})
	if err != nil {
		t.Fatal(err)
	}

	subnet, err := p.VPC.CreateSubnet(ctx, netdriver.SubnetConfig{
		VPCID:     vpc.ID,
		CIDRBlock: "10.0.1.0/24",
	})
	if err != nil {
		t.Fatal(err)
	}

	rt, err := p.VPC.CreateRouteTable(ctx, netdriver.RouteTableConfig{
		VPCID: vpc.ID,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Associate route table with subnet.
	assoc, err := p.VPC.AssociateRouteTable(
		ctx, rt.ID, subnet.ID,
	)
	if err != nil {
		t.Fatal(err)
	}

	if assoc.RouteTableID != rt.ID {
		t.Errorf("expected rt %s, got %s", rt.ID, assoc.RouteTableID)
	}

	if assoc.SubnetID != subnet.ID {
		t.Errorf(
			"expected subnet %s, got %s",
			subnet.ID, assoc.SubnetID,
		)
	}

	// Disassociate.
	if err := p.VPC.DisassociateRouteTable(ctx, assoc.ID); err != nil {
		t.Fatal(err)
	}

	// Disassociate again should fail.
	err = p.VPC.DisassociateRouteTable(ctx, assoc.ID)
	if err == nil {
		t.Error("expected error on double disassociate")
	}
}

func TestInternetGatewayAzure(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAzure()

	vpc, err := p.VNet.CreateVPC(ctx, netdriver.VPCConfig{
		CIDRBlock: "10.0.0.0/16",
	})
	if err != nil {
		t.Fatal(err)
	}

	igw, err := p.VNet.CreateInternetGateway(
		ctx, netdriver.InternetGatewayConfig{},
	)
	if err != nil {
		t.Fatal(err)
	}

	if igw.State != "detached" {
		t.Errorf("expected detached, got %s", igw.State)
	}

	if err := p.VNet.AttachInternetGateway(ctx, igw.ID, vpc.ID); err != nil {
		t.Fatal(err)
	}

	if err := p.VNet.DetachInternetGateway(ctx, igw.ID, vpc.ID); err != nil {
		t.Fatal(err)
	}

	if err := p.VNet.DeleteInternetGateway(ctx, igw.ID); err != nil {
		t.Fatal(err)
	}
}

func TestInternetGatewayGCP(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewGCP()

	vpc, err := p.VPC.CreateVPC(ctx, netdriver.VPCConfig{
		CIDRBlock: "10.0.0.0/16",
	})
	if err != nil {
		t.Fatal(err)
	}

	igw, err := p.VPC.CreateInternetGateway(
		ctx, netdriver.InternetGatewayConfig{},
	)
	if err != nil {
		t.Fatal(err)
	}

	if igw.State != "detached" {
		t.Errorf("expected detached, got %s", igw.State)
	}

	if err := p.VPC.AttachInternetGateway(ctx, igw.ID, vpc.ID); err != nil {
		t.Fatal(err)
	}

	if err := p.VPC.DetachInternetGateway(ctx, igw.ID, vpc.ID); err != nil {
		t.Fatal(err)
	}

	if err := p.VPC.DeleteInternetGateway(ctx, igw.ID); err != nil {
		t.Fatal(err)
	}
}

// ─── VPC Endpoints ────────────────────────────────────────────

func TestVPCEndpointAWS(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()
	testVPCEndpointOperations(t, ctx, p.VPC)
}

func TestVPCEndpointAzure(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAzure()
	testVPCEndpointOperations(t, ctx, p.VNet)
}

func TestVPCEndpointGCP(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewGCP()
	testVPCEndpointOperations(t, ctx, p.VPC)
}

func testVPCEndpointOperations(
	t *testing.T, ctx context.Context, d netdriver.Networking,
) {
	t.Helper()

	// Create VPC first.
	vpc, err := d.CreateVPC(ctx, netdriver.VPCConfig{
		CIDRBlock: "10.0.0.0/16",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Create endpoint.
	ep, err := d.CreateVPCEndpoint(ctx, netdriver.VPCEndpointConfig{
		VPCID:        vpc.ID,
		ServiceName:  "com.amazonaws.us-east-1.s3",
		EndpointType: "Gateway",
		SubnetIDs:    []string{"subnet-1"},
		Tags:         map[string]string{"env": "test"},
	})
	if err != nil {
		t.Fatal(err)
	}

	if ep.State != "available" {
		t.Errorf("expected available, got %s", ep.State)
	}

	if ep.VPCID != vpc.ID {
		t.Errorf("expected vpc %s, got %s", vpc.ID, ep.VPCID)
	}

	if ep.ServiceName != "com.amazonaws.us-east-1.s3" {
		t.Errorf("expected s3 service, got %s", ep.ServiceName)
	}

	// Describe all.
	eps, err := d.DescribeVPCEndpoints(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}

	if len(eps) != 1 {
		t.Fatalf("expected 1 endpoint, got %d", len(eps))
	}

	// Describe by ID.
	eps, err = d.DescribeVPCEndpoints(ctx, []string{ep.ID})
	if err != nil {
		t.Fatal(err)
	}

	if len(eps) != 1 {
		t.Fatalf("expected 1 endpoint, got %d", len(eps))
	}

	if eps[0].ID != ep.ID {
		t.Errorf("expected %s, got %s", ep.ID, eps[0].ID)
	}

	// Modify endpoint.
	modified, err := d.ModifyVPCEndpoint(ctx, ep.ID, netdriver.VPCEndpointConfig{
		SubnetIDs: []string{"subnet-2", "subnet-3"},
		Tags:      map[string]string{"env": "prod"},
	})
	if err != nil {
		t.Fatal(err)
	}

	if len(modified.SubnetIDs) != 2 {
		t.Errorf("expected 2 subnets, got %d", len(modified.SubnetIDs))
	}

	if modified.Tags["env"] != "prod" {
		t.Errorf("expected tag env=prod, got %q", modified.Tags["env"])
	}

	// Modify nonexistent.
	_, err = d.ModifyVPCEndpoint(ctx, "vpce-nonexistent", netdriver.VPCEndpointConfig{
		SubnetIDs: []string{"subnet-1"},
	})
	if !cerrors.IsNotFound(err) {
		t.Errorf("expected NotFound, got %v", err)
	}

	// Delete endpoint.
	if err := d.DeleteVPCEndpoint(ctx, ep.ID); err != nil {
		t.Fatal(err)
	}

	// Verify gone.
	eps, err = d.DescribeVPCEndpoints(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}

	if len(eps) != 0 {
		t.Errorf("expected 0 endpoints, got %d", len(eps))
	}

	// Delete nonexistent.
	err = d.DeleteVPCEndpoint(ctx, ep.ID)
	if !cerrors.IsNotFound(err) {
		t.Errorf("expected NotFound, got %v", err)
	}

	// Create with missing VPC ID.
	_, err = d.CreateVPCEndpoint(ctx, netdriver.VPCEndpointConfig{
		ServiceName: "svc",
	})
	if !cerrors.IsInvalidArgument(err) {
		t.Errorf("expected InvalidArgument, got %v", err)
	}

	// Create with missing service name.
	_, err = d.CreateVPCEndpoint(ctx, netdriver.VPCEndpointConfig{
		VPCID: vpc.ID,
	})
	if !cerrors.IsInvalidArgument(err) {
		t.Errorf("expected InvalidArgument, got %v", err)
	}

	// Create with nonexistent VPC.
	_, err = d.CreateVPCEndpoint(ctx, netdriver.VPCEndpointConfig{
		VPCID:       "vpc-nonexistent",
		ServiceName: "svc",
	})
	if !cerrors.IsNotFound(err) {
		t.Errorf("expected NotFound, got %v", err)
	}
}

// TestIPAMMetricsFromLibrary reads the AWS/IPAM metrics through the driver,
// without a wire server, and puts an alarm on one.
func TestIPAMMetricsFromLibrary(t *testing.T) {
	ctx := t.Context()
	clock := config.NewFakeClock(time.Date(2026, time.March, 4, 12, 0, 30, 0, time.UTC))
	p := cloudemu.NewAWS(config.WithClock(clock))

	v, err := p.VPC.CreateVPC(ctx, netdriver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	if err != nil {
		t.Fatalf("CreateVPC: %v", err)
	}

	if _, err := p.VPC.CreateSubnet(ctx, netdriver.SubnetConfig{VPCID: v.ID, CIDRBlock: "10.0.0.0/17"}); err != nil {
		t.Fatalf("CreateSubnet: %v", err)
	}

	if _, err := p.VPC.CreateIpam(ctx, netdriver.IpamConfig{}); err != nil {
		t.Fatalf("CreateIpam: %v", err)
	}

	names, err := p.CloudWatch.ListMetrics(ctx, netdriver.IpamMetricNamespace)
	if err != nil {
		t.Fatalf("ListMetrics: %v", err)
	}

	if !slices.Contains(names, "VpcIPUsage") || !slices.Contains(names, "TotalActiveIpCount") {
		t.Errorf("ListMetrics = %v, want VpcIPUsage and TotalActiveIpCount", names)
	}

	dims := map[string]string{"VpcID": v.ID, "AddressFamily": "IPv4", "Region": "us-east-1"}

	res, err := p.CloudWatch.GetMetricData(ctx, mondriver.GetMetricInput{
		Namespace: netdriver.IpamMetricNamespace, MetricName: "VpcIPUsage", Dimensions: dims,
		StartTime: clock.Now().Add(-time.Hour), EndTime: clock.Now(), Period: 60, Stat: "Average",
	})
	if err != nil {
		t.Fatalf("GetMetricData: %v", err)
	}

	if len(res.Values) != 1 || res.Values[0] != 50 || res.Unit != "Percent" {
		t.Errorf("GetMetricData = %+v, want one datapoint of 50 Percent", res)
	}

	if err := p.CloudWatch.CreateAlarm(ctx, mondriver.AlarmConfig{
		Name: "vpc-full", Namespace: netdriver.IpamMetricNamespace, MetricName: "VpcIPUsage", Dimensions: dims,
		ComparisonOperator: "GreaterThanThreshold", Threshold: 40, Period: 60, EvaluationPeriods: 2, Stat: "Average",
	}); err != nil {
		t.Fatalf("CreateAlarm: %v", err)
	}

	alarms, err := p.CloudWatch.DescribeAlarms(ctx, []string{"vpc-full"})
	if err != nil || len(alarms) != 1 || alarms[0].State != "ALARM" {
		t.Errorf("DescribeAlarms = %+v, %v, want vpc-full in ALARM", alarms, err)
	}
}
