package eventbridgescheduler_test

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awssched "github.com/aws/aws-sdk-go-v2/service/scheduler"
	stypes "github.com/aws/aws-sdk-go-v2/service/scheduler/types"
)

func TestSDKScheduleTimezoneDefaultsToUTC(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)

	for zone, want := range map[string]string{"": "UTC", "Europe/Paris": "Europe/Paris"} {
		in := createScheduleInput("tz", "default")
		if zone != "" {
			in.ScheduleExpressionTimezone = aws.String(zone)
		}

		if _, err := c.CreateSchedule(ctx, in); err != nil {
			t.Fatalf("CreateSchedule: %v", err)
		}

		got, err := c.GetSchedule(ctx, &awssched.GetScheduleInput{Name: in.Name})
		if err != nil {
			t.Fatalf("GetSchedule: %v", err)
		}

		if aws.ToString(got.ScheduleExpressionTimezone) != want {
			t.Errorf("timezone %q reads back as %q, want %q", zone, aws.ToString(got.ScheduleExpressionTimezone), want)
		}

		if _, err := c.DeleteSchedule(ctx, &awssched.DeleteScheduleInput{Name: in.Name}); err != nil {
			t.Fatalf("DeleteSchedule: %v", err)
		}
	}
}

func TestSDKSchedulerRefusesBadInput(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)

	calls := map[string]func() error{
		"expression": func() error {
			in := createScheduleInput("bad", "default")
			in.ScheduleExpression = aws.String("every 5 minutes")
			_, err := c.CreateSchedule(ctx, in)

			return err
		},
		"MaxResults": func() error {
			_, err := c.ListSchedules(ctx, &awssched.ListSchedulesInput{MaxResults: aws.Int32(101)})
			return err
		},
		"NextToken": func() error {
			_, err := c.ListScheduleGroups(ctx, &awssched.ListScheduleGroupsInput{NextToken: aws.String("not a token")})
			return err
		},
	}

	for name, call := range calls {
		var invalid *stypes.ValidationException
		if err := call(); !errors.As(err, &invalid) {
			t.Errorf("bad %s: got %v, want ValidationException", name, err)
		}
	}
}
