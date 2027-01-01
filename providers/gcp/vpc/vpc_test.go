package vpc

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestMock() *Mock {
	clk := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(clk), config.WithProjectID("test-project"))

	return New(opts)
}

func TestCreateVPC(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	tests := []struct {
		name      string
		cfg       driver.VPCConfig
		wantErr   bool
		errSubstr string
	}{
		{name: "success", cfg: driver.VPCConfig{CIDRBlock: "10.0.0.0/16", Tags: map[string]string{"env": "test"}}},
		{name: "empty CIDR", cfg: driver.VPCConfig{}, wantErr: true, errSubstr: "CIDR"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info, err := m.CreateVPC(ctx, tt.cfg)
			switch {
			case tt.wantErr:
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.errSubstr)
			default:
				require.NoError(t, err)
				assert.NotEmpty(t, info.ID)
				assert.Equal(t, "10.0.0.0/16", info.CIDRBlock)
				assert.Equal(t, "READY", info.State)
				assert.Equal(t, "test", info.Tags["env"])
			}
		})
	}
}

func TestDeleteVPC(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vpc, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)

	tests := []struct {
		name      string
		id        string
		wantErr   bool
		errSubstr string
	}{
		{name: "success", id: vpc.ID},
		{name: "not found", id: "missing", wantErr: true, errSubstr: "not found"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := m.DeleteVPC(ctx, tt.id)
			switch {
			case tt.wantErr:
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.errSubstr)
			default:
				require.NoError(t, err)
			}
		})
	}
}

func TestDescribeVPCs(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vpc1, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)
	_, err = m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "172.16.0.0/16"})
	require.NoError(t, err)

	tests := []struct {
		name      string
		ids       []string
		wantCount int
	}{
		{name: "all vpcs", ids: nil, wantCount: 2},
		{name: "by id", ids: []string{vpc1.ID}, wantCount: 1},
		{name: "unknown id", ids: []string{"nope"}, wantCount: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vpcs, descErr := m.DescribeVPCs(ctx, tt.ids)
			require.NoError(t, descErr)
			assert.Len(t, vpcs, tt.wantCount)
		})
	}
}

func TestCreateSubnet(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vpc, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)

	tests := []struct {
		name      string
		cfg       driver.SubnetConfig
		wantErr   bool
		errSubstr string
	}{
		{name: "success", cfg: driver.SubnetConfig{VPCID: vpc.ID, CIDRBlock: "10.0.1.0/24", AvailabilityZone: "us-central1-a"}},
		{name: "empty VPC ID", cfg: driver.SubnetConfig{CIDRBlock: "10.0.1.0/24"}, wantErr: true, errSubstr: "VPC ID"},
		{name: "empty CIDR", cfg: driver.SubnetConfig{VPCID: vpc.ID}, wantErr: true, errSubstr: "CIDR"},
		{name: "VPC not found", cfg: driver.SubnetConfig{VPCID: "missing", CIDRBlock: "10.0.1.0/24"}, wantErr: true, errSubstr: "not found"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info, err := m.CreateSubnet(ctx, tt.cfg)
			switch {
			case tt.wantErr:
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.errSubstr)
			default:
				require.NoError(t, err)
				assert.NotEmpty(t, info.ID)
				assert.Equal(t, vpc.ID, info.VPCID)
				assert.Equal(t, "READY", info.State)
			}
		})
	}
}

func TestDeleteSubnet(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vpc, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)
	subnet, err := m.CreateSubnet(ctx, driver.SubnetConfig{VPCID: vpc.ID, CIDRBlock: "10.0.1.0/24"})
	require.NoError(t, err)

	tests := []struct {
		name      string
		id        string
		wantErr   bool
		errSubstr string
	}{
		{name: "success", id: subnet.ID},
		{name: "not found", id: "missing", wantErr: true, errSubstr: "not found"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := m.DeleteSubnet(ctx, tt.id)
			switch {
			case tt.wantErr:
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.errSubstr)
			default:
				require.NoError(t, err)
			}
		})
	}
}

func TestDescribeSubnets(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vpc, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)
	s1, err := m.CreateSubnet(ctx, driver.SubnetConfig{VPCID: vpc.ID, CIDRBlock: "10.0.1.0/24"})
	require.NoError(t, err)
	_, err = m.CreateSubnet(ctx, driver.SubnetConfig{VPCID: vpc.ID, CIDRBlock: "10.0.2.0/24"})
	require.NoError(t, err)

	tests := []struct {
		name      string
		ids       []string
		wantCount int
	}{
		{name: "all subnets", ids: nil, wantCount: 2},
		{name: "by id", ids: []string{s1.ID}, wantCount: 1},
		{name: "unknown id", ids: []string{"nope"}, wantCount: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			subnets, descErr := m.DescribeSubnets(ctx, tt.ids)
			require.NoError(t, descErr)
			assert.Len(t, subnets, tt.wantCount)
		})
	}
}

func TestCreateSecurityGroup(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vpc, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)

	tests := []struct {
		name      string
		cfg       driver.SecurityGroupConfig
		wantErr   bool
		errSubstr string
	}{
		{name: "success", cfg: driver.SecurityGroupConfig{Name: "web-sg", VPCID: vpc.ID, Description: "Web SG"}},
		{name: "empty name", cfg: driver.SecurityGroupConfig{VPCID: vpc.ID}, wantErr: true, errSubstr: "name"},
		{name: "empty VPC", cfg: driver.SecurityGroupConfig{Name: "sg"}, wantErr: true, errSubstr: "VPC ID"},
		{name: "VPC not found", cfg: driver.SecurityGroupConfig{Name: "sg", VPCID: "missing"}, wantErr: true, errSubstr: "not found"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info, err := m.CreateSecurityGroup(ctx, tt.cfg)
			switch {
			case tt.wantErr:
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.errSubstr)
			default:
				require.NoError(t, err)
				assert.NotEmpty(t, info.ID)
				assert.Equal(t, "web-sg", info.Name)
				assert.Equal(t, vpc.ID, info.VPCID)
			}
		})
	}
}

func TestDeleteSecurityGroup(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vpc, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)
	sg, err := m.CreateSecurityGroup(ctx, driver.SecurityGroupConfig{Name: "sg1", VPCID: vpc.ID})
	require.NoError(t, err)

	tests := []struct {
		name      string
		id        string
		wantErr   bool
		errSubstr string
	}{
		{name: "success", id: sg.ID},
		{name: "not found", id: "missing", wantErr: true, errSubstr: "not found"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := m.DeleteSecurityGroup(ctx, tt.id)
			switch {
			case tt.wantErr:
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.errSubstr)
			default:
				require.NoError(t, err)
			}
		})
	}
}

func TestDescribeSecurityGroups(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vpc, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)
	sg1, err := m.CreateSecurityGroup(ctx, driver.SecurityGroupConfig{Name: "sg1", VPCID: vpc.ID})
	require.NoError(t, err)

	tests := []struct {
		name      string
		ids       []string
		wantCount int
	}{
		{name: "all", ids: nil, wantCount: 1},
		{name: "by id", ids: []string{sg1.ID}, wantCount: 1},
		{name: "unknown id", ids: []string{"nope"}, wantCount: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sgs, descErr := m.DescribeSecurityGroups(ctx, tt.ids)
			require.NoError(t, descErr)
			assert.Len(t, sgs, tt.wantCount)
		})
	}
}

