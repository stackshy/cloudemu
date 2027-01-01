package vpc

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func newTestMock() *Mock {
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(fc), config.WithRegion("us-east-1"))
	return New(opts)
}

func createTestVPC(m *Mock) *driver.VPCInfo {
	info, _ := m.CreateVPC(context.Background(), driver.VPCConfig{
		CIDRBlock: "10.0.0.0/16",
		Tags:      map[string]string{"env": "test"},
	})
	return info
}

// attachTestIGW creates an internet gateway attached to vpcID and returns its id,
// for tests that need a real route target (CreateRoute validates target existence).
func attachTestIGW(t *testing.T, m *Mock, vpcID string) string {
	t.Helper()
	ctx := context.Background()

	igw, err := m.CreateInternetGateway(ctx, driver.InternetGatewayConfig{})
	requireNoError(t, err)
	requireNoError(t, m.AttachInternetGateway(ctx, igw.ID, vpcID))

	return igw.ID
}

func TestCreateVPC(t *testing.T) {
	tests := []struct {
		name      string
		cfg       driver.VPCConfig
		expectErr bool
	}{
		{name: "success", cfg: driver.VPCConfig{CIDRBlock: "10.0.0.0/16"}},
		{name: "smallest valid /28", cfg: driver.VPCConfig{CIDRBlock: "10.0.0.0/28"}},
		{name: "empty CIDR", cfg: driver.VPCConfig{}, expectErr: true},
		{name: "malformed CIDR", cfg: driver.VPCConfig{CIDRBlock: "not-a-cidr"}, expectErr: true},
		{name: "octet out of range", cfg: driver.VPCConfig{CIDRBlock: "300.0.0.0/16"}, expectErr: true},
		{name: "prefix out of range", cfg: driver.VPCConfig{CIDRBlock: "10.0.0.0/33"}, expectErr: true},
		{name: "netmask too broad", cfg: driver.VPCConfig{CIDRBlock: "10.0.0.0/8"}, expectErr: true},
		{name: "netmask too narrow", cfg: driver.VPCConfig{CIDRBlock: "10.0.0.0/29"}, expectErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMock()
			info, err := m.CreateVPC(context.Background(), tc.cfg)
			assertError(t, err, tc.expectErr)

			if tc.expectErr {
				return
			}

			assertNotEmpty(t, info.ID)
			assertEqual(t, tc.cfg.CIDRBlock, info.CIDRBlock)
			assertEqual(t, "available", info.State)
		})
	}
}

func TestCreateVPCInstanceTenancy(t *testing.T) {
	tests := []struct {
		name      string
		tenancy   string
		want      string
		expectErr bool
	}{
		{name: "unset defaults to default", tenancy: "", want: "default"},
		{name: "explicit default", tenancy: "default", want: "default"},
		{name: "dedicated round-trips", tenancy: "dedicated", want: "dedicated"},
		{name: "host rejected on create", tenancy: "host", expectErr: true},
		{name: "bogus rejected", tenancy: "bogus", expectErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMock()
			ctx := context.Background()

			info, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16", InstanceTenancy: tc.tenancy})
			assertError(t, err, tc.expectErr)

			if tc.expectErr {
				if !cerrors.IsInvalidArgument(err) {
					t.Fatalf("error = %v, want InvalidArgument", err)
				}
				return
			}

			assertEqual(t, tc.want, info.InstanceTenancy)

			vpcs, derr := m.DescribeVPCs(ctx, []string{info.ID})
			requireNoError(t, derr)
			assertEqual(t, tc.want, vpcs[0].InstanceTenancy)
		})
	}
}

func TestDeleteVPC(t *testing.T) {
	m := newTestMock()
	v := createTestVPC(m)

	requireNoError(t, m.DeleteVPC(context.Background(), v.ID))
	assertError(t, m.DeleteVPC(context.Background(), "vpc-nope"), true)
}

func TestDescribeVPCs(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	v1 := createTestVPC(m)
	v2 := createTestVPC(m)

	t.Run("all", func(t *testing.T) {
		// DescribeVPCs(nil) also returns the account/region's seeded default VPC,
		// so this checks both created VPCs are present rather than an exact count.
		vpcs, err := m.DescribeVPCs(ctx, nil)
		requireNoError(t, err)

		ids := map[string]bool{}
		for _, v := range vpcs {
			ids[v.ID] = true
		}

		if !ids[v1.ID] || !ids[v2.ID] {
			t.Fatalf("DescribeVPCs(nil) = %v, want both %s and %s present", vpcs, v1.ID, v2.ID)
		}
	})

	t.Run("by ID", func(t *testing.T) {
		vpcs, err := m.DescribeVPCs(ctx, []string{v1.ID})
		requireNoError(t, err)
		assertEqual(t, 1, len(vpcs))
		assertEqual(t, v1.ID, vpcs[0].ID)
	})

	t.Run("nonexistent ID", func(t *testing.T) {
		// Real EC2 returns InvalidVpcID.NotFound for an explicit missing ID,
		// not an empty success. Existence checks and Terraform drift rely on it.
		_, err := m.DescribeVPCs(ctx, []string{"vpc-nope"})
		assertError(t, err, true)
	})

	_ = v2 // used to create second VPC
}

func TestCreateSubnet(t *testing.T) {
	m := newTestMock()
	v := createTestVPC(m)

	tests := []struct {
		name      string
		cfg       driver.SubnetConfig
		expectErr bool
	}{
		{
			name: "success",
			cfg: driver.SubnetConfig{
				VPCID: v.ID, CIDRBlock: "10.0.1.0/24", AvailabilityZone: "us-east-1a",
			},
		},
		{name: "empty VPC ID", cfg: driver.SubnetConfig{CIDRBlock: "10.0.1.0/24"}, expectErr: true},
		{name: "empty CIDR", cfg: driver.SubnetConfig{VPCID: v.ID}, expectErr: true},
		{
			name:      "VPC not found",
			cfg:       driver.SubnetConfig{VPCID: "vpc-nope", CIDRBlock: "10.0.1.0/24"},
			expectErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			info, err := m.CreateSubnet(context.Background(), tc.cfg)
			assertError(t, err, tc.expectErr)

			if tc.expectErr {
				return
			}

			assertNotEmpty(t, info.ID)
			assertEqual(t, v.ID, info.VPCID)
			assertEqual(t, "available", info.State)
		})
	}
}

// TestCreateSubnetPicksZone: a subnet created without a zone lands in the first
// zone of the request's region.
func TestCreateSubnetPicksZone(t *testing.T) {
	tests := []struct {
		name      string
		region    string
		ctxRegion string
		zone      string
		want      string
	}{
		{name: "empty zone uses us-east-1a", region: "us-east-1", want: "us-east-1a"},
		{name: "empty zone uses eu-west-1a", region: "eu-west-1", want: "eu-west-1a"},
		{name: "request scope overrides configured region", region: "us-east-1", ctxRegion: "ap-south-1", want: "ap-south-1a"},
		{name: "explicit zone is preserved", region: "us-east-1", zone: "us-east-1c", want: "us-east-1c"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := New(config.NewOptions(
				config.WithClock(config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))),
				config.WithRegion(tc.region),
			))
			vpc := createTestVPC(m)

			ctx := context.Background()
			if tc.ctxRegion != "" {
				ctx = scope.WithRegion(ctx, tc.ctxRegion)
			}

			info, err := m.CreateSubnet(ctx, driver.SubnetConfig{
				VPCID:            vpc.ID,
				CIDRBlock:        vpc.CIDRBlock,
				AvailabilityZone: tc.zone,
			})
			assertError(t, err, false)
			assertEqual(t, tc.want, info.AvailabilityZone)

			subnets, err := m.DescribeSubnets(ctx, []string{info.ID})
			assertError(t, err, false)
			assertEqual(t, tc.want, subnets[0].AvailabilityZone)
		})
	}
}

