package aws_test

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/eventbridge"
)

func TestEventBridgeRefusals(t *testing.T) {
	row := func(name string, in eventbridge.PutRuleInput) refusal {
		return refusal{name, func(ctx context.Context, cfg aws.Config) error {
			_, err := eventbridge.NewFromConfig(cfg).PutRule(ctx, &in)

			return err
		}}
	}
	name, good := aws.String("r"), aws.String(`{"source":["my.app"]}`)

	checkRefusals(t, "eventbridge", []refusal{
		row("no trigger", eventbridge.PutRuleInput{Name: name}),
		row("no trigger, no bus", eventbridge.PutRuleInput{Name: name, EventBusName: aws.String("none")}),
		row("leaf is no list", eventbridge.PutRuleInput{Name: name, EventPattern: aws.String(`{"source":"my.app"}`)}),
		row("not JSON", eventbridge.PutRuleInput{Name: name, EventPattern: aws.String("{")}),
		row("bad pattern and schedule", eventbridge.PutRuleInput{
			Name: name, EventPattern: aws.String("{"), ScheduleExpression: aws.String("every day"),
		}),
		row("schedule", eventbridge.PutRuleInput{Name: name, ScheduleExpression: aws.String("every day")}),
		row("no bus", eventbridge.PutRuleInput{Name: name, EventPattern: good, EventBusName: aws.String("none")}),
	})
}
