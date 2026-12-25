//go:build unix

package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestCLICost holds the `cloudemu cost` rows.
func TestCLICost(t *testing.T) {
	runServeRows(t, []serveRow{
		{Name: "CL11", Leg: servetest.LegAWS, Run: cliCost},
	})
}

// cliCost is CL11: a running EC2 instance shows as a priced aws/compute
// line of `cloudemu cost`.
func cliCost(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	if _, err := ec2.NewFromConfig(awsConfig(inst, "us-east-1", fakeAWSKey)).RunInstances(ctx, &ec2.RunInstancesInput{
		ImageId: aws.String("ami-12345678"), InstanceType: ec2types.InstanceTypeT3Micro, MinCount: aws.Int32(1), MaxCount: aws.Int32(1),
	}); err != nil {
		return fmt.Errorf("RunInstances: %w", err)
	}

	out, err := cloudemuVerb(ctx, inst, "cost")
	if err != nil {
		return err
	}

	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == "aws/compute" && fields[1] != "$0.00" {
			return nil
		}
	}

	return fmt.Errorf("%w: no priced aws/compute line in cloudemu cost:\n%s", errUnexpected, out)
}