func TestAddSecurityGroupRule(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vpc, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)
	sg, err := m.CreateSecurityGroup(ctx, driver.SecurityGroupConfig{Name: "sg1", VPCID: vpc.ID})
	require.NoError(t, err)

	ingressRule := driver.SecurityRule{Protocol: "tcp", FromPort: 80, ToPort: 80, CIDR: "0.0.0.0/0"}
	egressRule := driver.SecurityRule{Protocol: "tcp", FromPort: 443, ToPort: 443, CIDR: "0.0.0.0/0"}

	t.Run("add ingress", func(t *testing.T) {
		require.NoError(t, m.AddIngressRule(ctx, sg.ID, ingressRule))
		sgs, descErr := m.DescribeSecurityGroups(ctx, []string{sg.ID})
		require.NoError(t, descErr)
		require.Len(t, sgs, 1)
		require.Len(t, sgs[0].IngressRules, 1)
		assert.Equal(t, 80, sgs[0].IngressRules[0].FromPort)
	})

	t.Run("add egress", func(t *testing.T) {
		require.NoError(t, m.AddEgressRule(ctx, sg.ID, egressRule))
		sgs, descErr := m.DescribeSecurityGroups(ctx, []string{sg.ID})
		require.NoError(t, descErr)
		require.Len(t, sgs[0].EgressRules, 1)
		assert.Equal(t, 443, sgs[0].EgressRules[0].FromPort)
	})

	t.Run("add ingress to missing SG", func(t *testing.T) {
		err := m.AddIngressRule(ctx, "missing", ingressRule)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})

	t.Run("add egress to missing SG", func(t *testing.T) {
		err := m.AddEgressRule(ctx, "missing", egressRule)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})

	t.Run("remove ingress", func(t *testing.T) {
		require.NoError(t, m.RemoveIngressRule(ctx, sg.ID, ingressRule))
		sgs, descErr := m.DescribeSecurityGroups(ctx, []string{sg.ID})
		require.NoError(t, descErr)
		assert.Empty(t, sgs[0].IngressRules)
	})

	t.Run("remove egress", func(t *testing.T) {
		require.NoError(t, m.RemoveEgressRule(ctx, sg.ID, egressRule))
		sgs, descErr := m.DescribeSecurityGroups(ctx, []string{sg.ID})
		require.NoError(t, descErr)
		assert.Empty(t, sgs[0].EgressRules)
	})

	t.Run("remove ingress not found", func(t *testing.T) {
		err := m.RemoveIngressRule(ctx, sg.ID, ingressRule)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})

	t.Run("remove egress not found", func(t *testing.T) {
		err := m.RemoveEgressRule(ctx, sg.ID, egressRule)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})

	t.Run("remove from missing SG", func(t *testing.T) {
		err := m.RemoveIngressRule(ctx, "missing", ingressRule)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})
}

func TestCreatePeeringConnection(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vpc1, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)
	vpc2, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "172.16.0.0/16"})
	require.NoError(t, err)
	vpc3, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)

	tests := []struct {
		name      string
		cfg       driver.PeeringConfig
		wantErr   bool
		errSubstr string
	}{
		{
			name: "success",
			cfg:  driver.PeeringConfig{RequesterVPC: vpc1.ID, AccepterVPC: vpc2.ID, Tags: map[string]string{"env": "test"}},
		},
		{
			name:      "missing requester",
			cfg:       driver.PeeringConfig{RequesterVPC: "", AccepterVPC: vpc2.ID},
			wantErr:   true,
			errSubstr: "required",
		},
		{
			name:      "requester not found",
			cfg:       driver.PeeringConfig{RequesterVPC: "missing", AccepterVPC: vpc2.ID},
			wantErr:   true,
			errSubstr: "not found",
		},
		{
			name:      "accepter not found",
			cfg:       driver.PeeringConfig{RequesterVPC: vpc1.ID, AccepterVPC: "missing"},
			wantErr:   true,
			errSubstr: "not found",
		},
		{
			name:      "overlapping CIDRs",
			cfg:       driver.PeeringConfig{RequesterVPC: vpc1.ID, AccepterVPC: vpc3.ID},
			wantErr:   true,
			errSubstr: "overlap",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			peering, peerErr := m.CreatePeeringConnection(ctx, tt.cfg)
			switch {
			case tt.wantErr:
				require.Error(t, peerErr)
				assert.Contains(t, peerErr.Error(), tt.errSubstr)
			default:
				require.NoError(t, peerErr)
				assert.NotEmpty(t, peering.ID)
				assert.Equal(t, "pending-acceptance", peering.Status)
				assert.Equal(t, "test", peering.Tags["env"])
			}
		})
	}
}

func TestAcceptPeeringConnection(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vpc1, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)
	vpc2, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "172.16.0.0/16"})
	require.NoError(t, err)

	peering, err := m.CreatePeeringConnection(ctx, driver.PeeringConfig{
		RequesterVPC: vpc1.ID, AccepterVPC: vpc2.ID,
	})
	require.NoError(t, err)

	tests := []struct {
		name      string
		id        string
		wantErr   bool
		errSubstr string
	}{
		{name: "success", id: peering.ID},
		{name: "already accepted", id: peering.ID, wantErr: true, errSubstr: "expected"},
		{name: "not found", id: "missing", wantErr: true, errSubstr: "not found"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			acceptErr := m.AcceptPeeringConnection(ctx, tt.id)
			switch {
			case tt.wantErr:
				require.Error(t, acceptErr)
				assert.Contains(t, acceptErr.Error(), tt.errSubstr)
			default:
				require.NoError(t, acceptErr)
				// Verify status is now active
				peers, descErr := m.DescribePeeringConnections(ctx, []string{tt.id})
				require.NoError(t, descErr)
				require.Len(t, peers, 1)
				assert.Equal(t, "active", peers[0].Status)
			}
		})
	}
}

func TestCreateNATGateway(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vpc, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)
	subnet, err := m.CreateSubnet(ctx, driver.SubnetConfig{
		VPCID: vpc.ID, CIDRBlock: "10.0.1.0/24",
	})
	require.NoError(t, err)

	tests := []struct {
		name      string
		cfg       driver.NATGatewayConfig
		wantErr   bool
		errSubstr string
	}{
		{
			name: "success",
			cfg:  driver.NATGatewayConfig{SubnetID: subnet.ID, Tags: map[string]string{"env": "test"}},
		},
		{
			name:      "empty subnet",
			cfg:       driver.NATGatewayConfig{SubnetID: ""},
			wantErr:   true,
			errSubstr: "required",
		},
		{
			name:      "subnet not found",
			cfg:       driver.NATGatewayConfig{SubnetID: "missing"},
			wantErr:   true,
			errSubstr: "not found",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			nat, natErr := m.CreateNATGateway(ctx, tt.cfg)
			switch {
			case tt.wantErr:
				require.Error(t, natErr)
				assert.Contains(t, natErr.Error(), tt.errSubstr)
			default:
				require.NoError(t, natErr)
				assert.NotEmpty(t, nat.ID)
				assert.Equal(t, "available", nat.State)
				assert.NotEmpty(t, nat.PublicIP)
				assert.Equal(t, subnet.ID, nat.SubnetID)
			}
		})
	}

	t.Run("delete NAT gateway", func(t *testing.T) {
		nats, descErr := m.DescribeNATGateways(ctx, nil)
		require.NoError(t, descErr)
		require.NotEmpty(t, nats)

		require.NoError(t, m.DeleteNATGateway(ctx, nats[0].ID))

		natsAfter, descErr := m.DescribeNATGateways(ctx, nil)
		require.NoError(t, descErr)
		assert.Empty(t, natsAfter)
	})

	t.Run("delete not found", func(t *testing.T) {
		delErr := m.DeleteNATGateway(ctx, "missing")
		require.Error(t, delErr)
		assert.Contains(t, delErr.Error(), "not found")
	})
}

func TestCreateFlowLog(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vpc, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)

	tests := []struct {
		name      string
		cfg       driver.FlowLogConfig
		wantErr   bool
		errSubstr string
	}{
		{
			name: "VPC flow log",
			cfg:  driver.FlowLogConfig{ResourceID: vpc.ID, ResourceType: "VPC", TrafficType: "ALL"},
		},
		{
			name:      "empty resource ID",
			cfg:       driver.FlowLogConfig{ResourceID: "", ResourceType: "VPC"},
			wantErr:   true,
			errSubstr: "required",
		},
		{
			name:      "resource not found",
			cfg:       driver.FlowLogConfig{ResourceID: "missing", ResourceType: "VPC"},
			wantErr:   true,
			errSubstr: "not found",
		},
		{
			name:      "unsupported resource type",
			cfg:       driver.FlowLogConfig{ResourceID: vpc.ID, ResourceType: "Unknown"},
			wantErr:   true,
			errSubstr: "unsupported",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fl, flErr := m.CreateFlowLog(ctx, tt.cfg)
			switch {
			case tt.wantErr:
				require.Error(t, flErr)
				assert.Contains(t, flErr.Error(), tt.errSubstr)
			default:
				require.NoError(t, flErr)
				assert.NotEmpty(t, fl.ID)
				assert.Equal(t, "ACTIVE", fl.Status)
				assert.Equal(t, "ALL", fl.TrafficType)
			}
		})
	}

	t.Run("get flow log records", func(t *testing.T) {
		fls, descErr := m.DescribeFlowLogs(ctx, nil)
		require.NoError(t, descErr)
		require.NotEmpty(t, fls)

		records, recErr := m.GetFlowLogRecords(ctx, fls[0].ID, 5)
		require.NoError(t, recErr)
		assert.Len(t, records, 5)
		assert.Equal(t, "tcp", records[0].Protocol)
	})

	t.Run("delete flow log", func(t *testing.T) {
		fls, descErr := m.DescribeFlowLogs(ctx, nil)
		require.NoError(t, descErr)
		require.NotEmpty(t, fls)

		require.NoError(t, m.DeleteFlowLog(ctx, fls[0].ID))
	})

	t.Run("delete flow log not found", func(t *testing.T) {
		delErr := m.DeleteFlowLog(ctx, "missing")
		require.Error(t, delErr)
		assert.Contains(t, delErr.Error(), "not found")
	})
}