func TestDeleteSubnet(t *testing.T) {
	m := newTestMock()
	v := createTestVPC(m)
	s, _ := m.CreateSubnet(context.Background(), driver.SubnetConfig{
		VPCID: v.ID, CIDRBlock: "10.0.1.0/24",
	})

	requireNoError(t, m.DeleteSubnet(context.Background(), s.ID))
	assertError(t, m.DeleteSubnet(context.Background(), "subnet-nope"), true)
}

func TestDescribeSubnets(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	v := createTestVPC(m)
	s1, _ := m.CreateSubnet(ctx, driver.SubnetConfig{VPCID: v.ID, CIDRBlock: "10.0.1.0/24"})
	s2, _ := m.CreateSubnet(ctx, driver.SubnetConfig{VPCID: v.ID, CIDRBlock: "10.0.2.0/24"})

	t.Run("all", func(t *testing.T) {
		// DescribeSubnets(nil) also returns the seeded default VPC's default
		// subnets, so this checks both created subnets are present rather than an
		// exact count.
		subnets, err := m.DescribeSubnets(ctx, nil)
		requireNoError(t, err)

		ids := map[string]bool{}
		for _, s := range subnets {
			ids[s.ID] = true
		}

		if !ids[s1.ID] || !ids[s2.ID] {
			t.Fatalf("DescribeSubnets(nil) = %v, want both %s and %s present", subnets, s1.ID, s2.ID)
		}
	})

	t.Run("by ID", func(t *testing.T) {
		subnets, err := m.DescribeSubnets(ctx, []string{s1.ID})
		requireNoError(t, err)
		assertEqual(t, 1, len(subnets))
	})

	t.Run("unknown ID", func(t *testing.T) {
		_, err := m.DescribeSubnets(ctx, []string{"subnet-nope"})
		assertError(t, err, true)
	})
}

func TestCreateSecurityGroup(t *testing.T) {
	m := newTestMock()
	v := createTestVPC(m)

	tests := []struct {
		name      string
		cfg       driver.SecurityGroupConfig
		expectErr bool
	}{
		{
			name: "success",
			cfg:  driver.SecurityGroupConfig{Name: "web-sg", Description: "Web SG", VPCID: v.ID},
		},
		{name: "empty name", cfg: driver.SecurityGroupConfig{VPCID: v.ID}, expectErr: true},
		{name: "empty VPC ID", cfg: driver.SecurityGroupConfig{Name: "sg"}, expectErr: true},
		{
			name:      "VPC not found",
			cfg:       driver.SecurityGroupConfig{Name: "sg", VPCID: "vpc-nope"},
			expectErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			info, err := m.CreateSecurityGroup(context.Background(), tc.cfg)
			assertError(t, err, tc.expectErr)

			if tc.expectErr {
				return
			}

			assertNotEmpty(t, info.ID)
			assertEqual(t, "web-sg", info.Name)
			assertEqual(t, v.ID, info.VPCID)
		})
	}
}

func TestDeleteSecurityGroup(t *testing.T) {
	m := newTestMock()
	v := createTestVPC(m)
	sg, _ := m.CreateSecurityGroup(context.Background(), driver.SecurityGroupConfig{
		Name: "sg", VPCID: v.ID,
	})

	requireNoError(t, m.DeleteSecurityGroup(context.Background(), sg.ID))
	assertError(t, m.DeleteSecurityGroup(context.Background(), "sg-nope"), true)
}

// defaultSG returns the auto-created "default" security group for a VPC.
func defaultSG(t *testing.T, m *Mock, vpcID string) driver.SecurityGroupInfo {
	t.Helper()

	sgs, err := m.DescribeSecurityGroups(context.Background(), nil)
	requireNoError(t, err)

	for _, sg := range sgs {
		if sg.VPCID == vpcID && sg.Name == defaultSGName {
			return sg
		}
	}

	t.Fatalf("vpc %s has no default security group: %+v", vpcID, sgs)

	return driver.SecurityGroupInfo{}
}

// TestCreateVPCCreatesDefaultSecurityGroup pins the group EC2 auto-creates with
// every VPC: name "default", allow-all egress, and a self-referencing ingress
// rule permitting all traffic between members of the group (no CIDR ingress).
func TestCreateVPCCreatesDefaultSecurityGroup(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	v := createTestVPC(m)

	// One default SG for the VPC just created, plus one for the seeded default
	// VPC every account/region starts with.
	sgs, err := m.DescribeSecurityGroups(ctx, nil)
	requireNoError(t, err)
	assertEqual(t, 2, len(sgs))

	sg := defaultSG(t, m, v.ID)
	assertEqual(t, defaultSGName, sg.Name)
	assertEqual(t, "default VPC security group", sg.Description)
	assertEqual(t, v.ID, sg.VPCID)

	assertEqual(t, 1, len(sg.EgressRules))
	assertEqual(t, "-1", sg.EgressRules[0].Protocol)
	assertEqual(t, "0.0.0.0/0", sg.EgressRules[0].CIDR)

	assertEqual(t, 1, len(sg.IngressRules))
	assertEqual(t, "-1", sg.IngressRules[0].Protocol)
	assertEqual(t, "", sg.IngressRules[0].CIDR)
	assertEqual(t, sg.ID, sg.IngressRules[0].ReferencedGroupID)
}

// TestDefaultSecurityGroupCannotBeDeleted pins Client.CannotDelete semantics:
// the default group refuses a direct delete with FailedPrecondition.
func TestDefaultSecurityGroupCannotBeDeleted(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	v := createTestVPC(m)

	sg := defaultSG(t, m, v.ID)

	err := m.DeleteSecurityGroup(ctx, sg.ID)
	assertError(t, err, true)

	if !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("want FailedPrecondition, got %v", err)
	}
}

// TestDeleteVPCRemovesDefaultSecurityGroup pins the cascade: the default group
// disappears with the VPC rather than stranding an undeletable row.
func TestDeleteVPCRemovesDefaultSecurityGroup(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	v := createTestVPC(m)

	requireNoError(t, m.DeleteVPC(ctx, v.ID))

	// Only the seeded default VPC's own default SG remains; the deleted VPC's
	// default SG went with it.
	sgs, err := m.DescribeSecurityGroups(ctx, nil)
	requireNoError(t, err)
	assertEqual(t, 1, len(sgs))
}

