package aws_test

import (
	"context"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	logs "github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/aws/aws-sdk-go-v2/service/elasticache"
	ectypes "github.com/aws/aws-sdk-go-v2/service/elasticache/types"
)

func TestCloudWatchLogsRefusals(t *testing.T) {
	row := func(name string, do func(ctx context.Context, c *logs.Client) (any, error)) refusal {
		return refusal{name, func(ctx context.Context, cfg aws.Config) error {
			_, err := do(ctx, logs.NewFromConfig(cfg))

			return err
		}}
	}
	export := func(name string, from, to *int64) refusal {
		return row("export "+name, func(ctx context.Context, c *logs.Client) (any, error) {
			return c.CreateExportTask(ctx, &logs.CreateExportTaskInput{
				LogGroupName: aws.String("g"), Destination: aws.String("b"), From: from, To: to,
			})
		})
	}
	field := func(name string, group, id *string) refusal {
		return row("fields "+name, func(ctx context.Context, c *logs.Client) (any, error) {
			return c.GetLogGroupFields(ctx, &logs.GetLogGroupFieldsInput{LogGroupName: group, LogGroupIdentifier: id})
		})
	}

	checkRefusals(t, "cloudwatchlogs", []refusal{
		export("without from", nil, aws.Int64(1)), export("without to", aws.Int64(0), nil),
		export("no group", aws.Int64(0), aws.Int64(1)), export("negative", aws.Int64(-1), aws.Int64(1)),
		row("export tasks", func(ctx context.Context, c *logs.Client) (any, error) {
			return c.DescribeExportTasks(ctx, &logs.DescribeExportTasksInput{Limit: aws.Int32(51)})
		}),
		row("queries", func(ctx context.Context, c *logs.Client) (any, error) {
			return c.DescribeQueries(ctx, &logs.DescribeQueriesInput{MaxResults: aws.Int32(1001)})
		}),
		row("log groups", func(ctx context.Context, c *logs.Client) (any, error) {
			return c.ListLogGroups(ctx, &logs.ListLogGroupsInput{Limit: aws.Int32(-1)})
		}),
		row("metric filters", func(ctx context.Context, c *logs.Client) (any, error) {
			return c.DescribeMetricFilters(ctx, &logs.DescribeMetricFiltersInput{Limit: aws.Int32(51)})
		}),
		row("metric transformations", func(ctx context.Context, c *logs.Client) (any, error) {
			return c.PutMetricFilter(ctx, &logs.PutMetricFilterInput{LogGroupName: aws.String("g"), FilterName: aws.String("f")})
		}),
		row("streams and prefix", func(ctx context.Context, c *logs.Client) (any, error) {
			return c.FilterLogEvents(ctx, &logs.FilterLogEventsInput{
				LogGroupName: aws.String("g"), LogStreamNames: []string{"a"}, LogStreamNamePrefix: aws.String("b"),
			})
		}),
		field("none", nil, nil), field("both", aws.String("g"), aws.String("g")),
	})
}

func TestElastiCacheRefusals(t *testing.T) {
	events := func(name string, in *elasticache.DescribeEventsInput) refusal {
		return refusal{"events " + name, func(ctx context.Context, cfg aws.Config) error {
			_, err := elasticache.NewFromConfig(cfg).DescribeEvents(ctx, in)

			return err
		}}
	}
	at := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)

	checkRefusals(t, "elasticache", []refusal{
		events("source", &elasticache.DescribeEventsInput{SourceType: ectypes.SourceType("disk")}),
		events("times", &elasticache.DescribeEventsInput{StartTime: aws.Time(at), EndTime: aws.Time(at.Add(-time.Hour))}),
		events("duration", &elasticache.DescribeEventsInput{Duration: aws.Int32(20161)}),
		{"failover", func(ctx context.Context, cfg aws.Config) error {
			_, err := elasticache.NewFromConfig(cfg).TestFailover(ctx, &elasticache.TestFailoverInput{ReplicationGroupId: aws.String("none")})

			return err
		}},
	})
}
