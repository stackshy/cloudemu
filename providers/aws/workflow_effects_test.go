package aws_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/providers/aws"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
	serverlessdriver "github.com/stackshy/cloudemu/v2/services/serverless/driver"
	sfndriver "github.com/stackshy/cloudemu/v2/services/sfn/driver"
)

// newStreamedOrders returns a cloud where a Lambda on the stream of the table
// orders writes the item "seen" into the table audit.
func newStreamedOrders(t *testing.T) *aws.Provider {
	t.Helper()

	ctx := context.Background()
	p := aws.New()

	for _, cfg := range []dbdriver.TableConfig{
		{Name: "orders", PartitionKey: "pk", StreamEnabled: true, StreamViewType: "NEW_AND_OLD_IMAGES"},
		{Name: "audit", PartitionKey: "pk"},
	} {
		if err := p.DynamoDB.CreateTable(ctx, cfg); err != nil {
			t.Fatal(err)
		}
	}

	orders, err := p.DynamoDB.DescribeTable(ctx, "orders")
	if err != nil {
		t.Fatal(err)
	}

	addHandler(t, p, "onorder", func(ctx context.Context, _ []byte) ([]byte, error) {
		return nil, p.DynamoDB.PutItem(ctx, "audit", map[string]any{"pk": "seen"})
	})

	if _, err = p.Lambda.CreateEventSourceMapping(ctx, serverlessdriver.EventSourceMappingConfig{
		EventSourceArn: orders.StreamArn, FunctionName: "onorder", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}

	return p
}

func addHandler(t *testing.T, p *aws.Provider, name string, h serverlessdriver.HandlerFunc) {
	t.Helper()

	if _, err := p.Lambda.CreateFunction(context.Background(), serverlessdriver.FunctionConfig{
		Name: name, Runtime: "go1.x", Handler: "main",
	}); err != nil {
		t.Fatal(err)
	}

	p.Lambda.RegisterHandler(name, h)
}

func TestWorkflowTaskSeesEffectsOfEarlierTask(t *testing.T) {
	const definition = `{"StartAt":"Put","States":{
	"Put":{"Type":"Task","Resource":"arn:aws:states:::dynamodb:putItem",
		"Parameters":{"TableName":"orders","Item":{"pk":{"S":"o1"}}},"Next":"Wait"},
	"Wait":{"Type":"Wait","Seconds":60,"Next":"Get"},
	"Get":{"Type":"Task","Resource":"arn:aws:states:::dynamodb:getItem",
		"Parameters":{"TableName":"audit","Key":{"pk":{"S":"seen"}}},"End":true}}}`

	for _, typ := range []string{"EXPRESS", "STANDARD"} {
		t.Run(typ, func(t *testing.T) {
			ctx := context.Background()
			p := newStreamedOrders(t)

			arn, _, _, err := p.SFN.CreateStateMachine(ctx, sfndriver.CreateStateMachineInput{
				Name: "sm", Type: typ, Definition: definition, RoleArn: "arn:aws:iam::123456789012:role/sfn",
			})
			if err != nil {
				t.Fatal(err)
			}

			start := p.SFN.StartExecution
			if typ == "EXPRESS" {
				start = p.SFN.StartSyncExecution
			}

			ex, err := start(ctx, sfndriver.StartExecutionInput{StateMachineArn: arn, Input: "{}"})
			if err != nil {
				t.Fatal(err)
			}

			if !strings.Contains(ex.Output, "seen") {
				t.Errorf("%s %s: the stream Lambda of putItem has not run 60 s later", ex.Status, ex.Output)
			}
		})
	}
}

func TestLambdaHandlerSeesEffectsOfItsWrite(t *testing.T) {
	ctx := context.Background()
	p := newStreamedOrders(t)

	var found bool

	addHandler(t, p, "api", func(ctx context.Context, _ []byte) ([]byte, error) {
		if err := p.DynamoDB.PutItem(ctx, "orders", map[string]any{"pk": "o2"}); err != nil {
			return nil, err
		}

		item, err := p.DynamoDB.GetItem(ctx, "audit", map[string]any{"pk": "seen"})
		found = item != nil

		return nil, err
	})

	out, err := p.Lambda.Invoke(ctx, serverlessdriver.InvokeInput{FunctionName: "api", Payload: []byte("{}")})
	if err != nil || out.Error != "" {
		t.Fatal(err, out)
	}

	if !found {
		t.Error("the handler never sees what the stream Lambda of its own write did")
	}
}