// TestDeleteVPCBlocksOnDependencies walks the resource types real EC2 refuses to
// delete a VPC around: each one blocks with DependencyViolation, and removing it
// lets the delete proceed. The auto-created default SG never blocks.
func TestDeleteVPCBlocksOnDependencies(t *testing.T) {
	ctx := context.Background()

	assertBlocks := func(t *testing.T, m *Mock, vpcID string) {
		t.Helper()

		err := m.DeleteVPC(ctx, vpcID)
		assertError(t, err, true)

		if !cerrors.IsFailedPrecondition(err) {
			t.Fatalf("want FailedPrecondition (DependencyViolation), got %v", err)
		}
	}

	t.Run("subnet", func(t *testing.T) {
		m := newTestMock()
		v := createTestVPC(m)

		sub, err := m.CreateSubnet(ctx, driver.SubnetConfig{VPCID: v.ID, CIDRBlock: "10.0.1.0/24"})
		requireNoError(t, err)

		assertBlocks(t, m, v.ID)
		requireNoError(t, m.DeleteSubnet(ctx, sub.ID))
		requireNoError(t, m.DeleteVPC(ctx, v.ID))
	})

	t.Run("non-default security group", func(t *testing.T) {
		m := newTestMock()
		v := createTestVPC(m)

		sg, err := m.CreateSecurityGroup(ctx, driver.SecurityGroupConfig{Name: "app", VPCID: v.ID})
		requireNoError(t, err)

		assertBlocks(t, m, v.ID)
		requireNoError(t, m.DeleteSecurityGroup(ctx, sg.ID))
		requireNoError(t, m.DeleteVPC(ctx, v.ID))
	})

	t.Run("non-main route table", func(t *testing.T) {
		m := newTestMock()
		v := createTestVPC(m)

		rt, err := m.CreateRouteTable(ctx, driver.RouteTableConfig{VPCID: v.ID})
		requireNoError(t, err)

		assertBlocks(t, m, v.ID)
		requireNoError(t, m.DeleteRouteTable(ctx, rt.ID))
		requireNoError(t, m.DeleteVPC(ctx, v.ID))
	})

	t.Run("network ACL", func(t *testing.T) {
		m := newTestMock()
		v := createTestVPC(m)

		acl, err := m.CreateNetworkACL(ctx, v.ID, nil)
		requireNoError(t, err)

		assertBlocks(t, m, v.ID)
		requireNoError(t, m.DeleteNetworkACL(ctx, acl.ID))
		requireNoError(t, m.DeleteVPC(ctx, v.ID))
	})

	t.Run("attached internet gateway", func(t *testing.T) {
		m := newTestMock()
		v := createTestVPC(m)

		igw, err := m.CreateInternetGateway(ctx, driver.InternetGatewayConfig{})
		requireNoError(t, err)
		requireNoError(t, m.AttachInternetGateway(ctx, igw.ID, v.ID))

		assertBlocks(t, m, v.ID)
		requireNoError(t, m.DetachInternetGateway(ctx, igw.ID, v.ID))
		requireNoError(t, m.DeleteVPC(ctx, v.ID))
	})
}

// TestDeleteVPCNotBlockedByActivePeering pins the real-EC2 rule that an active
// peering connection is deleted alongside the VPC and never blocks the delete.
func TestDeleteVPCNotBlockedByActivePeering(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	a := createTestVPC(m)

	b, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.1.0.0/16"})
	requireNoError(t, err)

	p, err := m.CreatePeeringConnection(ctx, driver.PeeringConfig{RequesterVPC: a.ID, AccepterVPC: b.ID})
	requireNoError(t, err)
	requireNoError(t, m.AcceptPeeringConnection(ctx, p.ID))

	// The active peering does not block the delete; it transitions to deleted.
	requireNoError(t, m.DeleteVPC(ctx, a.ID))

	peers, err := m.DescribePeeringConnections(ctx, []string{p.ID})
	requireNoError(t, err)
	assertEqual(t, 1, len(peers))
	assertEqual(t, PeeringStatusDeleted, peers[0].Status)
}

func TestDescribeSecurityGroups(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	v := createTestVPC(m)
	sg1, _ := m.CreateSecurityGroup(ctx, driver.SecurityGroupConfig{Name: "sg1", VPCID: v.ID})
	_, _ = m.CreateSecurityGroup(ctx, driver.SecurityGroupConfig{Name: "sg2", VPCID: v.ID})

	t.Run("all", func(t *testing.T) {
		sgs, err := m.DescribeSecurityGroups(ctx, nil)
		requireNoError(t, err)
		// sg1 + sg2 + the VPC's auto-created default security group + the seeded
		// default VPC's own default security group.
		assertEqual(t, 4, len(sgs))
	})

	t.Run("by ID", func(t *testing.T) {
		sgs, err := m.DescribeSecurityGroups(ctx, []string{sg1.ID})
		requireNoError(t, err)
		assertEqual(t, 1, len(sgs))
	})
}

func TestAddAndRemoveSecurityGroupRules(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	v := createTestVPC(m)
	sg, _ := m.CreateSecurityGroup(ctx, driver.SecurityGroupConfig{Name: "sg", VPCID: v.ID})

	ingressRule := driver.SecurityRule{Protocol: "tcp", FromPort: 80, ToPort: 80, CIDR: "0.0.0.0/0"}
	egressRule := driver.SecurityRule{Protocol: "tcp", FromPort: 443, ToPort: 443, CIDR: "0.0.0.0/0"}

	t.Run("default egress rule on create", func(t *testing.T) {
		// Real EC2 seeds a new SG with an allow-all egress rule and no ingress.
		sgs, _ := m.DescribeSecurityGroups(ctx, []string{sg.ID})
		assertEqual(t, 0, len(sgs[0].IngressRules))
		assertEqual(t, 1, len(sgs[0].EgressRules))
	})

	t.Run("add ingress rule", func(t *testing.T) {
		err := m.AddIngressRule(ctx, sg.ID, ingressRule)
		requireNoError(t, err)

		sgs, _ := m.DescribeSecurityGroups(ctx, []string{sg.ID})
		assertEqual(t, 1, len(sgs[0].IngressRules))
		assertEqual(t, 80, sgs[0].IngressRules[0].FromPort)
	})

	t.Run("add egress rule", func(t *testing.T) {
		err := m.AddEgressRule(ctx, sg.ID, egressRule)
		requireNoError(t, err)

		sgs, _ := m.DescribeSecurityGroups(ctx, []string{sg.ID})
		// The default allow-all rule plus the one just added.
		assertEqual(t, 2, len(sgs[0].EgressRules))
	})

	t.Run("remove ingress rule", func(t *testing.T) {
		err := m.RemoveIngressRule(ctx, sg.ID, ingressRule)
		requireNoError(t, err)

		sgs, _ := m.DescribeSecurityGroups(ctx, []string{sg.ID})
		assertEqual(t, 0, len(sgs[0].IngressRules))
	})

	t.Run("remove egress rule", func(t *testing.T) {
		err := m.RemoveEgressRule(ctx, sg.ID, egressRule)
		requireNoError(t, err)

		sgs, _ := m.DescribeSecurityGroups(ctx, []string{sg.ID})
		// The seeded default allow-all egress rule remains.
		assertEqual(t, 1, len(sgs[0].EgressRules))
	})

	t.Run("remove nonexistent ingress rule", func(t *testing.T) {
		err := m.RemoveIngressRule(ctx, sg.ID, ingressRule)
		assertError(t, err, true)
	})

	t.Run("remove nonexistent egress rule", func(t *testing.T) {
		err := m.RemoveEgressRule(ctx, sg.ID, egressRule)
		assertError(t, err, true)
	})

	t.Run("add rule to nonexistent SG", func(t *testing.T) {
		err := m.AddIngressRule(ctx, "sg-nope", ingressRule)
		assertError(t, err, true)

		err = m.AddEgressRule(ctx, "sg-nope", egressRule)
		assertError(t, err, true)
	})

	t.Run("remove rule from nonexistent SG", func(t *testing.T) {
		err := m.RemoveIngressRule(ctx, "sg-nope", ingressRule)
		assertError(t, err, true)

		err = m.RemoveEgressRule(ctx, "sg-nope", egressRule)
		assertError(t, err, true)
	})
}

func TestCreatePeeringConnection(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	v1 := createTestVPC(m)
	v2, _ := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "172.16.0.0/16"})

	t.Run("success", func(t *testing.T) {
		pc, err := m.CreatePeeringConnection(ctx, driver.PeeringConfig{
			RequesterVPC: v1.ID,
			AccepterVPC:  v2.ID,
		})
		requireNoError(t, err)
		assertNotEmpty(t, pc.ID)
		assertEqual(t, "pending-acceptance", pc.Status)
		assertEqual(t, v1.ID, pc.RequesterVPC)
		assertEqual(t, v2.ID, pc.AccepterVPC)
	})

	t.Run("missing VPC IDs", func(t *testing.T) {
		_, err := m.CreatePeeringConnection(ctx, driver.PeeringConfig{})
		assertError(t, err, true)
	})

	t.Run("nonexistent requester VPC", func(t *testing.T) {
		_, err := m.CreatePeeringConnection(ctx, driver.PeeringConfig{
			RequesterVPC: "vpc-nope", AccepterVPC: v2.ID,
		})
		assertError(t, err, true)
	})

	t.Run("nonexistent accepter VPC", func(t *testing.T) {
		_, err := m.CreatePeeringConnection(ctx, driver.PeeringConfig{
			RequesterVPC: v1.ID, AccepterVPC: "vpc-nope",
		})
		assertError(t, err, true)
	})
}

