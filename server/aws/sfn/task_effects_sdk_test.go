package sfn_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awssfn "github.com/aws/aws-sdk-go-v2/service/sfn"
	sfntypes "github.com/aws/aws-sdk-go-v2/service/sfn/types"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
	serverlessdriver "github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// TestSDKTaskSeesEffectsOfEarlierTask checks that the Lambda on a table's
// stream has run when a later state of the same execution reads what it wrote.
func TestSDKTaskSeesEffectsOfEarlierTask(t *testing.T) {
	ctx := context.Background()
	cloud := cloudemu.NewAWS()

	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{SFN: cloud.SFN}))
	t.Cleanup(ts.Close)

	require.NoError(t, cloud.DynamoDB.CreateTable(ctx, dbdriver.TableConfig{Name: "audit", PartitionKey: "pk"}))
	require.NoError(t, cloud.DynamoDB.CreateTable(ctx, dbdriver.TableConfig{
		Name: "orders", PartitionKey: "pk", StreamEnabled: true, StreamViewType: "NEW_IMAGE",
	}))

	orders, err := cloud.DynamoDB.DescribeTable(ctx, "orders")
	require.NoError(t, err)

	_, err = cloud.Lambda.CreateFunction(ctx, serverlessdriver.FunctionConfig{Name: "f", Runtime: "go1.x", Handler: "main"})
	require.NoError(t, err)

	cloud.Lambda.RegisterHandler("f", func(ctx context.Context, _ []byte) ([]byte, error) {
		return nil, cloud.DynamoDB.PutItem(ctx, "audit", map[string]any{"pk": "seen"})
	})

	_, err = cloud.Lambda.CreateEventSourceMapping(ctx, serverlessdriver.EventSourceMappingConfig{
		EventSourceArn: orders.StreamArn, FunctionName: "f", Enabled: true,
	})
	require.NoError(t, err)

	c := awssfn.NewFromConfig(sdkconfig.AWS(ts.URL, "us-east-1", "test", "test", ""))

	sm, err := c.CreateStateMachine(ctx, &awssfn.CreateStateMachineInput{
		Name: aws.String("effects"), Type: sfntypes.StateMachineTypeExpress,
		RoleArn: aws.String("arn:aws:iam::123456789012:role/svc"),
		Definition: aws.String(`{"StartAt":"Put","States":{
			"Put":{"Type":"Task","Resource":"arn:aws:states:::dynamodb:putItem",
				"Parameters":{"TableName":"orders","Item":{"pk":{"S":"o1"}}},"Next":"Get"},
			"Get":{"Type":"Task","Resource":"arn:aws:states:::dynamodb:getItem",
				"Parameters":{"TableName":"audit","Key":{"pk":{"S":"seen"}}},"End":true}}}`),
	})
	require.NoError(t, err)

	out, err := c.StartSyncExecution(ctx, &awssfn.StartSyncExecutionInput{StateMachineArn: sm.StateMachineArn}, syncOpts)
	require.NoError(t, err)
	require.Equal(t, sfntypes.SyncExecutionStatusSucceeded, out.Status)
	require.Contains(t, aws.ToString(out.Output), "seen")
}
