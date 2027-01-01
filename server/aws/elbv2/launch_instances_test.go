package elbv2_test

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	elb "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

// launchInstances starts n running EC2 instances on the server behind client
// and returns their ids. RegisterTargets only accepts real, running instances.
func launchInstances(t *testing.T, client *elb.Client, n int) []string {
	t.Helper()

	opts := client.Options()
	ec2Client := ec2.New(ec2.Options{
		Region:       opts.Region,
		BaseEndpoint: opts.BaseEndpoint,
		Credentials:  sdkconfig.AWS("", "", "test", "test", "").Credentials,
	})

	out, err := ec2Client.RunInstances(context.Background(), &ec2.RunInstancesInput{
		ImageId:      aws.String("ami-12345678"),
		InstanceType: "t2.micro",
		MinCount:     aws.Int32(int32(n)),
		MaxCount:     aws.Int32(int32(n)),
	})
	if err != nil {
		t.Fatalf("RunInstances: %v", err)
	}

	ids := make([]string, 0, len(out.Instances))
	for i := range out.Instances {
		ids = append(ids, aws.ToString(out.Instances[i].InstanceId))
	}

	return ids
}
