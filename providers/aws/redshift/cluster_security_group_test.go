package redshift

import (
	"context"
	"strings"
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

	groups, err := m.DescribeClusterSecurityGroups(ctx, nil)
	requireNoError(t, err)
	assertEqual(t, 1, len(groups))
	assertEqual(t, "default", groups[0].Name)

	requireFault(t, m.DeleteClusterSecurityGroup(ctx, "default"), "InvalidClusterSecurityGroupState")
	requireFault(t, m.DeleteClusterSecurityGroup(ctx, "nope"), "ClusterSecurityGroupNotFound")

	_, err = m.DescribeClusterSecurityGroups(ctx, &rdbdriver.RedshiftSecurityGroupFilter{Name: "nope"})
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

func TestDescribeClusterSecurityGroupsByTag(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateClusterSecurityGroup(ctx, "one", "d", map[string]string{"env": "dev", "team": "data"})
	requireNoError(t, err)
	_, err = m.CreateClusterSecurityGroup(ctx, "two", "d", map[string]string{"env": "prod"})
	requireNoError(t, err)

	tests := []struct {
		name   string
		filter *rdbdriver.RedshiftSecurityGroupFilter
		want   string
	}{
		{"no filter", nil, "default one two"},
		{"key", &rdbdriver.RedshiftSecurityGroupFilter{TagKeys: []string{"env"}}, "one two"},
		{"any of the keys", &rdbdriver.RedshiftSecurityGroupFilter{TagKeys: []string{"team", "x"}}, "one"},
		{"value", &rdbdriver.RedshiftSecurityGroupFilter{TagValues: []string{"prod"}}, "two"},
		{"key and value on different tags", &rdbdriver.RedshiftSecurityGroupFilter{
			TagKeys: []string{"env"}, TagValues: []string{"data"},
		}, "one"},
		{"name without the tag", &rdbdriver.RedshiftSecurityGroupFilter{Name: "two", TagKeys: []string{"team"}}, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			groups, err := m.DescribeClusterSecurityGroups(ctx, tt.filter)
			requireNoError(t, err)

			names := make([]string, 0, len(groups))
			for i := range groups {
				names = append(names, groups[i].Name)
			}

			assertEqual(t, tt.want, strings.Join(names, " "))
		})
	}
}