func TestAcceptPeeringConnection(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	v1 := createTestVPC(m)
	v2, _ := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "172.16.0.0/16"})

	pc, _ := m.CreatePeeringConnection(ctx, driver.PeeringConfig{
		RequesterVPC: v1.ID, AccepterVPC: v2.ID,
	})

	t.Run("accept pending", func(t *testing.T) {
		err := m.AcceptPeeringConnection(ctx, pc.ID)
		requireNoError(t, err)

		pcs, _ := m.DescribePeeringConnections(ctx, []string{pc.ID})
		assertEqual(t, 1, len(pcs))
		assertEqual(t, "active", pcs[0].Status)
	})

	t.Run("accept already active fails", func(t *testing.T) {
		err := m.AcceptPeeringConnection(ctx, pc.ID)
		assertError(t, err, true)
	})

	t.Run("not found", func(t *testing.T) {
		err := m.AcceptPeeringConnection(ctx, "pcx-nope")
		assertError(t, err, true)
	})
}

func TestRejectPeeringConnection(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	v1 := createTestVPC(m)
	v2, _ := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "172.16.0.0/16"})

	pc, _ := m.CreatePeeringConnection(ctx, driver.PeeringConfig{
		RequesterVPC: v1.ID, AccepterVPC: v2.ID,
	})

	t.Run("reject pending", func(t *testing.T) {
		err := m.RejectPeeringConnection(ctx, pc.ID)
		requireNoError(t, err)

		pcs, _ := m.DescribePeeringConnections(ctx, []string{pc.ID})
		assertEqual(t, 1, len(pcs))
		assertEqual(t, "rejected", pcs[0].Status)
	})

	t.Run("reject already rejected fails", func(t *testing.T) {
		err := m.RejectPeeringConnection(ctx, pc.ID)
		assertError(t, err, true)
	})

	t.Run("not found", func(t *testing.T) {
		err := m.RejectPeeringConnection(ctx, "pcx-nope")
		assertError(t, err, true)
	})
}

func TestDeletePeeringConnection(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	v1 := createTestVPC(m)
	v2, _ := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "172.16.0.0/16"})

	pc, _ := m.CreatePeeringConnection(ctx, driver.PeeringConfig{
		RequesterVPC: v1.ID, AccepterVPC: v2.ID,
	})

	t.Run("delete existing", func(t *testing.T) {
		err := m.DeletePeeringConnection(ctx, pc.ID)
		requireNoError(t, err)

		pcs, _ := m.DescribePeeringConnections(ctx, []string{pc.ID})
		assertEqual(t, 0, len(pcs))
	})

	t.Run("delete nonexistent", func(t *testing.T) {
		err := m.DeletePeeringConnection(ctx, "pcx-nope")
		assertError(t, err, true)
	})
}

func TestDescribePeeringConnections(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	v1 := createTestVPC(m)
	v2, _ := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "172.16.0.0/16"})
	v3, _ := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "192.168.0.0/16"})

	pc1, _ := m.CreatePeeringConnection(ctx, driver.PeeringConfig{
		RequesterVPC: v1.ID, AccepterVPC: v2.ID,
	})
	_, _ = m.CreatePeeringConnection(ctx, driver.PeeringConfig{
		RequesterVPC: v1.ID, AccepterVPC: v3.ID,
	})

	t.Run("all", func(t *testing.T) {
		pcs, err := m.DescribePeeringConnections(ctx, nil)
		requireNoError(t, err)
		assertEqual(t, 2, len(pcs))
	})

	t.Run("by ID", func(t *testing.T) {
		pcs, err := m.DescribePeeringConnections(ctx, []string{pc1.ID})
		requireNoError(t, err)
		assertEqual(t, 1, len(pcs))
		assertEqual(t, pc1.ID, pcs[0].ID)
	})
}

func TestCreateNATGateway(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	v := createTestVPC(m)
	s, _ := m.CreateSubnet(ctx, driver.SubnetConfig{VPCID: v.ID, CIDRBlock: "10.0.1.0/24"})

	t.Run("success", func(t *testing.T) {
		eip, err := m.AllocateAddress(ctx, driver.ElasticIPConfig{})
		requireNoError(t, err)

		nat, err := m.CreateNATGateway(ctx, driver.NATGatewayConfig{SubnetID: s.ID, AllocationID: eip.AllocationID})
		requireNoError(t, err)
		assertNotEmpty(t, nat.ID)
		assertEqual(t, s.ID, nat.SubnetID)
		assertEqual(t, v.ID, nat.VPCID)
		assertEqual(t, "available", nat.State)
		// A public NAT gateway reflects its Elastic IP's public address, not a
		// fabricated one.
		assertEqual(t, eip.PublicIP, nat.PublicIP)
		assertEqual(t, eip.AllocationID, nat.AllocationID)
	})

	t.Run("public without allocation rejected", func(t *testing.T) {
		_, err := m.CreateNATGateway(ctx, driver.NATGatewayConfig{SubnetID: s.ID})
		assertError(t, err, true)
	})

	t.Run("public with unknown allocation rejected", func(t *testing.T) {
		_, err := m.CreateNATGateway(ctx, driver.NATGatewayConfig{SubnetID: s.ID, AllocationID: "eipalloc-nope"})
		assertError(t, err, true)
	})

	t.Run("private without allocation succeeds", func(t *testing.T) {
		nat, err := m.CreateNATGateway(ctx, driver.NATGatewayConfig{SubnetID: s.ID, ConnectivityType: "private"})
		requireNoError(t, err)
		assertEqual(t, "private", nat.ConnectivityType)
		// A private NAT gateway has no public IP.
		assertEqual(t, "", nat.PublicIP)
	})

	t.Run("private with allocation rejected", func(t *testing.T) {
		eip, err := m.AllocateAddress(ctx, driver.ElasticIPConfig{})
		requireNoError(t, err)

		_, err = m.CreateNATGateway(ctx, driver.NATGatewayConfig{
			SubnetID: s.ID, ConnectivityType: "private", AllocationID: eip.AllocationID,
		})
		assertError(t, err, true)
	})

	t.Run("empty subnet ID", func(t *testing.T) {
		_, err := m.CreateNATGateway(ctx, driver.NATGatewayConfig{})
		assertError(t, err, true)
	})

	t.Run("nonexistent subnet", func(t *testing.T) {
		_, err := m.CreateNATGateway(ctx, driver.NATGatewayConfig{SubnetID: "subnet-nope"})
		assertError(t, err, true)
	})
}

func TestDeleteNATGateway(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	v := createTestVPC(m)
	s, _ := m.CreateSubnet(ctx, driver.SubnetConfig{VPCID: v.ID, CIDRBlock: "10.0.1.0/24"})
	nat, _ := m.CreateNATGateway(ctx, driver.NATGatewayConfig{SubnetID: s.ID, ConnectivityType: "private"})

	t.Run("success", func(t *testing.T) {
		err := m.DeleteNATGateway(ctx, nat.ID)
		requireNoError(t, err)
	})

	t.Run("not found", func(t *testing.T) {
		err := m.DeleteNATGateway(ctx, "nat-nope")
		assertError(t, err, true)
	})
}

