package vpc

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// TestPacketRulesOfInstance: the security groups are one stateful layer and the
// network ACL of the subnet, in rule order, is another.
func TestPacketRulesOfInstance(t *testing.T) {
	m, ctx := newMock(), context.Background()
	vpcID, subnetID := mustVPC(t, m)

	sg, err := m.CreateSecurityGroup(ctx, driver.SecurityGroupConfig{Name: "web", Description: "web", VPCID: vpcID})
	if err != nil {
		t.Fatal(err)
	}

	if err := m.AddIngressRule(ctx, sg.ID, driver.SecurityRule{Protocol: "tcp", FromPort: 80, ToPort: 80, CIDR: "10.0.0.0/16"}); err != nil {
		t.Fatal(err)
	}

	a := &driver.Attachment{VPCID: vpcID, SubnetID: subnetID, SecurityGroupIDs: []string{sg.ID, "sg-deleted"}}
	if err := m.Attach(ctx, a); err != nil {
		t.Fatal(err)
	}

	layers, err := m.PacketRules(ctx, a)
	if err != nil {
		t.Fatal(err)
	}

	if len(layers) != 2 || !layers[0].Stateful || layers[1].Stateful || !layers[1].SubnetBoundary {
		t.Fatalf("layers = %+v, want a stateful group and a stateless ACL at the subnet", layers)
	}

	in := layers[0].Rules[0]
	if in.Egress || in.FromPort != 80 || in.Action != driver.PacketAllow || in.Peers[0].CIDR != "10.0.0.0/16" {
		t.Errorf("group rule = %+v, want tcp 80 from 10.0.0.0/16", in)
	}

	for i := 1; i < len(layers[1].Rules); i++ {
		if layers[1].Rules[i].Priority < layers[1].Rules[i-1].Priority {
			t.Errorf("ACL rules are out of order: %+v", layers[1].Rules)
		}
	}
}
