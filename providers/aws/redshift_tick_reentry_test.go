package aws_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/aws"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	snsdriver "github.com/stackshy/cloudemu/v2/services/notification/driver"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	sdriver "github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// TestRedshiftTickHandlerReadsClusterWithoutDeadlock runs a scheduled pause
// with Tick, as a Go program does. The pause sets off an alarm on the
// cluster's CPUUtilization, whose SNS topic invokes a Lambda function that
// reads Redshift. The metric must not be published while Redshift's lock is
// held, or that read waits forever.
func TestRedshiftTickHandlerReadsClusterWithoutDeadlock(t *testing.T) {
	ctx := context.Background()
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 9, 0, 0, 0, time.UTC))
	p := aws.New(config.WithClock(fc))

	check := func(what string, err error) {
		t.Helper()

		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}

	_, err := p.Redshift.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "wh"})
	check("CreateCluster", err)

	schedule, role := "at(2025-01-01T10:00:00)", "arn:aws:iam::123456789012:role/scheduler"
	_, err = p.Redshift.CreateScheduledAction(ctx, "stop", rdbdriver.RedshiftScheduledActionInput{
		Schedule: &schedule, IAMRole: &role,
		Targets: []rdbdriver.RedshiftTargetAction{{Type: rdbdriver.RedshiftTargetPauseCluster, ClusterID: "wh"}},
	})
	check("CreateScheduledAction", err)

	fn, err := p.Lambda.CreateFunction(ctx, sdriver.FunctionConfig{Name: "on-idle"})
	check("CreateFunction", err)

	states := make(chan string, 1)

	p.Lambda.RegisterHandler("on-idle", func(hctx context.Context, _ []byte) ([]byte, error) {
		clusters, err := p.Redshift.DescribeClusters(hctx, []string{"wh"})
		if err != nil {
			return nil, err
		}

		select {
		case states <- clusters[0].State:
		default:
		}

		return nil, nil
	})

	topic, err := p.SNS.CreateTopic(ctx, snsdriver.TopicConfig{Name: "idle"})
	check("CreateTopic", err)

	_, err = p.SNS.Subscribe(ctx, snsdriver.SubscriptionConfig{TopicID: topic.Name, Protocol: "lambda", Endpoint: fn.ARN})
	check("Subscribe", err)

	check("CreateAlarm", p.CloudWatch.CreateAlarm(ctx, mondriver.AlarmConfig{
		Name: "idle", Namespace: "AWS/Redshift", MetricName: "CPUUtilization",
		Dimensions:         map[string]string{"ClusterIdentifier": "wh"},
		ComparisonOperator: "LessThanThreshold", Threshold: 1, ThresholdSet: true,
		Period: 60, EvaluationPeriods: 1, Stat: "Average", AlarmActions: []string{topic.ResourceID},
	}))

	fc.Advance(time.Hour)

	done := make(chan error, 1)

	go func() {
		if !p.Redshift.Tick(ctx, fc.Now()) {
			done <- errors.New("no scheduled action ran")
			return
		}

		_, err := p.Redshift.DescribeClusters(ctx, []string{"wh"})
		done <- err
	}()

	select {
	case err := <-done:
		check("Tick", err)
	case <-time.After(reentryTimeout):
		t.Fatal("Tick deadlocked: it published a metric while it held Redshift's lock")
	}

	select {
	case state := <-states:
		if state != "paused" {
			t.Fatalf("the function saw state %q, want paused", state)
		}
	default:
		t.Fatal("the alarm never reached the function")
	}
}
