package ec2_test

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/smithy-go"
)

// TestNetworkInterfaceTags: CreateTags and DeleteTags work on an interface, as
// Terraform needs to change its tags, and DescribeTags lists them.
func TestNetworkInterfaceTags(t *testing.T) {
	ctx := context.Background()
	c := newRoutingEdgeEC2(t)
	_, subnetID := mkVPCSubnet(t, c)

	created, err := c.CreateNetworkInterface(ctx, &ec2.CreateNetworkInterfaceInput{SubnetId: aws.String(subnetID)})
	if err != nil {
		t.Fatalf("CreateNetworkInterface: %v", err)
	}

	id := aws.ToString(created.NetworkInterface.NetworkInterfaceId)
	tags := []ec2types.Tag{{Key: aws.String("Name"), Value: aws.String("app")}}

	if _, err = c.CreateTags(ctx, &ec2.CreateTagsInput{Resources: []string{id}, Tags: tags}); err != nil {
		t.Fatalf("CreateTags: %v", err)
	}

	listed := func() []ec2types.TagDescription {
		t.Helper()

		out, err := c.DescribeTags(ctx, &ec2.DescribeTagsInput{
			Filters: []ec2types.Filter{{Name: aws.String("resource-type"), Values: []string{"network-interface"}}},
		})
		if err != nil {
			t.Fatalf("DescribeTags: %v", err)
		}

		return out.Tags
	}

	if got := listed(); len(got) != 1 || aws.ToString(got[0].ResourceId) != id || aws.ToString(got[0].Value) != "app" {
		t.Errorf("DescribeTags = %+v, want Name=app on %s", got, id)
	}

	if _, err = c.DeleteTags(ctx, &ec2.DeleteTagsInput{Resources: []string{id}, Tags: tags}); err != nil {
		t.Fatalf("DeleteTags: %v", err)
	}

	if got := listed(); len(got) != 0 {
		t.Errorf("DescribeTags after DeleteTags = %+v", got)
	}

	_, err = c.CreateTags(ctx, &ec2.CreateTagsInput{Resources: []string{"eni-00000000"}, Tags: tags})

	var apiErr smithy.APIError
	if !errors.As(err, &apiErr) || apiErr.ErrorCode() != "InvalidNetworkInterfaceID.NotFound" {
		t.Errorf("CreateTags on an unknown interface = %v, want InvalidNetworkInterfaceID.NotFound", err)
	}
}