func TestDescribeNATGateways(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	v := createTestVPC(m)
	s, _ := m.CreateSubnet(ctx, driver.SubnetConfig{VPCID: v.ID, CIDRBlock: "10.0.1.0/24"})
	nat1, _ := m.CreateNATGateway(ctx, driver.NATGatewayConfig{SubnetID: s.ID, ConnectivityType: "private"})
	_, _ = m.CreateNATGateway(ctx, driver.NATGatewayConfig{SubnetID: s.ID, ConnectivityType: "private"})

	t.Run("all", func(t *testing.T) {
		nats, err := m.DescribeNATGateways(ctx, nil)
		requireNoError(t, err)
		assertEqual(t, 2, len(nats))
	})

	t.Run("by ID", func(t *testing.T) {
		nats, err := m.DescribeNATGateways(ctx, []string{nat1.ID})
		requireNoError(t, err)
		assertEqual(t, 1, len(nats))
		assertEqual(t, nat1.ID, nats[0].ID)
	})

	t.Run("unknown ID", func(t *testing.T) {
		_, err := m.DescribeNATGateways(ctx, []string{"nat-nope"})
		assertError(t, err, true)
	})
}

func TestCreateFlowLog(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	v := createTestVPC(m)

	t.Run("VPC flow log", func(t *testing.T) {
		fl, err := m.CreateFlowLog(ctx, driver.FlowLogConfig{
			ResourceID:   v.ID,
			ResourceType: "VPC",
			TrafficType:  "ALL",
		})
		requireNoError(t, err)
		assertNotEmpty(t, fl.ID)
		assertEqual(t, v.ID, fl.ResourceID)
		assertEqual(t, "VPC", fl.ResourceType)
		assertEqual(t, "ALL", fl.TrafficType)
		assertEqual(t, "ACTIVE", fl.Status)
	})

	t.Run("empty resource ID", func(t *testing.T) {
		_, err := m.CreateFlowLog(ctx, driver.FlowLogConfig{ResourceType: "VPC"})
		assertError(t, err, true)
	})

	t.Run("nonexistent VPC", func(t *testing.T) {
		_, err := m.CreateFlowLog(ctx, driver.FlowLogConfig{
			ResourceID: "vpc-nope", ResourceType: "VPC",
		})
		assertError(t, err, true)
	})

	t.Run("unsupported resource type", func(t *testing.T) {
		_, err := m.CreateFlowLog(ctx, driver.FlowLogConfig{
			ResourceID: v.ID, ResourceType: "Unknown",
		})
		assertError(t, err, true)
	})
}

func TestDeleteFlowLog(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	v := createTestVPC(m)
	fl, _ := m.CreateFlowLog(ctx, driver.FlowLogConfig{
		ResourceID: v.ID, ResourceType: "VPC",
	})

	t.Run("success", func(t *testing.T) {
		err := m.DeleteFlowLog(ctx, fl.ID)
		requireNoError(t, err)
	})

	t.Run("not found", func(t *testing.T) {
		err := m.DeleteFlowLog(ctx, "fl-nope")
		assertError(t, err, true)
	})
}

func TestDescribeFlowLogs(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	v := createTestVPC(m)
	fl1, _ := m.CreateFlowLog(ctx, driver.FlowLogConfig{
		ResourceID: v.ID, ResourceType: "VPC", TrafficType: "ACCEPT",
	})
	_, _ = m.CreateFlowLog(ctx, driver.FlowLogConfig{
		ResourceID: v.ID, ResourceType: "VPC", TrafficType: "REJECT",
	})

	t.Run("all", func(t *testing.T) {
		fls, err := m.DescribeFlowLogs(ctx, nil)
		requireNoError(t, err)
		assertEqual(t, 2, len(fls))
	})

	t.Run("by ID", func(t *testing.T) {
		fls, err := m.DescribeFlowLogs(ctx, []string{fl1.ID})
		requireNoError(t, err)
		assertEqual(t, 1, len(fls))
		assertEqual(t, fl1.ID, fls[0].ID)
	})
}

func TestGetFlowLogRecords(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	v := createTestVPC(m)
	fl, _ := m.CreateFlowLog(ctx, driver.FlowLogConfig{
		ResourceID: v.ID, ResourceType: "VPC", TrafficType: "ALL",
	})

	t.Run("returns records", func(t *testing.T) {
		records, err := m.GetFlowLogRecords(ctx, fl.ID, 5)
		requireNoError(t, err)
		assertEqual(t, 5, len(records))
		assertEqual(t, fl.ID, records[0].FlowLogID)
		assertNotEmpty(t, records[0].SourceIP)
		assertNotEmpty(t, records[0].DestIP)
	})

	t.Run("default limit", func(t *testing.T) {
		records, err := m.GetFlowLogRecords(ctx, fl.ID, 0)
		requireNoError(t, err)
		assertEqual(t, 10, len(records))
	})

	t.Run("not found", func(t *testing.T) {
		_, err := m.GetFlowLogRecords(ctx, "fl-nope", 5)
		assertError(t, err, true)
	})
}

func TestCreateRouteTable(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	v := createTestVPC(m)

	t.Run("success with default route", func(t *testing.T) {
		rt, err := m.CreateRouteTable(ctx, driver.RouteTableConfig{VPCID: v.ID})
		requireNoError(t, err)
		assertNotEmpty(t, rt.ID)
		assertEqual(t, v.ID, rt.VPCID)
		// Should have a default local route.
		assertEqual(t, 1, len(rt.Routes))
		assertEqual(t, "10.0.0.0/16", rt.Routes[0].DestinationCIDR)
		assertEqual(t, "local", rt.Routes[0].TargetType)
		assertEqual(t, "active", rt.Routes[0].State)
	})

	t.Run("empty VPC ID", func(t *testing.T) {
		_, err := m.CreateRouteTable(ctx, driver.RouteTableConfig{})
		assertError(t, err, true)
	})

	t.Run("nonexistent VPC", func(t *testing.T) {
		_, err := m.CreateRouteTable(ctx, driver.RouteTableConfig{VPCID: "vpc-nope"})
		assertError(t, err, true)
	})

	t.Run("describe unknown ID", func(t *testing.T) {
		_, err := m.DescribeRouteTables(ctx, []string{"rtb-nope"})
		assertError(t, err, true)
	})
}

func TestCreateRoute(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	v := createTestVPC(m)
	rt, _ := m.CreateRouteTable(ctx, driver.RouteTableConfig{VPCID: v.ID})
	igwID := attachTestIGW(t, m, v.ID)

	t.Run("add route", func(t *testing.T) {
		err := m.CreateRoute(ctx, rt.ID, "0.0.0.0/0", igwID, "gateway")
		requireNoError(t, err)

		rts, _ := m.DescribeRouteTables(ctx, []string{rt.ID})
		assertEqual(t, 2, len(rts[0].Routes))
	})

	t.Run("duplicate CIDR fails", func(t *testing.T) {
		err := m.CreateRoute(ctx, rt.ID, "0.0.0.0/0", "igw-other", "gateway")
		assertError(t, err, true)
	})

	t.Run("route table not found", func(t *testing.T) {
		err := m.CreateRoute(ctx, "rtb-nope", "10.1.0.0/16", "igw-1", "gateway")
		assertError(t, err, true)
	})
}

func TestDeleteRoute(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	v := createTestVPC(m)
	rt, _ := m.CreateRouteTable(ctx, driver.RouteTableConfig{VPCID: v.ID})
	igwID := attachTestIGW(t, m, v.ID)
	requireNoError(t, m.CreateRoute(ctx, rt.ID, "0.0.0.0/0", igwID, "gateway"))

	t.Run("delete existing route", func(t *testing.T) {
		err := m.DeleteRoute(ctx, rt.ID, "0.0.0.0/0")
		requireNoError(t, err)

		rts, _ := m.DescribeRouteTables(ctx, []string{rt.ID})
		assertEqual(t, 1, len(rts[0].Routes)) // only local route remains
	})

	t.Run("delete nonexistent route", func(t *testing.T) {
		err := m.DeleteRoute(ctx, rt.ID, "192.168.0.0/16")
		assertError(t, err, true)
	})

	t.Run("route table not found", func(t *testing.T) {
		err := m.DeleteRoute(ctx, "rtb-nope", "0.0.0.0/0")
		assertError(t, err, true)
	})
}