func TestCreateRouteTable(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vpc, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)

	tests := []struct {
		name      string
		cfg       driver.RouteTableConfig
		wantErr   bool
		errSubstr string
	}{
		{
			name: "success",
			cfg:  driver.RouteTableConfig{VPCID: vpc.ID, Tags: map[string]string{"env": "test"}},
		},
		{
			name:      "empty VPC ID",
			cfg:       driver.RouteTableConfig{VPCID: ""},
			wantErr:   true,
			errSubstr: "required",
		},
		{
			name:      "VPC not found",
			cfg:       driver.RouteTableConfig{VPCID: "missing"},
			wantErr:   true,
			errSubstr: "not found",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rt, rtErr := m.CreateRouteTable(ctx, tt.cfg)
			switch {
			case tt.wantErr:
				require.Error(t, rtErr)
				assert.Contains(t, rtErr.Error(), tt.errSubstr)
			default:
				require.NoError(t, rtErr)
				assert.NotEmpty(t, rt.ID)
				assert.Equal(t, vpc.ID, rt.VPCID)
				// Default local route should be present
				require.Len(t, rt.Routes, 1)
				assert.Equal(t, "10.0.0.0/16", rt.Routes[0].DestinationCIDR)
				assert.Equal(t, "local", rt.Routes[0].TargetType)
			}
		})
	}
}

func TestCreateRoute(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vpc, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)
	rt, err := m.CreateRouteTable(ctx, driver.RouteTableConfig{VPCID: vpc.ID})
	require.NoError(t, err)

	tests := []struct {
		name      string
		rtID      string
		destCIDR  string
		wantErr   bool
		errSubstr string
	}{
		{name: "success", rtID: rt.ID, destCIDR: "0.0.0.0/0"},
		{name: "duplicate route", rtID: rt.ID, destCIDR: "0.0.0.0/0", wantErr: true, errSubstr: "already exists"},
		{name: "route table not found", rtID: "missing", destCIDR: "1.2.3.0/24", wantErr: true, errSubstr: "not found"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			routeErr := m.CreateRoute(ctx, tt.rtID, tt.destCIDR, "igw-123", "internet-gateway")
			switch {
			case tt.wantErr:
				require.Error(t, routeErr)
				assert.Contains(t, routeErr.Error(), tt.errSubstr)
			default:
				require.NoError(t, routeErr)

				rts, descErr := m.DescribeRouteTables(ctx, []string{tt.rtID})
				require.NoError(t, descErr)
				require.Len(t, rts, 1)
				assert.Len(t, rts[0].Routes, 2) // local + new route
			}
		})
	}

	t.Run("delete route", func(t *testing.T) {
		require.NoError(t, m.DeleteRoute(ctx, rt.ID, "0.0.0.0/0"))

		rts, descErr := m.DescribeRouteTables(ctx, []string{rt.ID})
		require.NoError(t, descErr)
		assert.Len(t, rts[0].Routes, 1) // only local route remains
	})

	t.Run("delete route not found", func(t *testing.T) {
		delErr := m.DeleteRoute(ctx, rt.ID, "9.9.9.0/24")
		require.Error(t, delErr)
		assert.Contains(t, delErr.Error(), "not found")
	})
}

func TestCreateNetworkACL(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vpc, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)

	tests := []struct {
		name      string
		vpcID     string
		wantErr   bool
		errSubstr string
	}{
		{name: "success", vpcID: vpc.ID},
		{name: "empty VPC", vpcID: "", wantErr: true, errSubstr: "required"},
		{name: "VPC not found", vpcID: "missing", wantErr: true, errSubstr: "not found"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			acl, aclErr := m.CreateNetworkACL(ctx, tt.vpcID, map[string]string{"env": "test"})
			switch {
			case tt.wantErr:
				require.Error(t, aclErr)
				assert.Contains(t, aclErr.Error(), tt.errSubstr)
			default:
				require.NoError(t, aclErr)
				assert.NotEmpty(t, acl.ID)
				assert.Equal(t, vpc.ID, acl.VPCID)
				// Should have 2 default rules (ingress + egress)
				assert.Len(t, acl.Rules, 2)
			}
		})
	}
}

func TestAddNetworkACLRule(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vpc, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)
	acl, err := m.CreateNetworkACL(ctx, vpc.ID, nil)
	require.NoError(t, err)

	t.Run("add ingress rule", func(t *testing.T) {
		rule := &driver.NetworkACLRule{
			RuleNumber: 50,
			Protocol:   "tcp",
			Action:     "allow",
			CIDR:       "10.0.0.0/8",
			FromPort:   80,
			ToPort:     80,
			Egress:     false,
		}
		require.NoError(t, m.AddNetworkACLRule(ctx, acl.ID, rule))

		acls, descErr := m.DescribeNetworkACLs(ctx, []string{acl.ID})
		require.NoError(t, descErr)
		require.Len(t, acls, 1)
		assert.Len(t, acls[0].Rules, 3) // 2 default + 1 new
		// Rules should be sorted by rule number (50 first)
		assert.Equal(t, 50, acls[0].Rules[0].RuleNumber)
	})

	t.Run("add egress rule", func(t *testing.T) {
		rule := &driver.NetworkACLRule{
			RuleNumber: 200,
			Protocol:   "tcp",
			Action:     "deny",
			CIDR:       "0.0.0.0/0",
			FromPort:   443,
			ToPort:     443,
			Egress:     true,
		}
		require.NoError(t, m.AddNetworkACLRule(ctx, acl.ID, rule))

		acls, descErr := m.DescribeNetworkACLs(ctx, []string{acl.ID})
		require.NoError(t, descErr)
		assert.Len(t, acls[0].Rules, 4)
	})

	t.Run("remove rule", func(t *testing.T) {
		require.NoError(t, m.RemoveNetworkACLRule(ctx, acl.ID, 50, false))

		acls, descErr := m.DescribeNetworkACLs(ctx, []string{acl.ID})
		require.NoError(t, descErr)
		assert.Len(t, acls[0].Rules, 3)
	})

	t.Run("remove rule not found", func(t *testing.T) {
		rmErr := m.RemoveNetworkACLRule(ctx, acl.ID, 999, false)
		require.Error(t, rmErr)
		assert.Contains(t, rmErr.Error(), "not found")
	})

	t.Run("ACL not found", func(t *testing.T) {
		addErr := m.AddNetworkACLRule(ctx, "missing", &driver.NetworkACLRule{RuleNumber: 10})
		require.Error(t, addErr)
		assert.Contains(t, addErr.Error(), "not found")
	})

	t.Run("remove rule ACL not found", func(t *testing.T) {
		rmErr := m.RemoveNetworkACLRule(ctx, "missing", 50, false)
		require.Error(t, rmErr)
		assert.Contains(t, rmErr.Error(), "not found")
	})
}

