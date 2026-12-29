package redshift

import (
	"context"
	"testing"

	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

func TestClusterSecurityGroups(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	sg, err := m.CreateClusterSecurityGroup(ctx, "MyGroup", "d", map[string]string{"env": "dev"})
	requireNoError(t, err)
	assertEqual(t, "mygroup", sg.Name)
	assertEqual(t, "dev", sg.Tags["env"])

	_, err = m.CreateClusterSecurityGroup(ctx, "mygroup", "d", nil)
	requireFault(t, err, "ClusterSecurityGroupAlreadyExists")

	cidr := rdbdriver.RedshiftIngressRule{CIDRIP: "10.0.0.0/8"}
	ec2 := rdbdriver.RedshiftIngressRule{EC2SecurityGroupName: "web", EC2SecurityGroupOwnerID: "123456789012"}

	_, err = m.AuthorizeClusterSecurityGroupIngress(ctx, "mygroup", cidr)
	requireNoError(t, err)
	sg, err = m.AuthorizeClusterSecurityGroupIngress(ctx, "mygroup", ec2)
	requireNoError(t, err)
	assertEqual(t, "authorized", sg.IPRanges[0].Status)
	assertEqual(t, "web", sg.EC2SecurityGroups[0].Name)

	// Changing a returned group does not change the stored one.
	sg.IPRanges[0].CIDRIP = "changed"

	_, err = m.AuthorizeClusterSecurityGroupIngress(ctx, "mygroup", cidr)
	requireFault(t, err, "AuthorizationAlreadyExists")

	sg, err = m.RevokeClusterSecurityGroupIngress(ctx, "mygroup", cidr)
	requireNoError(t, err)
	assertEqual(t, 0, len(sg.IPRanges))
	_, err = m.RevokeClusterSecurityGroupIngress(ctx, "mygroup", cidr)
	requireFault(t, err, "AuthorizationNotFound")

	_, err = m.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "c1", ClusterSecurityGroups: []string{"mygroup"}})
	requireNoError(t, err)
	requireFault(t, m.DeleteClusterSecurityGroup(ctx, "mygroup"), "InvalidClusterSecurityGroupState")
	requireNoError(t, m.DeleteCluster(ctx, "c1"))
	requireNoError(t, m.DeleteClusterSecurityGroup(ctx, "mygroup"))

	assertEqual(t, "4002 4004 4004 4004 4003", eventIDs(t, m, "cluster-security-group", "mygroup"))
}

func TestClusterSecurityGroupErrors(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	groups, err := m.DescribeClusterSecurityGroups(ctx, "")
	requireNoError(t, err)
	assertEqual(t, 1, len(groups))
	assertEqual(t, "default", groups[0].Name)

	requireFault(t, m.DeleteClusterSecurityGroup(ctx, "default"), "InvalidClusterSecurityGroupState")
	requireFault(t, m.DeleteClusterSecurityGroup(ctx, "nope"), "ClusterSecurityGroupNotFound")

	_, err = m.DescribeClusterSecurityGroups(ctx, "nope")
	requireFault(t, err, "ClusterSecurityGroupNotFound")
	_, err = m.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "c1", ClusterSecurityGroups: []string{"nope"}})
	requireFault(t, err, "ClusterSecurityGroupNotFound")

	for _, name := range []string{"", "Default", "has space"} {
		_, err = m.CreateClusterSecurityGroup(ctx, name, "d", nil)
		assertError(t, err, true)
	}

	for _, rule := range []rdbdriver.RedshiftIngressRule{
		{}, {CIDRIP: "10.0.0.0"}, {EC2SecurityGroupName: "web"},
		{CIDRIP: "10.0.0.0/8", EC2SecurityGroupName: "web", EC2SecurityGroupOwnerID: "1"},
	} {
		_, err = m.AuthorizeClusterSecurityGroupIngress(ctx, "default", rule)
		assertError(t, err, true)
	}
}
