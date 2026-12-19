package redshift_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsredshift "github.com/aws/aws-sdk-go-v2/service/redshift"
	"github.com/aws/aws-sdk-go-v2/service/redshift/types"
	"github.com/aws/smithy-go"
)

const (
	roleA = "arn:aws:iam::123456789012:role/RedshiftA"
	roleB = "arn:aws:iam::123456789012:role/RedshiftB"
)

func createRolesCluster(t *testing.T, client *awsredshift.Client, id string, extra func(*awsredshift.CreateClusterInput)) {
	t.Helper()

	in := &awsredshift.CreateClusterInput{
		ClusterIdentifier:  aws.String(id),
		MasterUsername:     aws.String("admin"),
		MasterUserPassword: aws.String("Sup3rSecret!"),
		NodeType:           aws.String("dc2.large"),
	}
	if extra != nil {
		extra(in)
	}

	if _, err := client.CreateCluster(context.Background(), in); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
}

func roleARNs(c *types.Cluster) []string {
	out := make([]string, 0, len(c.IamRoles))
	for _, r := range c.IamRoles {
		out = append(out, aws.ToString(r.IamRoleArn))
	}

	return out
}

func apiErrorCode(err error) string {
	var ae smithy.APIError
	if errors.As(err, &ae) {
		return ae.ErrorCode()
	}

	return ""
}

func TestSDKRedshiftClusterIamRoles(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	createRolesCluster(t, client, "roles-wh", func(in *awsredshift.CreateClusterInput) {
		in.IamRoles = []string{roleA}
		in.DefaultIamRoleArn = aws.String(roleA)
	})

	desc, err := client.DescribeClusters(ctx, &awsredshift.DescribeClustersInput{ClusterIdentifier: aws.String("roles-wh")})
	if err != nil {
		t.Fatalf("DescribeClusters: %v", err)
	}

	got := desc.Clusters[0]
	if r := roleARNs(&got); len(r) != 1 || r[0] != roleA || aws.ToString(got.IamRoles[0].ApplyStatus) != "in-sync" {
		t.Fatalf("created IamRoles = %+v, want [%s] in-sync", got.IamRoles, roleA)
	}

	if aws.ToString(got.DefaultIamRoleArn) != roleA {
		t.Fatalf("DefaultIamRoleArn = %q, want %s", aws.ToString(got.DefaultIamRoleArn), roleA)
	}

	mod, err := client.ModifyClusterIamRoles(ctx, &awsredshift.ModifyClusterIamRolesInput{
		ClusterIdentifier: aws.String("roles-wh"),
		AddIamRoles:       []string{roleB},
		DefaultIamRoleArn: aws.String(roleB),
	})
	if err != nil {
		t.Fatalf("ModifyClusterIamRoles add: %v", err)
	}

	if r := roleARNs(mod.Cluster); len(r) != 2 || aws.ToString(mod.Cluster.DefaultIamRoleArn) != roleB {
		t.Fatalf("after add roles=%v default=%q", r, aws.ToString(mod.Cluster.DefaultIamRoleArn))
	}

	mod, err = client.ModifyClusterIamRoles(ctx, &awsredshift.ModifyClusterIamRolesInput{
		ClusterIdentifier: aws.String("roles-wh"),
		RemoveIamRoles:    []string{roleA},
	})
	if err != nil {
		t.Fatalf("ModifyClusterIamRoles remove: %v", err)
	}

	if r := roleARNs(mod.Cluster); len(r) != 1 || r[0] != roleB {
		t.Fatalf("after remove roles=%v, want [%s]", r, roleB)
	}

	// Removing the default role clears the default.
	mod, err = client.ModifyClusterIamRoles(ctx, &awsredshift.ModifyClusterIamRolesInput{
		ClusterIdentifier: aws.String("roles-wh"),
		RemoveIamRoles:    []string{roleB},
	})
	if err != nil {
		t.Fatalf("ModifyClusterIamRoles remove default: %v", err)
	}

	if len(mod.Cluster.IamRoles) != 0 || aws.ToString(mod.Cluster.DefaultIamRoleArn) != "" {
		t.Fatalf("after removing all roles: %+v default=%q", mod.Cluster.IamRoles, aws.ToString(mod.Cluster.DefaultIamRoleArn))
	}
}

func TestSDKRedshiftClusterIamRolesErrors(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	_, err := client.ModifyClusterIamRoles(ctx, &awsredshift.ModifyClusterIamRolesInput{
		ClusterIdentifier: aws.String("missing"), AddIamRoles: []string{roleA},
	})
	if apiErrorCode(err) != "ClusterNotFound" {
		t.Fatalf("missing cluster error = %v, want ClusterNotFound", err)
	}

	createRolesCluster(t, client, "roles-err", nil)

	_, err = client.ModifyClusterIamRoles(ctx, &awsredshift.ModifyClusterIamRolesInput{
		ClusterIdentifier: aws.String("roles-err"), AddIamRoles: []string{"not-an-arn"},
	})
	if apiErrorCode(err) != "InvalidParameterValue" {
		t.Fatalf("bad ARN error = %v, want InvalidParameterValue", err)
	}

	_, err = client.ModifyClusterIamRoles(ctx, &awsredshift.ModifyClusterIamRolesInput{
		ClusterIdentifier: aws.String("roles-err"), DefaultIamRoleArn: aws.String(roleA),
	})
	if apiErrorCode(err) != "InvalidParameterValue" {
		t.Fatalf("unassociated default error = %v, want InvalidParameterValue", err)
	}

	many := make([]string, 0, 51)
	for i := 0; i < 51; i++ {
		many = append(many, fmt.Sprintf("arn:aws:iam::123456789012:role/r%d", i))
	}

	_, err = client.ModifyClusterIamRoles(ctx, &awsredshift.ModifyClusterIamRolesInput{
		ClusterIdentifier: aws.String("roles-err"), AddIamRoles: many,
	})
	if err == nil || !strings.Contains(err.Error(), "quota") {
		t.Fatalf("51 roles error = %v, want quota error", err)
	}
}

