package ec2_test

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
)

// TestRunInstancesDisableAPITermination: RunInstances takes the flag from the
// request or from the launch template, and the instance cannot be terminated.
func TestRunInstancesDisableAPITermination(t *testing.T) {
	ctx := t.Context()
	client := newEC2(t)

	if _, err := client.CreateLaunchTemplate(ctx, &ec2.CreateLaunchTemplateInput{
		LaunchTemplateName: aws.String("protected"),
		LaunchTemplateData: &ec2types.RequestLaunchTemplateData{
			ImageId: aws.String("ami-123"), DisableApiTermination: aws.Bool(true),
		},
	}); err != nil {
		t.Fatalf("CreateLaunchTemplate: %v", err)
	}

	template := &ec2types.LaunchTemplateSpecification{LaunchTemplateName: aws.String("protected")}

	for name, tc := range map[string]struct {
		in        ec2.RunInstancesInput
		protected bool
	}{
		"request":          {ec2.RunInstancesInput{ImageId: aws.String("ami-123"), DisableApiTermination: aws.Bool(true)}, true},
		"template":         {ec2.RunInstancesInput{LaunchTemplate: template}, true},
		"off in a request": {ec2.RunInstancesInput{LaunchTemplate: template, DisableApiTermination: aws.Bool(false)}, false},
		"default":          {ec2.RunInstancesInput{ImageId: aws.String("ami-123")}, false},
	} {
		tc.in.MinCount, tc.in.MaxCount = aws.Int32(1), aws.Int32(1)

		run, err := client.RunInstances(ctx, &tc.in)
		if err != nil {
			t.Fatalf("%s: RunInstances: %v", name, err)
		}

		id := aws.ToString(run.Instances[0].InstanceId)

		attr, err := client.DescribeInstanceAttribute(ctx, &ec2.DescribeInstanceAttributeInput{
			InstanceId: aws.String(id), Attribute: ec2types.InstanceAttributeNameDisableApiTermination,
		})
		if err != nil {
			t.Fatalf("%s: DescribeInstanceAttribute: %v", name, err)
		}

		if got := aws.ToBool(attr.DisableApiTermination.Value); got != tc.protected {
			t.Errorf("%s: disableApiTermination = %v, want %v", name, got, tc.protected)
		}

		want := ""
		if tc.protected {
			want = "OperationNotPermitted"
		}

		_, err = client.TerminateInstances(ctx, &ec2.TerminateInstancesInput{InstanceIds: []string{id}})
		if got := apiErrorCode(err); got != want {
			t.Errorf("%s: TerminateInstances error code %q, want %q (%v)", name, got, want, err)
		}
	}
}