func TestRejectPeeringConnection(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vpc1, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)
	vpc2, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "172.16.0.0/16"})
	require.NoError(t, err)

	peering, err := m.CreatePeeringConnection(ctx, driver.PeeringConfig{
		RequesterVPC: vpc1.ID, AccepterVPC: vpc2.ID,
	})
	require.NoError(t, err)

	t.Run("success", func(t *testing.T) {
		require.NoError(t, m.RejectPeeringConnection(ctx, peering.ID))

		peers, descErr := m.DescribePeeringConnections(ctx, []string{peering.ID})
		require.NoError(t, descErr)
		require.Len(t, peers, 1)
		assert.Equal(t, "rejected", peers[0].Status)
	})

	t.Run("already rejected", func(t *testing.T) {
		err := m.RejectPeeringConnection(ctx, peering.ID)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "expected")
	})

	t.Run("not found", func(t *testing.T) {
		err := m.RejectPeeringConnection(ctx, "missing")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})
}

func TestDeletePeeringConnection(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vpc1, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)
	vpc2, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "172.16.0.0/16"})
	require.NoError(t, err)

	peering, err := m.CreatePeeringConnection(ctx, driver.PeeringConfig{
		RequesterVPC: vpc1.ID, AccepterVPC: vpc2.ID,
	})
	require.NoError(t, err)

	t.Run("success", func(t *testing.T) {
		require.NoError(t, m.DeletePeeringConnection(ctx, peering.ID))

		peers, descErr := m.DescribePeeringConnections(ctx, []string{peering.ID})
		require.NoError(t, descErr)
		assert.Empty(t, peers)
	})

	t.Run("not found", func(t *testing.T) {
		err := m.DeletePeeringConnection(ctx, "missing")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})
}

func TestDescribePeeringConnectionsFiltered(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vpc1, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)
	vpc2, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "172.16.0.0/16"})
	require.NoError(t, err)
	vpc3, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "192.168.0.0/16"})
	require.NoError(t, err)

	p1, err := m.CreatePeeringConnection(ctx, driver.PeeringConfig{RequesterVPC: vpc1.ID, AccepterVPC: vpc2.ID})
	require.NoError(t, err)
	_, err = m.CreatePeeringConnection(ctx, driver.PeeringConfig{RequesterVPC: vpc1.ID, AccepterVPC: vpc3.ID})
	require.NoError(t, err)

	t.Run("all peerings", func(t *testing.T) {
		peers, descErr := m.DescribePeeringConnections(ctx, nil)
		require.NoError(t, descErr)
		assert.Len(t, peers, 2)
	})

	t.Run("by ID filter", func(t *testing.T) {
		peers, descErr := m.DescribePeeringConnections(ctx, []string{p1.ID})
		require.NoError(t, descErr)
		assert.Len(t, peers, 1)
		assert.Equal(t, p1.ID, peers[0].ID)
	})

	t.Run("unknown ID", func(t *testing.T) {
		peers, descErr := m.DescribePeeringConnections(ctx, []string{"nope"})
		require.NoError(t, descErr)
		assert.Empty(t, peers)
	})
}

func TestDescribeNATGatewaysWithIDFilter(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vpc, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)
	s1, err := m.CreateSubnet(ctx, driver.SubnetConfig{VPCID: vpc.ID, CIDRBlock: "10.0.1.0/24"})
	require.NoError(t, err)
	s2, err := m.CreateSubnet(ctx, driver.SubnetConfig{VPCID: vpc.ID, CIDRBlock: "10.0.2.0/24"})
	require.NoError(t, err)

	nat1, err := m.CreateNATGateway(ctx, driver.NATGatewayConfig{SubnetID: s1.ID})
	require.NoError(t, err)
	_, err = m.CreateNATGateway(ctx, driver.NATGatewayConfig{SubnetID: s2.ID})
	require.NoError(t, err)

	t.Run("all NAT gateways", func(t *testing.T) {
		nats, descErr := m.DescribeNATGateways(ctx, nil)
		require.NoError(t, descErr)
		assert.Len(t, nats, 2)
	})

	t.Run("by ID", func(t *testing.T) {
		nats, descErr := m.DescribeNATGateways(ctx, []string{nat1.ID})
		require.NoError(t, descErr)
		assert.Len(t, nats, 1)
		assert.Equal(t, nat1.ID, nats[0].ID)
	})

	t.Run("unknown ID", func(t *testing.T) {
		nats, descErr := m.DescribeNATGateways(ctx, []string{"nope"})
		require.NoError(t, descErr)
		assert.Empty(t, nats)
	})
}

func TestDescribeFlowLogsWithIDFilter(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vpc, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)

	fl1, err := m.CreateFlowLog(ctx, driver.FlowLogConfig{ResourceID: vpc.ID, ResourceType: "VPC", TrafficType: "ALL"})
	require.NoError(t, err)
	fl2, err := m.CreateFlowLog(ctx, driver.FlowLogConfig{ResourceID: vpc.ID, ResourceType: "VPC", TrafficType: "ACCEPT"})
	require.NoError(t, err)

	t.Run("all flow logs", func(t *testing.T) {
		fls, descErr := m.DescribeFlowLogs(ctx, nil)
		require.NoError(t, descErr)
		assert.Len(t, fls, 2)
	})

	t.Run("by ID", func(t *testing.T) {
		fls, descErr := m.DescribeFlowLogs(ctx, []string{fl1.ID})
		require.NoError(t, descErr)
		assert.Len(t, fls, 1)
		assert.Equal(t, fl1.ID, fls[0].ID)
	})

	t.Run("unknown ID", func(t *testing.T) {
		fls, descErr := m.DescribeFlowLogs(ctx, []string{"nope"})
		require.NoError(t, descErr)
		assert.Empty(t, fls)
	})

	t.Run("flow log records for ACCEPT only", func(t *testing.T) {
		records, recErr := m.GetFlowLogRecords(ctx, fl2.ID, 4)
		require.NoError(t, recErr)
		assert.Len(t, records, 4)

		for _, rec := range records {
			assert.Equal(t, "ACCEPT", rec.Action)
		}
	})
}

func TestDescribeRouteTablesWithIDFilter(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vpc, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)

	rt1, err := m.CreateRouteTable(ctx, driver.RouteTableConfig{VPCID: vpc.ID})
	require.NoError(t, err)
	_, err = m.CreateRouteTable(ctx, driver.RouteTableConfig{VPCID: vpc.ID})
	require.NoError(t, err)

	t.Run("all route tables", func(t *testing.T) {
		rts, descErr := m.DescribeRouteTables(ctx, nil)
		require.NoError(t, descErr)
		assert.Len(t, rts, 2)
	})

	t.Run("by ID", func(t *testing.T) {
		rts, descErr := m.DescribeRouteTables(ctx, []string{rt1.ID})
		require.NoError(t, descErr)
		assert.Len(t, rts, 1)
		assert.Equal(t, rt1.ID, rts[0].ID)
	})

	t.Run("unknown ID", func(t *testing.T) {
		rts, descErr := m.DescribeRouteTables(ctx, []string{"nope"})
		require.NoError(t, descErr)
		assert.Empty(t, rts)
	})
}

func TestDescribeNetworkACLsWithIDFilter(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vpc, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)

	acl1, err := m.CreateNetworkACL(ctx, vpc.ID, nil)
	require.NoError(t, err)
	_, err = m.CreateNetworkACL(ctx, vpc.ID, nil)
	require.NoError(t, err)

	t.Run("all ACLs", func(t *testing.T) {
		acls, descErr := m.DescribeNetworkACLs(ctx, nil)
		require.NoError(t, descErr)
		assert.Len(t, acls, 2)
	})

	t.Run("by ID", func(t *testing.T) {
		acls, descErr := m.DescribeNetworkACLs(ctx, []string{acl1.ID})
		require.NoError(t, descErr)
		assert.Len(t, acls, 1)
		assert.Equal(t, acl1.ID, acls[0].ID)
	})

	t.Run("unknown ID", func(t *testing.T) {
		acls, descErr := m.DescribeNetworkACLs(ctx, []string{"nope"})
		require.NoError(t, descErr)
		assert.Empty(t, acls)
	})
}

func TestDeleteRouteTableNotFound(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	err := m.DeleteRouteTable(ctx, "missing")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not found")
}

func TestDeleteRouteTableSuccess(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vpc, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)

	rt, err := m.CreateRouteTable(ctx, driver.RouteTableConfig{VPCID: vpc.ID})
	require.NoError(t, err)

	require.NoError(t, m.DeleteRouteTable(ctx, rt.ID))

	rts, descErr := m.DescribeRouteTables(ctx, []string{rt.ID})
	require.NoError(t, descErr)
	assert.Empty(t, rts)
}