func TestSDKRedshiftModifyClusterPort(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	createRolesCluster(t, client, "port-wh", nil)

	mod, err := client.ModifyCluster(ctx, &awsredshift.ModifyClusterInput{
		ClusterIdentifier: aws.String("port-wh"), Port: aws.Int32(5440),
	})
	if err != nil {
		t.Fatalf("ModifyCluster Port: %v", err)
	}

	if aws.ToInt32(mod.Cluster.Endpoint.Port) != 5440 {
		t.Fatalf("modify response Port = %d, want 5440", aws.ToInt32(mod.Cluster.Endpoint.Port))
	}

	desc, err := client.DescribeClusters(ctx, &awsredshift.DescribeClustersInput{ClusterIdentifier: aws.String("port-wh")})
	if err != nil {
		t.Fatalf("DescribeClusters: %v", err)
	}

	if aws.ToInt32(desc.Clusters[0].Endpoint.Port) != 5440 {
		t.Fatalf("described Port = %d, want 5440", aws.ToInt32(desc.Clusters[0].Endpoint.Port))
	}

	_, err = client.ModifyCluster(ctx, &awsredshift.ModifyClusterInput{
		ClusterIdentifier: aws.String("port-wh"), Port: aws.Int32(80),
	})
	if apiErrorCode(err) != "InvalidParameterValue" {
		t.Fatalf("out-of-range port error = %v, want InvalidParameterValue", err)
	}
}

func TestSDKRedshiftModifyClusterRename(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	createRolesCluster(t, client, "old-wh", func(in *awsredshift.CreateClusterInput) {
		in.Tags = []types.Tag{{Key: aws.String("env"), Value: aws.String("dev")}}
	})
	createRolesCluster(t, client, "taken-wh", nil)

	mod, err := client.ModifyCluster(ctx, &awsredshift.ModifyClusterInput{
		ClusterIdentifier: aws.String("old-wh"), NewClusterIdentifier: aws.String("new-wh"),
	})
	if err != nil {
		t.Fatalf("rename: %v", err)
	}

	if aws.ToString(mod.Cluster.ClusterIdentifier) != "new-wh" ||
		!strings.HasSuffix(aws.ToString(mod.Cluster.ClusterNamespaceArn), "cluster:new-wh") ||
		!strings.HasPrefix(aws.ToString(mod.Cluster.Endpoint.Address), "new-wh.") {
		t.Fatalf("renamed cluster = id %q arn %q endpoint %q", aws.ToString(mod.Cluster.ClusterIdentifier),
			aws.ToString(mod.Cluster.ClusterNamespaceArn), aws.ToString(mod.Cluster.Endpoint.Address))
	}

	if _, err = client.DescribeClusters(ctx, &awsredshift.DescribeClustersInput{
		ClusterIdentifier: aws.String("old-wh"),
	}); apiErrorCode(err) != "ClusterNotFound" {
		t.Fatalf("old identifier lookup error = %v, want ClusterNotFound", err)
	}

	desc, err := client.DescribeClusters(ctx, &awsredshift.DescribeClustersInput{ClusterIdentifier: aws.String("new-wh")})
	if err != nil {
		t.Fatalf("describe new: %v", err)
	}

	if tags := desc.Clusters[0].Tags; len(tags) != 1 || aws.ToString(tags[0].Key) != "env" {
		t.Fatalf("tags after rename = %+v, want env=dev", tags)
	}

	tagged, err := client.DescribeTags(ctx, &awsredshift.DescribeTagsInput{
		ResourceName: mod.Cluster.ClusterNamespaceArn,
	})
	if err != nil || len(tagged.TaggedResources) != 1 {
		t.Fatalf("DescribeTags by new ARN = %v, %v", tagged, err)
	}

	for name, newID := range map[string]string{"taken": "taken-wh", "uppercase": "Bad", "trailing": "bad-", "double": "a--b"} {
		_, err = client.ModifyCluster(ctx, &awsredshift.ModifyClusterInput{
			ClusterIdentifier: aws.String("new-wh"), NewClusterIdentifier: aws.String(newID),
		})
		if err == nil {
			t.Fatalf("%s: rename to %q succeeded, want error", name, newID)
		}

		want := "InvalidParameterValue"
		if name == "taken" {
			want = "ClusterAlreadyExists"
		}

		if apiErrorCode(err) != want {
			t.Fatalf("%s: error = %v, want %s", name, err, want)
		}
	}
}