func TestDeleteRouteTable(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	v := createTestVPC(m)
	rt, _ := m.CreateRouteTable(ctx, driver.RouteTableConfig{VPCID: v.ID})

	t.Run("success", func(t *testing.T) {
		err := m.DeleteRouteTable(ctx, rt.ID)
		requireNoError(t, err)
	})

	t.Run("not found", func(t *testing.T) {
		err := m.DeleteRouteTable(ctx, "rtb-nope")
		assertError(t, err, true)
	})
}

func TestCreateNetworkACL(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	v := createTestVPC(m)

	t.Run("success", func(t *testing.T) {
		acl, err := m.CreateNetworkACL(ctx, v.ID, map[string]string{"env": "test"})
		requireNoError(t, err)
		assertNotEmpty(t, acl.ID)
		assertEqual(t, v.ID, acl.VPCID)
		assertEqual(t, false, acl.IsDefault)
		// A fresh custom ACL carries only the two unmodifiable catch-all '*'
		// DENY entries (rule 32767, ingress + egress). It denies all traffic
		// until the caller adds a numbered allow rule, matching real EC2.
		assertEqual(t, 2, len(acl.Rules))
		for _, r := range acl.Rules {
			assertEqual(t, defaultDenyRuleNumber, r.RuleNumber)
			assertEqual(t, actionDeny, r.Action)
			assertEqual(t, allTrafficCIDR, r.CIDR)
		}
	})

	t.Run("empty VPC ID", func(t *testing.T) {
		_, err := m.CreateNetworkACL(ctx, "", nil)
		assertError(t, err, true)
	})

	t.Run("nonexistent VPC", func(t *testing.T) {
		_, err := m.CreateNetworkACL(ctx, "vpc-nope", nil)
		assertError(t, err, true)
	})
}

func TestAddNetworkACLRule(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	v := createTestVPC(m)
	acl, _ := m.CreateNetworkACL(ctx, v.ID, nil)

	t.Run("add rule and verify ordering", func(t *testing.T) {
		// A fresh custom ACL has the two '*' deny rules; adding rule 50 makes
		// three, and 50 sorts ahead of the 32767 catch-alls.
		err := m.AddNetworkACLRule(ctx, acl.ID, &driver.NetworkACLRule{
			RuleNumber: 50,
			Protocol:   "tcp",
			Action:     "deny",
			CIDR:       "10.0.0.0/8",
			FromPort:   22,
			ToPort:     22,
			Egress:     false,
		})
		requireNoError(t, err)

		acls, _ := m.DescribeNetworkACLs(ctx, []string{acl.ID})
		assertEqual(t, 3, len(acls[0].Rules))
		// First rule should be number 50 (sorted).
		assertEqual(t, 50, acls[0].Rules[0].RuleNumber)
	})

	t.Run("ACL not found", func(t *testing.T) {
		err := m.AddNetworkACLRule(ctx, "acl-nope", &driver.NetworkACLRule{
			RuleNumber: 10, Protocol: "tcp", Action: "allow", CIDR: "0.0.0.0/0",
		})
		assertError(t, err, true)
	})
}

func TestRemoveNetworkACLRule(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	v := createTestVPC(m)
	acl, _ := m.CreateNetworkACL(ctx, v.ID, nil)

	t.Run("remove an added rule", func(t *testing.T) {
		// A fresh custom ACL has only the two '*' deny rules, so add a numbered
		// ingress rule and then remove it, leaving the two catch-alls.
		err := m.AddNetworkACLRule(ctx, acl.ID, &driver.NetworkACLRule{
			RuleNumber: 100, Protocol: "-1", Action: "allow", CIDR: "0.0.0.0/0", Egress: false,
		})
		requireNoError(t, err)

		err = m.RemoveNetworkACLRule(ctx, acl.ID, 100, false)
		requireNoError(t, err)

		acls, _ := m.DescribeNetworkACLs(ctx, []string{acl.ID})
		assertEqual(t, 2, len(acls[0].Rules))
		// The two unmodifiable 32767 '*' deny entries remain.
		for _, r := range acls[0].Rules {
			assertEqual(t, defaultDenyRuleNumber, r.RuleNumber)
		}
	})

	t.Run("remove nonexistent rule", func(t *testing.T) {
		err := m.RemoveNetworkACLRule(ctx, acl.ID, 999, false)
		assertError(t, err, true)
	})

	t.Run("ACL not found", func(t *testing.T) {
		err := m.RemoveNetworkACLRule(ctx, "acl-nope", 100, false)
		assertError(t, err, true)
	})
}

func TestDeleteNetworkACL(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	v := createTestVPC(m)
	acl, _ := m.CreateNetworkACL(ctx, v.ID, nil)

	t.Run("success", func(t *testing.T) {
		err := m.DeleteNetworkACL(ctx, acl.ID)
		requireNoError(t, err)
	})

	t.Run("not found", func(t *testing.T) {
		err := m.DeleteNetworkACL(ctx, "acl-nope")
		assertError(t, err, true)
	})
}

func TestInternetGateway(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	v := createTestVPC(m)

	// The seeded default VPC's own attached internet gateway also exists from
	// Mock construction, so subtests below track this IGW by the id "create IGW"
	// returns rather than indexing a bare describe-all list.
	var igwID string

	t.Run("create IGW", func(t *testing.T) {
		igw, err := m.CreateInternetGateway(ctx, driver.InternetGatewayConfig{
			Tags: map[string]string{"env": "test"},
		})
		requireNoError(t, err)
		assertNotEmpty(t, igw.ID)
		assertEqual(t, "detached", igw.State)
		igwID = igw.ID
	})

	t.Run("describe IGWs", func(t *testing.T) {
		igws, err := m.DescribeInternetGateways(ctx, []string{igwID})
		requireNoError(t, err)
		assertEqual(t, 1, len(igws))
		assertEqual(t, "detached", igws[0].State)
	})

	t.Run("attach IGW to VPC", func(t *testing.T) {
		err := m.AttachInternetGateway(ctx, igwID, v.ID)
		requireNoError(t, err)

		igws, _ := m.DescribeInternetGateways(ctx, []string{igwID})
		assertEqual(t, 1, len(igws))
		assertEqual(t, "attached", igws[0].State)
		assertEqual(t, v.ID, igws[0].VpcID)
	})

	t.Run("detach IGW from VPC", func(t *testing.T) {
		err := m.DetachInternetGateway(ctx, igwID, v.ID)
		requireNoError(t, err)

		igws, _ := m.DescribeInternetGateways(ctx, []string{igwID})
		assertEqual(t, 1, len(igws))
		assertEqual(t, "detached", igws[0].State)
	})

	t.Run("delete IGW", func(t *testing.T) {
		err := m.DeleteInternetGateway(ctx, igwID)
		requireNoError(t, err)

		_, err = m.DescribeInternetGateways(ctx, []string{igwID})
		assertError(t, err, true)
	})

	t.Run("delete nonexistent IGW", func(t *testing.T) {
		err := m.DeleteInternetGateway(ctx, "igw-nope")
		assertError(t, err, true)
	})

	t.Run("attach to nonexistent VPC", func(t *testing.T) {
		igw, _ := m.CreateInternetGateway(ctx, driver.InternetGatewayConfig{})
		err := m.AttachInternetGateway(ctx, igw.ID, "vpc-nope")
		assertError(t, err, true)
	})

	t.Run("attach nonexistent IGW", func(t *testing.T) {
		err := m.AttachInternetGateway(ctx, "igw-nope", v.ID)
		assertError(t, err, true)
	})

	t.Run("detach nonexistent IGW", func(t *testing.T) {
		err := m.DetachInternetGateway(ctx, "igw-nope", v.ID)
		assertError(t, err, true)
	})

	t.Run("describe by ID", func(t *testing.T) {
		igw, _ := m.CreateInternetGateway(ctx, driver.InternetGatewayConfig{})
		igws, err := m.DescribeInternetGateways(ctx, []string{igw.ID})
		requireNoError(t, err)
		assertEqual(t, 1, len(igws))
		assertEqual(t, igw.ID, igws[0].ID)
	})

	t.Run("describe nonexistent ID", func(t *testing.T) {
		_, err := m.DescribeInternetGateways(ctx, []string{"igw-nope"})
		assertError(t, err, true)
	})
}