func TestDeleteNetworkACLNotFound(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	err := m.DeleteNetworkACL(ctx, "missing")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not found")
}

func TestDeleteNetworkACLSuccess(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vpc, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)

	acl, err := m.CreateNetworkACL(ctx, vpc.ID, nil)
	require.NoError(t, err)

	require.NoError(t, m.DeleteNetworkACL(ctx, acl.ID))

	acls, descErr := m.DescribeNetworkACLs(ctx, []string{acl.ID})
	require.NoError(t, descErr)
	assert.Empty(t, acls)
}

func TestGetFlowLogRecordsVariousLimits(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vpc, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)

	fl, err := m.CreateFlowLog(ctx, driver.FlowLogConfig{ResourceID: vpc.ID, ResourceType: "VPC", TrafficType: "ALL"})
	require.NoError(t, err)

	t.Run("default limit when zero", func(t *testing.T) {
		records, recErr := m.GetFlowLogRecords(ctx, fl.ID, 0)
		require.NoError(t, recErr)
		assert.Len(t, records, 10) // defaultFlowLogRecordLimit
	})

	t.Run("custom limit", func(t *testing.T) {
		records, recErr := m.GetFlowLogRecords(ctx, fl.ID, 3)
		require.NoError(t, recErr)
		assert.Len(t, records, 3)
	})

	t.Run("large limit", func(t *testing.T) {
		records, recErr := m.GetFlowLogRecords(ctx, fl.ID, 20)
		require.NoError(t, recErr)
		assert.Len(t, records, 20)
	})

	t.Run("not found", func(t *testing.T) {
		_, recErr := m.GetFlowLogRecords(ctx, "missing", 5)
		require.Error(t, recErr)
		assert.Contains(t, recErr.Error(), "not found")
	})
}

func TestFlowLogSubnetResource(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vpc, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)
	subnet, err := m.CreateSubnet(ctx, driver.SubnetConfig{VPCID: vpc.ID, CIDRBlock: "10.0.1.0/24"})
	require.NoError(t, err)

	fl, err := m.CreateFlowLog(ctx, driver.FlowLogConfig{ResourceID: subnet.ID, ResourceType: "Subnet"})
	require.NoError(t, err)
	assert.NotEmpty(t, fl.ID)
	assert.Equal(t, "ACTIVE", fl.Status)
}

func TestFlowLogRejectTrafficType(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vpc, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)

	fl, err := m.CreateFlowLog(ctx, driver.FlowLogConfig{ResourceID: vpc.ID, ResourceType: "VPC", TrafficType: "REJECT"})
	require.NoError(t, err)

	records, recErr := m.GetFlowLogRecords(ctx, fl.ID, 4)
	require.NoError(t, recErr)
	assert.Len(t, records, 4)

	for _, rec := range records {
		assert.Equal(t, "REJECT", rec.Action)
	}
}

func TestInternetGateway(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vpc, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)

	t.Run("create IGW", func(t *testing.T) {
		igw, err := m.CreateInternetGateway(ctx, driver.InternetGatewayConfig{
			Tags: map[string]string{"env": "test"},
		})
		require.NoError(t, err)
		assert.NotEmpty(t, igw.ID)
		assert.Equal(t, "detached", igw.State)
	})

	t.Run("describe all IGWs", func(t *testing.T) {
		igws, err := m.DescribeInternetGateways(ctx, nil)
		require.NoError(t, err)
		assert.Len(t, igws, 1)
		assert.Equal(t, "detached", igws[0].State)
	})

	t.Run("attach IGW to VPC", func(t *testing.T) {
		igws, _ := m.DescribeInternetGateways(ctx, nil)
		err := m.AttachInternetGateway(ctx, igws[0].ID, vpc.ID)
		require.NoError(t, err)

		igws, _ = m.DescribeInternetGateways(ctx, []string{igws[0].ID})
		require.Len(t, igws, 1)
		assert.Equal(t, "attached", igws[0].State)
		assert.Equal(t, vpc.ID, igws[0].VpcID)
	})

	t.Run("detach IGW", func(t *testing.T) {
		igws, _ := m.DescribeInternetGateways(ctx, nil)
		err := m.DetachInternetGateway(ctx, igws[0].ID, vpc.ID)
		require.NoError(t, err)

		igws, _ = m.DescribeInternetGateways(ctx, []string{igws[0].ID})
		require.Len(t, igws, 1)
		assert.Equal(t, "detached", igws[0].State)
	})

	t.Run("delete IGW", func(t *testing.T) {
		igws, _ := m.DescribeInternetGateways(ctx, nil)
		err := m.DeleteInternetGateway(ctx, igws[0].ID)
		require.NoError(t, err)

		igws, _ = m.DescribeInternetGateways(ctx, nil)
		assert.Empty(t, igws)
	})

	t.Run("delete nonexistent IGW", func(t *testing.T) {
		err := m.DeleteInternetGateway(ctx, "igw-missing")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})

	t.Run("attach to nonexistent VPC", func(t *testing.T) {
		igw, err := m.CreateInternetGateway(ctx, driver.InternetGatewayConfig{})
		require.NoError(t, err)

		err = m.AttachInternetGateway(ctx, igw.ID, "vpc-missing")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})

	t.Run("attach nonexistent IGW", func(t *testing.T) {
		err := m.AttachInternetGateway(ctx, "igw-missing", vpc.ID)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})

	t.Run("detach nonexistent IGW", func(t *testing.T) {
		err := m.DetachInternetGateway(ctx, "igw-missing", vpc.ID)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})

	t.Run("describe by ID", func(t *testing.T) {
		igw, err := m.CreateInternetGateway(ctx, driver.InternetGatewayConfig{})
		require.NoError(t, err)

		igws, err := m.DescribeInternetGateways(ctx, []string{igw.ID})
		require.NoError(t, err)
		require.Len(t, igws, 1)
		assert.Equal(t, igw.ID, igws[0].ID)
	})

	t.Run("describe nonexistent ID", func(t *testing.T) {
		igws, err := m.DescribeInternetGateways(ctx, []string{"igw-missing"})
		require.NoError(t, err)
		assert.Empty(t, igws)
	})
}

