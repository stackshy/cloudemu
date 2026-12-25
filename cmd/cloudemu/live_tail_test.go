//go:build unix

package main

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	cwl "github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	cwltypes "github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs/types"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// liveTailEndWait is how long an open Live Tail stream may stay open after
// the state it reads is reset.
const liveTailEndWait = 2 * time.Second

// TestServeLiveTail holds the CloudWatch Logs Live Tail rows: a session is
// background work of the state it reads.
func TestServeLiveTail(t *testing.T) {
	runServeRows(t, []serveRow{
		{
			Name: "serve/live-tail-ends-on-reset", Leg: servetest.LegAWS,
			Gap: &servetest.Gap{Issues: []string{"I1"}, Symptom: "session open after reset"},
			Run: serveLiveTailEndsOnReset,
		},
	})
}

// serveLiveTailEndsOnReset is W09: an open aws-sdk-go-v2 StartLiveTail stream
// ends within 2 s of /_cloudemu/reset, since the log group it tails is gone.
func serveLiveTailEndsOnReset(t *testing.T, inst *servetest.Instance) error {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	logs := awsLiveTailLogs(inst)

	if _, err := logs.CreateLogGroup(ctx, &cwl.CreateLogGroupInput{LogGroupName: aws.String("/w09/app")}); err != nil {
		return fmt.Errorf("CreateLogGroup: %w", err)
	}

	groups, err := logs.DescribeLogGroups(ctx, &cwl.DescribeLogGroupsInput{LogGroupNamePrefix: aws.String("/w09/app")})
	if err != nil || len(groups.LogGroups) != 1 {
		return fmt.Errorf("DescribeLogGroups: %v %+v", err, groups)
	}

	out, err := logs.StartLiveTail(ctx, &cwl.StartLiveTailInput{LogGroupIdentifiers: []string{aws.ToString(groups.LogGroups[0].LogGroupArn)}})
	if err != nil {
		return fmt.Errorf("StartLiveTail: %w", err)
	}

	stream := out.GetStream()
	defer stream.Close()

	events := stream.Events()

	if _, ok := (<-events).(*cwltypes.StartLiveTailResponseStreamMemberSessionStart); !ok {
		return fmt.Errorf("%w: the first Live Tail event is not sessionStart", errUnexpected)
	}

	if err := inst.Admin().Reset(ctx); err != nil {
		return fmt.Errorf("reset: %w", err)
	}

	timeout := time.After(liveTailEndWait)

	for {
		select {
		case _, ok := <-events:
			if !ok {
				return nil
			}
		case <-timeout:
			return fmt.Errorf("%w: Live Tail session open after reset: the stream did not end within %v", errUnexpected, liveTailEndWait)
		}
	}
}

// awsLiveTailLogs is a CloudWatch Logs client for the AWS listener. It turns
// off the stream- host prefix, the documented way to reach a 127.0.0.1
// endpoint from aws-sdk-go-v2.
func awsLiveTailLogs(inst *servetest.Instance) *cwl.Client {
	return cwl.NewFromConfig(sdkconfig.AWS(inst.URL[servetest.AWS], "us-east-1", "test", "test", ""), func(o *cwl.Options) {
		o.APIOptions = append(o.APIOptions, noHostPrefix)
	})
}
