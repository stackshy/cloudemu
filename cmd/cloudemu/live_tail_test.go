//go:build unix

package main

import (
	"context"
	"errors"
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

// liveTailQuota is how many Live Tail sessions one account may have open.
const liveTailQuota = 15

// TestServeLiveTail holds the CloudWatch Logs Live Tail rows: a session is
// background work of the state it reads.
func TestServeLiveTail(t *testing.T) {
	runServeRows(t, []serveRow{
		{
			Name: "serve/live-tail-ends-on-reset", Leg: servetest.LegAWS,
			Run: serveLiveTailEndsOnReset,
		},
		{
			Name: "serve/live-tail-ends-on-shutdown", Leg: servetest.LegAWS,
			Opts: []servetest.Option{servetest.WithFlags("--shutdown-timeout", liveTailShutdownTimeout.String())},
			Run:  serveLiveTailEndsOnShutdown,
		},
		{
			Name: "serve/live-tail-quota", Leg: servetest.LegAWS,
			Run: serveLiveTailQuota,
		},
	})
}

// liveTailShutdownTimeout is the --shutdown-timeout of the shutdown row. It is
// longer than liveTailEndWait, so a session that only ends when serve gives up
// on it fails the row.
const liveTailShutdownTimeout = 8 * time.Second

// serveLiveTailEndsOnReset is W09: an open aws-sdk-go-v2 StartLiveTail stream
// ends within 2 s of /_cloudemu/reset, since the log group it tails is gone.
func serveLiveTailEndsOnReset(t *testing.T, inst *servetest.Instance) error {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	logs := awsLiveTailLogs(inst)

	arn, err := liveTailGroup(ctx, logs)
	if err != nil {
		return err
	}

	stream, err := openLiveTail(ctx, logs, arn)
	if err != nil {
		return err
	}

	defer stream.Close()

	if err := inst.Admin().Reset(ctx); err != nil {
		return fmt.Errorf("reset: %w", err)
	}

	select {
	case <-streamEnd(stream):
		return nil
	case <-time.After(liveTailEndWait):
		return fmt.Errorf("%w: Live Tail session open after reset: the stream did not end within %v", errUnexpected, liveTailEndWait)
	}
}

// serveLiveTailEndsOnShutdown is W09: an open stream ends within 2 s of a
// graceful stop and serve exits 0, well before --shutdown-timeout.
func serveLiveTailEndsOnShutdown(t *testing.T, inst *servetest.Instance) error {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	logs := awsLiveTailLogs(inst)

	arn, err := liveTailGroup(ctx, logs)
	if err != nil {
		return err
	}

	stream, err := openLiveTail(ctx, logs, arn)
	if err != nil {
		return err
	}

	defer stream.Close()

	ended := streamEnd(stream)
	start := time.Now()

	if exit := inst.Stop(servetest.StopGraceful); exit.Code != 0 {
		return fmt.Errorf("%w: serve exited %d after SIGTERM with a Live Tail session open", errUnexpected, exit.Code)
	}

	if took := (<-ended).Sub(start); took > liveTailEndWait {
		return fmt.Errorf("%w: the Live Tail stream ended %v after SIGTERM, want at most %v", errUnexpected, took, liveTailEndWait)
	}

	return nil
}

// serveLiveTailQuota is W09: with 15 sessions open the next StartLiveTail
// answers LimitExceededException, and a session that ends makes room for one.
func serveLiveTailQuota(t *testing.T, inst *servetest.Instance) error {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	logs := awsLiveTailLogs(inst)

	arn, err := liveTailGroup(ctx, logs)
	if err != nil {
		return err
	}

	streams := make([]*cwl.StartLiveTailEventStream, liveTailQuota)

	for i := range streams {
		if streams[i], err = openLiveTail(ctx, logs, arn); err != nil {
			return fmt.Errorf("session %d: %w", i+1, err)
		}

		defer streams[i].Close()
	}

	var limit *cwltypes.LimitExceededException
	if extra, err := openLiveTail(ctx, logs, arn); !errors.As(err, &limit) {
		if err == nil {
			_ = extra.Close()
		}

		return fmt.Errorf("%w: session %d: %v, want LimitExceededException", errUnexpected, liveTailQuota+1, err)
	}

	_ = streams[0].Close()

	// serve sees the hang-up when it writes the next one-second update.
	for deadline := time.Now().Add(liveTailRoomWait); ; time.Sleep(100 * time.Millisecond) {
		again, err := openLiveTail(ctx, logs, arn)
		if err == nil {
			return again.Close()
		}

		if !errors.As(err, &limit) || time.Now().After(deadline) {
			return fmt.Errorf("%w: a session after one of %d ended: %v", errUnexpected, liveTailQuota, err)
		}
	}
}

// liveTailRoomWait is how long the quota row waits for an ended session to
// make room for a new one.
const liveTailRoomWait = 5 * time.Second

// liveTailGroup creates the log group the rows tail and returns its ARN.
func liveTailGroup(ctx context.Context, logs *cwl.Client) (string, error) {
	if _, err := logs.CreateLogGroup(ctx, &cwl.CreateLogGroupInput{LogGroupName: aws.String("/w09/app")}); err != nil {
		return "", fmt.Errorf("CreateLogGroup: %w", err)
	}

	groups, err := logs.DescribeLogGroups(ctx, &cwl.DescribeLogGroupsInput{LogGroupNamePrefix: aws.String("/w09/app")})
	if err != nil {
		return "", fmt.Errorf("DescribeLogGroups: %w", err)
	}

	if len(groups.LogGroups) != 1 {
		return "", fmt.Errorf("%w: DescribeLogGroups returned %d groups, want 1", errUnexpected, len(groups.LogGroups))
	}

	return aws.ToString(groups.LogGroups[0].LogGroupArn), nil
}

// openLiveTail starts a session on the group and reads its sessionStart event.
func openLiveTail(ctx context.Context, logs *cwl.Client, arn string) (*cwl.StartLiveTailEventStream, error) {
	out, err := logs.StartLiveTail(ctx, &cwl.StartLiveTailInput{LogGroupIdentifiers: []string{arn}})
	if err != nil {
		return nil, fmt.Errorf("StartLiveTail: %w", err)
	}

	stream := out.GetStream()

	if _, ok := (<-stream.Events()).(*cwltypes.StartLiveTailResponseStreamMemberSessionStart); !ok {
		_ = stream.Close()

		return nil, fmt.Errorf("%w: the first Live Tail event is not sessionStart", errUnexpected)
	}

	return stream, nil
}

// streamEnd reads stream to its end and then sends when it ended.
func streamEnd(stream *cwl.StartLiveTailEventStream) <-chan time.Time {
	ended := make(chan time.Time, 1)

	go func() {
		for range stream.Events() { //nolint:revive // the updates do not matter, only that they stop
		}

		ended <- time.Now()
	}()

	return ended
}

// awsLiveTailLogs is a CloudWatch Logs client for the AWS listener. It turns
// off the stream- host prefix, the documented way to reach a 127.0.0.1
// endpoint from aws-sdk-go-v2.
func awsLiveTailLogs(inst *servetest.Instance) *cwl.Client {
	return cwl.NewFromConfig(sdkconfig.AWS(inst.URL[servetest.AWS], "us-east-1", "test", "test", ""), func(o *cwl.Options) {
		o.APIOptions = append(o.APIOptions, noHostPrefix)
	})
}