func TestElasticIP(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	t.Run("allocate address", func(t *testing.T) {
		eip, err := m.AllocateAddress(ctx, driver.ElasticIPConfig{
			Tags: map[string]string{"env": "test"},
		})
		require.NoError(t, err)
		assert.NotEmpty(t, eip.AllocationID)
		assert.NotEmpty(t, eip.PublicIP)
	})

	t.Run("describe addresses", func(t *testing.T) {
		eips, err := m.DescribeAddresses(ctx, nil)
		require.NoError(t, err)
		assert.Len(t, eips, 1)
	})

	t.Run("associate address", func(t *testing.T) {
		eips, _ := m.DescribeAddresses(ctx, nil)
		assocID, err := m.AssociateAddress(ctx, eips[0].AllocationID, driver.AssociateAddressInput{InstanceID: "i-12345"})
		require.NoError(t, err)
		assert.NotEmpty(t, assocID)

		eips, _ = m.DescribeAddresses(ctx, []string{eips[0].AllocationID})
		require.Len(t, eips, 1)
		assert.Equal(t, assocID, eips[0].AssociationID)
		assert.Equal(t, "i-12345", eips[0].InstanceID)
	})

	t.Run("disassociate address", func(t *testing.T) {
		eips, _ := m.DescribeAddresses(ctx, nil)
		err := m.DisassociateAddress(ctx, eips[0].AssociationID)
		require.NoError(t, err)

		eips, _ = m.DescribeAddresses(ctx, nil)
		assert.Equal(t, "", eips[0].AssociationID)
		assert.Equal(t, "", eips[0].InstanceID)
	})

	t.Run("release address", func(t *testing.T) {
		eips, _ := m.DescribeAddresses(ctx, nil)
		err := m.ReleaseAddress(ctx, eips[0].AllocationID)
		require.NoError(t, err)

		eips, _ = m.DescribeAddresses(ctx, nil)
		assert.Empty(t, eips)
	})

	t.Run("release nonexistent", func(t *testing.T) {
		err := m.ReleaseAddress(ctx, "eipalloc-missing")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})

	t.Run("associate nonexistent allocation", func(t *testing.T) {
		_, err := m.AssociateAddress(ctx, "eipalloc-missing", driver.AssociateAddressInput{InstanceID: "i-12345"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})

	t.Run("disassociate nonexistent", func(t *testing.T) {
		err := m.DisassociateAddress(ctx, "eipassoc-missing")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})

	t.Run("describe by ID", func(t *testing.T) {
		eip, err := m.AllocateAddress(ctx, driver.ElasticIPConfig{})
		require.NoError(t, err)

		eips, err := m.DescribeAddresses(ctx, []string{eip.AllocationID})
		require.NoError(t, err)
		require.Len(t, eips, 1)
		assert.Equal(t, eip.AllocationID, eips[0].AllocationID)
	})

	t.Run("describe nonexistent ID", func(t *testing.T) {
		eips, err := m.DescribeAddresses(ctx, []string{"eipalloc-missing"})
		require.NoError(t, err)
		assert.Empty(t, eips)
	})
}

func TestRouteTableAssociation(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vpc, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)

	subnet, err := m.CreateSubnet(ctx, driver.SubnetConfig{VPCID: vpc.ID, CIDRBlock: "10.0.1.0/24"})
	require.NoError(t, err)

	rt, err := m.CreateRouteTable(ctx, driver.RouteTableConfig{VPCID: vpc.ID})
	require.NoError(t, err)

	t.Run("associate route table", func(t *testing.T) {
		assoc, err := m.AssociateRouteTable(ctx, rt.ID, subnet.ID)
		require.NoError(t, err)
		assert.NotEmpty(t, assoc.ID)
		assert.Equal(t, rt.ID, assoc.RouteTableID)
		assert.Equal(t, subnet.ID, assoc.SubnetID)
	})

	t.Run("disassociate route table", func(t *testing.T) {
		assoc, err := m.AssociateRouteTable(ctx, rt.ID, subnet.ID)
		require.NoError(t, err)

		err = m.DisassociateRouteTable(ctx, assoc.ID)
		require.NoError(t, err)
	})

	t.Run("associate nonexistent route table", func(t *testing.T) {
		_, err := m.AssociateRouteTable(ctx, "rt-missing", subnet.ID)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})

	t.Run("disassociate nonexistent", func(t *testing.T) {
		err := m.DisassociateRouteTable(ctx, "rtbassoc-missing")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})
}

func TestTagMutation(t *testing.T) {
	ctx := context.Background()

	t.Run("VPC tags update + remove", func(t *testing.T) {
		m := newTestMock()
		v, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16", Tags: map[string]string{"env": "stage"}})
		require.NoError(t, err)

		require.NoError(t, m.UpdateVPCTags(ctx, v.ID, map[string]string{"env": "prod", "team": "platform"}))
		got, err := m.DescribeVPCs(ctx, []string{v.ID})
		require.NoError(t, err)
		assert.Equal(t, "prod", got[0].Tags["env"])
		assert.Equal(t, "platform", got[0].Tags["team"])

		require.NoError(t, m.RemoveVPCTags(ctx, v.ID, []string{"env", "missing"}))
		got, err = m.DescribeVPCs(ctx, []string{v.ID})
		require.NoError(t, err)
		_, has := got[0].Tags["env"]
		assert.False(t, has)
		assert.Equal(t, "platform", got[0].Tags["team"])
	})

	t.Run("Subnet tags update + remove", func(t *testing.T) {
		m := newTestMock()
		v, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
		require.NoError(t, err)
		s, err := m.CreateSubnet(ctx, driver.SubnetConfig{VPCID: v.ID, CIDRBlock: "10.0.1.0/24"})
		require.NoError(t, err)

		require.NoError(t, m.UpdateSubnetTags(ctx, s.ID, map[string]string{"tier": "private"}))
		got, err := m.DescribeSubnets(ctx, []string{s.ID})
		require.NoError(t, err)
		assert.Equal(t, "private", got[0].Tags["tier"])

		require.NoError(t, m.RemoveSubnetTags(ctx, s.ID, []string{"tier"}))
		got, err = m.DescribeSubnets(ctx, []string{s.ID})
		require.NoError(t, err)
		_, has := got[0].Tags["tier"]
		assert.False(t, has)
	})

	t.Run("Firewall rule tags update + remove", func(t *testing.T) {
		m := newTestMock()
		v, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
		require.NoError(t, err)
		sg, err := m.CreateSecurityGroup(ctx, driver.SecurityGroupConfig{Name: "web", VPCID: v.ID})
		require.NoError(t, err)

		require.NoError(t, m.UpdateSecurityGroupTags(ctx, sg.ID, map[string]string{"role": "web"}))
		got, err := m.DescribeSecurityGroups(ctx, []string{sg.ID})
		require.NoError(t, err)
		assert.Equal(t, "web", got[0].Tags["role"])

		require.NoError(t, m.RemoveSecurityGroupTags(ctx, sg.ID, []string{"role"}))
		got, err = m.DescribeSecurityGroups(ctx, []string{sg.ID})
		require.NoError(t, err)
		_, has := got[0].Tags["role"]
		assert.False(t, has)
	})

	t.Run("missing resource errors", func(t *testing.T) {
		m := newTestMock()
		require.Error(t, m.UpdateVPCTags(ctx, "net-nope", map[string]string{"k": "v"}))
		require.Error(t, m.RemoveVPCTags(ctx, "net-nope", []string{"k"}))
		require.Error(t, m.UpdateSubnetTags(ctx, "subnet-nope", map[string]string{"k": "v"}))
		require.Error(t, m.RemoveSubnetTags(ctx, "subnet-nope", []string{"k"}))
		require.Error(t, m.UpdateSecurityGroupTags(ctx, "fw-nope", map[string]string{"k": "v"}))
		require.Error(t, m.RemoveSecurityGroupTags(ctx, "fw-nope", []string{"k"}))
	})
}

// TestDeleteVPCInUseByChild covers the provider-layer delete guard: a network
// referenced by a subnetwork or a firewall rule cannot be deleted (typed-API
// callers get the same protection as an SDK/CLI caller), and the delete succeeds
// once the child is removed or when the network is unreferenced.
func TestDeleteVPCInUseByChild(t *testing.T) {
	ctx := context.Background()

	t.Run("blocked by subnetwork", func(t *testing.T) {
		m := newTestMock()

		vpc, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
		require.NoError(t, err)

		sub, err := m.CreateSubnet(ctx, driver.SubnetConfig{VPCID: vpc.ID, CIDRBlock: "10.0.1.0/24"})
		require.NoError(t, err)

		err = m.DeleteVPC(ctx, vpc.ID)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "already being used")
		assert.Contains(t, err.Error(), "subnetwork")

		// The network must still exist (delete rejected, not partially applied).
		vpcs, err := m.DescribeVPCs(ctx, []string{vpc.ID})
		require.NoError(t, err)
		assert.Len(t, vpcs, 1)

		// Delete the child, then the network deletes cleanly.
		require.NoError(t, m.DeleteSubnet(ctx, sub.ID))
		require.NoError(t, m.DeleteVPC(ctx, vpc.ID))
	})

	t.Run("blocked by firewall", func(t *testing.T) {
		m := newTestMock()

		vpc, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
		require.NoError(t, err)

		fw, err := m.CreateSecurityGroup(ctx, driver.SecurityGroupConfig{Name: "allow-ssh", VPCID: vpc.ID})
		require.NoError(t, err)

		err = m.DeleteVPC(ctx, vpc.ID)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "firewall")

		require.NoError(t, m.DeleteSecurityGroup(ctx, fw.ID))
		require.NoError(t, m.DeleteVPC(ctx, vpc.ID))
	})

	t.Run("unreferenced network deletes", func(t *testing.T) {
		m := newTestMock()

		vpc, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
		require.NoError(t, err)
		require.NoError(t, m.DeleteVPC(ctx, vpc.ID))
	})
}