func TestElasticIP(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	t.Run("allocate address", func(t *testing.T) {
		eip, err := m.AllocateAddress(ctx, driver.ElasticIPConfig{
			Tags: map[string]string{"env": "test"},
		})
		requireNoError(t, err)
		assertNotEmpty(t, eip.AllocationID)
		assertNotEmpty(t, eip.PublicIP)
	})

	t.Run("describe addresses", func(t *testing.T) {
		eips, err := m.DescribeAddresses(ctx, nil)
		requireNoError(t, err)
		assertEqual(t, 1, len(eips))
	})

	t.Run("associate address", func(t *testing.T) {
		eips, _ := m.DescribeAddresses(ctx, nil)
		assocID, err := m.AssociateAddress(ctx, eips[0].AllocationID, driver.AssociateAddressInput{InstanceID: "i-12345"})
		requireNoError(t, err)
		assertNotEmpty(t, assocID)

		eips, _ = m.DescribeAddresses(ctx, []string{eips[0].AllocationID})
		assertEqual(t, 1, len(eips))
		assertEqual(t, assocID, eips[0].AssociationID)
		assertEqual(t, "i-12345", eips[0].InstanceID)
	})

	t.Run("disassociate address", func(t *testing.T) {
		eips, _ := m.DescribeAddresses(ctx, nil)
		err := m.DisassociateAddress(ctx, eips[0].AssociationID)
		requireNoError(t, err)

		eips, _ = m.DescribeAddresses(ctx, nil)
		assertEqual(t, "", eips[0].AssociationID)
		assertEqual(t, "", eips[0].InstanceID)
	})

	t.Run("release address", func(t *testing.T) {
		eips, _ := m.DescribeAddresses(ctx, nil)
		err := m.ReleaseAddress(ctx, eips[0].AllocationID)
		requireNoError(t, err)

		eips, _ = m.DescribeAddresses(ctx, nil)
		assertEqual(t, 0, len(eips))
	})

	t.Run("release nonexistent", func(t *testing.T) {
		err := m.ReleaseAddress(ctx, "eipalloc-nope")
		assertError(t, err, true)
	})

	t.Run("associate nonexistent allocation", func(t *testing.T) {
		_, err := m.AssociateAddress(ctx, "eipalloc-nope", driver.AssociateAddressInput{InstanceID: "i-12345"})
		assertError(t, err, true)
	})

	t.Run("disassociate nonexistent", func(t *testing.T) {
		err := m.DisassociateAddress(ctx, "eipassoc-nope")
		assertError(t, err, true)
	})

	t.Run("describe by ID", func(t *testing.T) {
		eip, _ := m.AllocateAddress(ctx, driver.ElasticIPConfig{})
		eips, err := m.DescribeAddresses(ctx, []string{eip.AllocationID})
		requireNoError(t, err)
		assertEqual(t, 1, len(eips))
		assertEqual(t, eip.AllocationID, eips[0].AllocationID)
	})

	t.Run("describe nonexistent ID", func(t *testing.T) {
		eips, err := m.DescribeAddresses(ctx, []string{"eipalloc-nope"})
		requireNoError(t, err)
		assertEqual(t, 0, len(eips))
	})
}

// TestAllocateAddressPublicIPNotPrivate pins that an allocated Elastic IP looks
// like a real public address, not an RFC1918 private one. Real EIPs are always
// publicly routable; a caller inspecting AllocateAddress's PublicIp and seeing
// 10./172.16-31./192.168.x sees an obviously wrong value.
func TestAllocateAddressPublicIPNotPrivate(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	for range 10 {
		eip, err := m.AllocateAddress(ctx, driver.ElasticIPConfig{})
		requireNoError(t, err)

		ip := net.ParseIP(eip.PublicIP)
		if ip == nil {
			t.Fatalf("PublicIP %q is not a valid IP", eip.PublicIP)
		}

		if ip.IsPrivate() {
			t.Fatalf("PublicIP %q is RFC1918 private, want a public-looking address", eip.PublicIP)
		}
	}
}

func TestAssociateAddressNetworkInterface(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	v := createTestVPC(m)
	sub, _ := m.CreateSubnet(ctx, driver.SubnetConfig{VPCID: v.ID, CIDRBlock: "10.0.1.0/24"})
	eni, _ := m.CreateNetworkInterface(ctx, sub.ID, "test", nil, nil)
	eip, _ := m.AllocateAddress(ctx, driver.ElasticIPConfig{})

	t.Run("bind to ENI with private IP", func(t *testing.T) {
		assocID, err := m.AssociateAddress(ctx, eip.AllocationID, driver.AssociateAddressInput{
			NetworkInterfaceID: eni.ID,
			PrivateIP:          "10.0.1.55",
		})
		requireNoError(t, err)
		assertNotEmpty(t, assocID)

		eips, _ := m.DescribeAddresses(ctx, []string{eip.AllocationID})
		assertEqual(t, 1, len(eips))
		assertEqual(t, eni.ID, eips[0].NetworkInterfaceID)
		assertEqual(t, "10.0.1.55", eips[0].PrivateIP)
	})

	t.Run("disassociate clears ENI fields", func(t *testing.T) {
		eips, _ := m.DescribeAddresses(ctx, []string{eip.AllocationID})
		err := m.DisassociateAddress(ctx, eips[0].AssociationID)
		requireNoError(t, err)

		eips, _ = m.DescribeAddresses(ctx, []string{eip.AllocationID})
		assertEqual(t, "", eips[0].NetworkInterfaceID)
		assertEqual(t, "", eips[0].PrivateIP)
	})

	t.Run("unknown ENI is not found", func(t *testing.T) {
		eip2, _ := m.AllocateAddress(ctx, driver.ElasticIPConfig{})
		_, err := m.AssociateAddress(ctx, eip2.AllocationID, driver.AssociateAddressInput{
			NetworkInterfaceID: "eni-nope",
		})
		assertError(t, err, true)
	})
}

func TestRouteTableAssociation(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	v := createTestVPC(m)
	s, _ := m.CreateSubnet(ctx, driver.SubnetConfig{
		VPCID: v.ID, CIDRBlock: "10.0.1.0/24",
	})
	rt, _ := m.CreateRouteTable(ctx, driver.RouteTableConfig{VPCID: v.ID})

	t.Run("associate route table", func(t *testing.T) {
		assoc, err := m.AssociateRouteTable(ctx, rt.ID, s.ID)
		requireNoError(t, err)
		assertNotEmpty(t, assoc.ID)
		assertEqual(t, rt.ID, assoc.RouteTableID)
		assertEqual(t, s.ID, assoc.SubnetID)
	})

	t.Run("disassociate route table", func(t *testing.T) {
		// Re-associate to get a fresh association ID.
		assoc, _ := m.AssociateRouteTable(ctx, rt.ID, s.ID)
		err := m.DisassociateRouteTable(ctx, assoc.ID)
		requireNoError(t, err)
	})

	t.Run("associate nonexistent route table", func(t *testing.T) {
		_, err := m.AssociateRouteTable(ctx, "rtb-nope", s.ID)
		assertError(t, err, true)
	})

	t.Run("disassociate nonexistent", func(t *testing.T) {
		err := m.DisassociateRouteTable(ctx, "rtbassoc-nope")
		assertError(t, err, true)
	})
}