// Portable-API parity with AWS/Azure: a route-table association must not
// outlive its subnet.
func TestDeleteSubnet_CascadesRouteTableAssociations(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vpc, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)
	s, err := m.CreateSubnet(ctx, driver.SubnetConfig{VPCID: vpc.ID, CIDRBlock: "10.0.1.0/24"})
	require.NoError(t, err)
	rt, err := m.CreateRouteTable(ctx, driver.RouteTableConfig{VPCID: vpc.ID})
	require.NoError(t, err)
	assoc, err := m.AssociateRouteTable(ctx, rt.ID, s.ID)
	require.NoError(t, err)

	require.NoError(t, m.DeleteSubnet(ctx, s.ID))
	require.Error(t, m.DisassociateRouteTable(ctx, assoc.ID), "association must die with the subnet")
}

// TestCreatedAtUsesClock: networks, subnets and firewalls carry the provider
// clock's creation time.
func TestCreatedAtUsesClock(t *testing.T) {
	ctx := context.Background()
	clk := config.NewFakeClock(time.Date(2024, 7, 8, 9, 10, 11, 0, time.UTC))
	m := New(config.NewOptions(config.WithClock(clk), config.WithProjectID("test-project")))

	v, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/8"})
	require.NoError(t, err)
	assert.Equal(t, clk.Now(), v.CreatedAt)

	clk.Advance(time.Hour)

	s, err := m.CreateSubnet(ctx, driver.SubnetConfig{VPCID: v.ID, CIDRBlock: "10.1.0.0/24", AvailabilityZone: "us-central1"})
	require.NoError(t, err)
	assert.Equal(t, clk.Now(), s.CreatedAt)

	clk.Advance(time.Hour)

	sg, err := m.CreateSecurityGroup(ctx, driver.SecurityGroupConfig{Name: "fw", VPCID: v.ID})
	require.NoError(t, err)
	assert.Equal(t, clk.Now(), sg.CreatedAt)

	got, err := m.DescribeVPCs(ctx, []string{v.ID})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, time.Date(2024, 7, 8, 9, 10, 11, 0, time.UTC), got[0].CreatedAt)
}

// raceCalls is how many calls each provider race makes at once.
const raceCalls = 16

// raceAll runs call(i) raceCalls times at once and returns the errors.
func raceAll(call func(i int) error) []error {
	errs := make([]error, raceCalls)

	var wg sync.WaitGroup

	for i := range raceCalls {
		wg.Add(1)

		go func() {
			defer wg.Done()

			errs[i] = call(i)
		}()
	}

	wg.Wait()

	return errs
}

func wantErrCode(t *testing.T, what string, err error, code cerrors.Code) {
	t.Helper()

	if cerrors.GetCode(err) != code {
		t.Fatalf("%s: err %v, want %s", what, err, code)
	}
}

// namedNetwork creates a network named name with one subnetwork per cidr.
func namedNetwork(t *testing.T, m *Mock, name string, cidrs ...string) string {
	t.Helper()

	ctx := context.Background()

	v, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/8", Tags: map[string]string{NetworkNameTag: name}})
	if err != nil {
		t.Fatal(err)
	}

	for i, cidr := range cidrs {
		_, err := m.CreateSubnet(ctx, driver.SubnetConfig{
			VPCID: v.ID, CIDRBlock: cidr, AvailabilityZone: "us-central1",
			Tags: map[string]string{subnetNameTag: fmt.Sprintf("%s-s%d", name, i)},
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	return v.ID
}

func peeringTo(name, peer string) *driver.GCPNetworkPeering {
	return &driver.GCPNetworkPeering{Name: name, Network: "global/networks/" + peer}
}

// peeringNamed returns the peering called name of network.
func peeringNamed(t *testing.T, m *Mock, network, name string) driver.GCPNetworkPeering {
	t.Helper()

	all, err := m.ListGCPPeerings(context.Background(), "test-project", network)
	if err != nil {
		t.Fatal(err)
	}

	for _, p := range all {
		if p.Name == name {
			return p
		}
	}

	t.Fatalf("network %s has no peering %s: %+v", network, name, all)

	return driver.GCPNetworkPeering{}
}

func TestGCPNetworkPeeringLifecycle(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	const proj = "test-project"

	namedNetwork(t, m, "a", "10.1.0.0/24")
	namedNetwork(t, m, "b", "10.2.0.0/24")

	if err := m.AddGCPPeering(ctx, proj, "a", peeringTo("a-b", "b")); err != nil {
		t.Fatalf("add a-b: %v", err)
	}

	p := peeringNamed(t, m, "a", "a-b")
	if p.State != peeringInactive || p.Network != "projects/test-project/global/networks/b" {
		t.Fatalf("one-sided peering = %+v, want INACTIVE to projects/test-project/global/networks/b", p)
	}

	if !p.AutoCreateRoutes || !p.ExchangeSubnetRoutes || !*p.ExportSubnetRoutesWithPublicIP ||
		*p.ExportCustomRoutes || *p.ImportCustomRoutes || p.StackType != defaultPeeringStack {
		t.Fatalf("defaults = %+v", p)
	}

	if err := m.AddGCPPeering(ctx, proj, "b", peeringTo("b-a", "a")); err != nil {
		t.Fatalf("add b-a: %v", err)
	}

	if got := peeringNamed(t, m, "a", "a-b").State; got != peeringActive {
		t.Fatalf("state after the peer peers back = %s, want ACTIVE", got)
	}

	export := true
	if err := m.UpdateGCPPeering(ctx, proj, "a", &driver.GCPNetworkPeering{Name: "a-b", ExportCustomRoutes: &export}); err != nil {
		t.Fatalf("update: %v", err)
	}

	if p := peeringNamed(t, m, "a", "a-b"); !*p.ExportCustomRoutes || !*p.ExportSubnetRoutesWithPublicIP {
		t.Fatalf("after update = %+v, want exportCustomRoutes set and the rest kept", p)
	}

	if err := m.RemoveGCPPeering(ctx, proj, "a", "a-b"); err != nil {
		t.Fatalf("remove: %v", err)
	}

	if all, _ := m.ListGCPPeerings(ctx, proj, "a"); len(all) != 0 {
		t.Fatalf("peerings after remove = %+v", all)
	}

	v, _ := m.findNetwork(proj, "a")
	if _, kept := v.Tags[peeringsTag]; kept {
		t.Fatal("removing the last peering left the peerings tag")
	}
}

func TestGCPNetworkPeeringRejections(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	const proj = "test-project"

	namedNetwork(t, m, "va", "10.1.0.0/24")
	namedNetwork(t, m, "vb", "10.2.0.0/24")
	namedNetwork(t, m, "vc", "10.1.0.128/25")

	if err := m.AddGCPPeering(ctx, proj, "va", peeringTo("a-b", "vb")); err != nil {
		t.Fatal(err)
	}

	if err := m.AddGCPPeering(ctx, proj, "va", peeringTo("a-c", "vc")); err != nil {
		t.Fatalf("one-sided peering with an overlapping network: %v", err)
	}

	tests := []struct {
		name    string
		network string
		p       *driver.GCPNetworkPeering
		want    cerrors.Code
	}{
		{"missing network", "nope", peeringTo("x", "vb"), cerrors.NotFound},
		{"missing name", "va", peeringTo("", "vb"), cerrors.InvalidArgument},
		{"missing peer", "va", &driver.GCPNetworkPeering{Name: "x"}, cerrors.InvalidArgument},
		{"itself", "va", peeringTo("x", "va"), cerrors.InvalidArgument},
		{"taken name", "va", peeringTo("a-b", "vc"), cerrors.InvalidArgument},
		{"same peer twice", "va", peeringTo("a-b-2", "vb"), cerrors.InvalidArgument},
		{"peer not found", "va", peeringTo("x", "gone"), cerrors.NotFound},
		{"overlapping ranges", "vc", peeringTo("c-a", "va"), cerrors.InvalidArgument},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantErrCode(t, tt.name, m.AddGCPPeering(ctx, proj, tt.network, tt.p), tt.want)
		})
	}

	wantErrCode(t, "remove missing", m.RemoveGCPPeering(ctx, proj, "va", "nope"), cerrors.NotFound)
	wantErrCode(t, "update missing", m.UpdateGCPPeering(ctx, proj, "va", peeringTo("nope", "")), cerrors.NotFound)

	if all, _ := m.ListGCPPeerings(ctx, proj, "va"); len(all) != 2 {
		t.Fatalf("rejected changes touched the peerings: %+v", all)
	}
}

func TestConcurrentGCPPeeringAddsKeepEveryEntry(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	namedNetwork(t, m, "hub")

	for i := range raceCalls {
		namedNetwork(t, m, fmt.Sprintf("spoke%d", i))
	}

	for _, err := range raceAll(func(i int) error {
		return m.AddGCPPeering(ctx, "test-project", "hub", peeringTo(fmt.Sprintf("p%d", i), fmt.Sprintf("spoke%d", i)))
	}) {
		if err != nil {
			t.Fatalf("add: %v", err)
		}
	}

	if all, _ := m.ListGCPPeerings(ctx, "test-project", "hub"); len(all) != raceCalls {
		t.Fatalf("hub has %d peerings, want %d", len(all), raceCalls)
	}
}

func TestGCPSubnetPatchFingerprintGeneration(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vpcID := namedNetwork(t, m, "n")

	s, err := m.CreateSubnet(ctx, driver.SubnetConfig{VPCID: vpcID, CIDRBlock: "10.1.0.0/24",
		Tags: map[string]string{"cloudemu:gcpSubnetPGA": "true"}})
	if err != nil {
		t.Fatal(err)
	}

	read := func() driver.SubnetInfo {
		got, _ := m.DescribeSubnets(ctx, []string{s.ID})
		return got[0]
	}

	zero := 0
	if err := m.PatchGCPSubnet(ctx, s.ID, driver.GCPSubnetPatch{IfGeneration: &zero,
		SetTags: map[string]string{"cloudemu:gcpSubnetDesc": "first"}, RemoveTags: []string{"cloudemu:gcpSubnetPGA"}}); err != nil {
		t.Fatalf("patch at generation 0: %v", err)
	}

	got := read()
	if got.Tags[driver.GCPSubnetGenerationTag] != "1" || got.Tags["cloudemu:gcpSubnetDesc"] != "first" ||
		got.Tags["cloudemu:gcpSubnetPGA"] != "" {
		t.Fatalf("after patch tags = %v", got.Tags)
	}

	wantErrCode(t, "stale generation", m.PatchGCPSubnet(ctx, s.ID, driver.GCPSubnetPatch{IfGeneration: &zero,
		SetTags: map[string]string{"cloudemu:gcpSubnetDesc": "stale"}}), cerrors.FailedPrecondition)

	if read().Tags["cloudemu:gcpSubnetDesc"] != "first" {
		t.Fatal("a stale patch changed the subnetwork")
	}

	if err := m.PatchGCPSubnet(ctx, s.ID, driver.GCPSubnetPatch{CIDRBlock: "10.1.0.0/23"}); err != nil {
		t.Fatalf("unchecked patch: %v", err)
	}

	if got := read(); got.CIDRBlock != "10.1.0.0/23" || got.Tags[driver.GCPSubnetGenerationTag] != "2" {
		t.Fatalf("after expand cidr=%s generation=%s", got.CIDRBlock, got.Tags[driver.GCPSubnetGenerationTag])
	}

	wantErrCode(t, "missing subnetwork", m.PatchGCPSubnet(ctx, "nope", driver.GCPSubnetPatch{}), cerrors.NotFound)
}

func TestConcurrentGCPSubnetPatchFingerprintOneWins(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	s, err := m.CreateSubnet(ctx, driver.SubnetConfig{VPCID: namedNetwork(t, m, "n"), CIDRBlock: "10.1.0.0/24"})
	if err != nil {
		t.Fatal(err)
	}

	zero := 0
	wins := 0

	for _, err := range raceAll(func(i int) error {
		return m.PatchGCPSubnet(ctx, s.ID, driver.GCPSubnetPatch{IfGeneration: &zero,
			SetTags: map[string]string{"cloudemu:gcpSubnetDesc": strconv.Itoa(i)}})
	}) {
		switch {
		case err == nil:
			wins++
		case cerrors.GetCode(err) != cerrors.FailedPrecondition:
			t.Fatalf("patch: %v", err)
		}
	}

	if wins != 1 {
		t.Fatalf("%d patches applied at one generation, want 1", wins)
	}
}

// insertPeeringRange reserves a VPC_PEERING range of prefix in project and
// returns the address it got.
func insertPeeringRange(m *Mock, project, name string, prefix int, address string) (string, error) {
	body := map[string]any{"name": name, "purpose": "VPC_PEERING", "addressType": "INTERNAL",
		"prefixLength": prefix, "network": "global/networks/n"}
	if address != "" {
		body["address"] = address
	}

	raw, _ := json.Marshal(body)

	ctx := context.Background()
	if err := m.InsertGCPAddress(ctx, driver.GCPAddress{Project: project, Scope: driver.GCPScopeGlobal, Name: name, Body: raw}); err != nil {
		return "", err
	}

	a, err := m.GetGCPAddress(ctx, project, driver.GCPScopeGlobal, name)
	if err != nil {
		return "", err
	}

	obj, err := addressObject(a.Body)

	return str(obj, fieldAddress), err
}

func TestGCPPeeringRangeReservations(t *testing.T) {
	m := newTestMock()

	if _, err := m.CreateSubnet(context.Background(), driver.SubnetConfig{
		VPCID: namedNetwork(t, m, "n"), CIDRBlock: "10.0.0.0/16",
	}); err != nil {
		t.Fatal(err)
	}

	steps := []struct {
		name, project, pinned string
		prefix                int
		want                  string
	}{
		{"skips the subnetwork range", "test-project", "", 16, "10.1.0.0"},
		{"skips the first range", "test-project", "", 16, "10.2.0.0"},
		{"pinned address kept", "test-project", "10.9.0.0", 16, "10.9.0.0"},
		{"skips a pinned range", "test-project", "", 20, "10.3.0.0"},
		{"other projects do not block", "other", "", 16, "10.0.0.0"},
	}

	for _, s := range steps {
		got, err := insertPeeringRange(m, s.project, s.name, s.prefix, s.pinned)
		if err != nil || got != s.want {
			t.Fatalf("%s: address %q err %v, want %s", s.name, got, err, s.want)
		}
	}

	_, err := insertPeeringRange(m, "test-project", "whole-pool", 8, "")
	wantErrCode(t, "exhausted pool", err, cerrors.ResourceExhausted)
}

func TestConcurrentGCPPeeringRangesDistinct(t *testing.T) {
	m := newTestMock()

	got := make([]string, raceCalls)

	for _, err := range raceAll(func(i int) error {
		var err error
		got[i], err = insertPeeringRange(m, "test-project", fmt.Sprintf("r%d", i), 16, "")

		return err
	}) {
		if err != nil {
			t.Fatalf("reserve: %v", err)
		}
	}

	seen := map[string]bool{}

	for _, ip := range got {
		if seen[ip] {
			t.Fatalf("two reservations got %s", ip)
		}

		seen[ip] = true
	}
}

// TestPeeringValuesAndNetworkInUse: AddGCPPeering checks the values of a
// peering and fills the update strategy, and a network with a peering of its own
// cannot be deleted.
func TestPeeringValuesAndNetworkInUse(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	n1 := namedNetwork(t, m, "n1")
	n2 := namedNetwork(t, m, "n2")

	for want, p := range map[string]*driver.GCPNetworkPeering{
		"networkPeering.name":           {Name: "Bad", Network: "n2"},
		"networkPeering.stackType":      {Name: "p", Network: "n2", StackType: "IPV6_ONLY"},
		"networkPeering.updateStrategy": {Name: "p", Network: "n2", UpdateStrategy: "FAST"},
	} {
		wantRefusal(t, m.AddGCPPeering(ctx, "test-project", "n1", p), want)
	}

	requireNoError(t, m.AddGCPPeering(ctx, "test-project", "n1", peeringTo("p", "n2")))

	if got := peeringNamed(t, m, "n1", "p").UpdateStrategy; got != "INDEPENDENT" {
		t.Errorf("updateStrategy = %q, want INDEPENDENT", got)
	}

	wantRefusal(t, m.UpdateGCPPeering(ctx, "test-project", "n1",
		&driver.GCPNetworkPeering{Name: "p", UpdateStrategy: "FAST"}), "networkPeering.updateStrategy")

	wantRefusal(t, m.DeleteVPC(ctx, n1), "is already being used by 'projects/test-project/global/networks/n1/peerings/p'")
	requireNoError(t, m.DeleteVPC(ctx, n2)) // only the other network still has the peering
}