func TestTagMutation(t *testing.T) {
	ctx := context.Background()

	t.Run("VPC tags update + remove", func(t *testing.T) {
		m := newTestMock()

		v, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16", Tags: map[string]string{"env": "stage"}})
		requireNoError(t, err)

		requireNoError(t, m.UpdateVPCTags(ctx, v.ID, map[string]string{"env": "prod", "team": "platform"}))

		got, err := m.DescribeVPCs(ctx, []string{v.ID})
		requireNoError(t, err)
		assertEqual(t, "prod", got[0].Tags["env"])
		assertEqual(t, "platform", got[0].Tags["team"])

		requireNoError(t, m.RemoveVPCTags(ctx, v.ID, []string{"env", "missing"}))
		got, err = m.DescribeVPCs(ctx, []string{v.ID})
		requireNoError(t, err)
		_, hasEnv := got[0].Tags["env"]
		assertEqual(t, false, hasEnv)
		assertEqual(t, "platform", got[0].Tags["team"])
	})

	t.Run("Subnet tags update + remove", func(t *testing.T) {
		m := newTestMock()

		v, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
		requireNoError(t, err)

		s, err := m.CreateSubnet(ctx, driver.SubnetConfig{VPCID: v.ID, CIDRBlock: "10.0.1.0/24"})
		requireNoError(t, err)

		requireNoError(t, m.UpdateSubnetTags(ctx, s.ID, map[string]string{"tier": "private"}))
		got, err := m.DescribeSubnets(ctx, []string{s.ID})
		requireNoError(t, err)
		assertEqual(t, "private", got[0].Tags["tier"])

		requireNoError(t, m.RemoveSubnetTags(ctx, s.ID, []string{"tier"}))
		got, err = m.DescribeSubnets(ctx, []string{s.ID})
		requireNoError(t, err)
		_, hasTier := got[0].Tags["tier"]
		assertEqual(t, false, hasTier)
	})

	t.Run("SecurityGroup tags update + remove", func(t *testing.T) {
		m := newTestMock()

		v, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
		requireNoError(t, err)

		sg, err := m.CreateSecurityGroup(ctx, driver.SecurityGroupConfig{Name: "web", VPCID: v.ID})
		requireNoError(t, err)

		requireNoError(t, m.UpdateSecurityGroupTags(ctx, sg.ID, map[string]string{"role": "web"}))
		got, err := m.DescribeSecurityGroups(ctx, []string{sg.ID})
		requireNoError(t, err)
		assertEqual(t, "web", got[0].Tags["role"])

		requireNoError(t, m.RemoveSecurityGroupTags(ctx, sg.ID, []string{"role"}))
		got, err = m.DescribeSecurityGroups(ctx, []string{sg.ID})
		requireNoError(t, err)
		_, hasRole := got[0].Tags["role"]
		assertEqual(t, false, hasRole)
	})

	t.Run("missing resource errors", func(t *testing.T) {
		m := newTestMock()

		assertError(t, m.UpdateVPCTags(ctx, "vpc-nope", map[string]string{"k": "v"}), true)
		assertError(t, m.RemoveVPCTags(ctx, "vpc-nope", []string{"k"}), true)
		assertError(t, m.UpdateSubnetTags(ctx, "subnet-nope", map[string]string{"k": "v"}), true)
		assertError(t, m.RemoveSubnetTags(ctx, "subnet-nope", []string{"k"}), true)
		assertError(t, m.UpdateSecurityGroupTags(ctx, "sg-nope", map[string]string{"k": "v"}), true)
		assertError(t, m.RemoveSecurityGroupTags(ctx, "sg-nope", []string{"k"}), true)
	})
}

// TestTagMutationConcurrency drives many concurrent Update/Remove tag calls
// against a single VPC. The new memstore.Update path holds the store lock
// for the duration of the mutation and swaps in a freshly-built map, so
// concurrent writers cannot tear the inner map. With go test -race this
// catches any regression to in-place mutation under an unguarded read.
//
// Note: this test does NOT mix in Describe calls because reads through
// memstore.Get release the lock before the caller dereferences the value.
// That's a pre-existing pattern in the codebase that is out of scope here. A
// follow-up should add a Read closure to memstore (or per-resource locks)
// so reads can copy Tags under the same lock that protects writes.
func TestTagMutationConcurrency(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	v, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	requireNoError(t, err)

	const writers = 16
	const iters = 100

	done := make(chan struct{})
	for w := 0; w < writers; w++ {
		go func(w int) {
			defer func() { done <- struct{}{} }()
			for i := 0; i < iters; i++ {
				_ = m.UpdateVPCTags(ctx, v.ID, map[string]string{"k": "v"})
				_ = m.RemoveVPCTags(ctx, v.ID, []string{"k"})
			}
		}(w)
	}

	for w := 0; w < writers; w++ {
		<-done
	}
}

func requireNoError(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func assertError(t *testing.T, err error, expectErr bool) {
	t.Helper()
	switch {
	case expectErr && err == nil:
		t.Fatal("expected error but got nil")
	case !expectErr && err != nil:
		t.Fatalf("unexpected error: %v", err)
	}
}

func assertEqual(t *testing.T, expected, actual any) {
	t.Helper()
	if expected != actual {
		t.Errorf("expected %v, got %v", expected, actual)
	}
}

func assertNotEmpty(t *testing.T, s string) {
	t.Helper()
	if s == "" {
		t.Error("expected non-empty string")
	}
}

// Real EC2 drops a subnet's route-table associations with the subnet, so the
// standard teardown (delete subnets, then their route tables) must succeed.
func TestDeleteSubnet_CascadesRouteTableAssociations(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	v := createTestVPC(m)
	s, _ := m.CreateSubnet(ctx, driver.SubnetConfig{VPCID: v.ID, CIDRBlock: "10.0.1.0/24"})
	rt, _ := m.CreateRouteTable(ctx, driver.RouteTableConfig{VPCID: v.ID})
	assoc, err := m.AssociateRouteTable(ctx, rt.ID, s.ID)
	requireNoError(t, err)

	requireNoError(t, m.DeleteSubnet(ctx, s.ID))

	t.Run("association is gone", func(t *testing.T) {
		assertError(t, m.DisassociateRouteTable(ctx, assoc.ID), true)
	})

	t.Run("route table can now be deleted", func(t *testing.T) {
		requireNoError(t, m.DeleteRouteTable(ctx, rt.ID))
	})

	t.Run("other subnets' associations survive", func(t *testing.T) {
		s2, _ := m.CreateSubnet(ctx, driver.SubnetConfig{VPCID: v.ID, CIDRBlock: "10.0.2.0/24"})
		s3, _ := m.CreateSubnet(ctx, driver.SubnetConfig{VPCID: v.ID, CIDRBlock: "10.0.3.0/24"})
		rt2, _ := m.CreateRouteTable(ctx, driver.RouteTableConfig{VPCID: v.ID})
		_, _ = m.AssociateRouteTable(ctx, rt2.ID, s2.ID)
		keep, _ := m.AssociateRouteTable(ctx, rt2.ID, s3.ID)

		requireNoError(t, m.DeleteSubnet(ctx, s2.ID))
		// s3 is still associated, so the table must still refuse to go.
		assertError(t, m.DeleteRouteTable(ctx, rt2.ID), true)
		requireNoError(t, m.DisassociateRouteTable(ctx, keep.ID))
	})
}
