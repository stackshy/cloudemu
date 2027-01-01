package eventbridge_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awseb "github.com/aws/aws-sdk-go-v2/service/eventbridge"
	ebtypes "github.com/aws/aws-sdk-go-v2/service/eventbridge/types"
)

// TestSDKPutTargetsRejections checks the error codes a client sees when a target
// Arn is not an ARN and when a rule would get a sixth target.
func TestSDKPutTargetsRejections(t *testing.T) {
	client := newEventBridgeClient(t)
	ctx := context.Background()

	if _, err := client.PutRule(ctx, &awseb.PutRuleInput{
		Name: aws.String("r"), EventPattern: aws.String(`{"source":["app"]}`),
	}); err != nil {
		t.Fatalf("PutRule: %v", err)
	}

	put := func(id, arn string) error {
		_, err := client.PutTargets(ctx, &awseb.PutTargetsInput{
			Rule: aws.String("r"), Targets: []ebtypes.Target{{Id: aws.String(id), Arn: aws.String(arn)}},
		})

		return err
	}

	requireAPIError(t, put("bad", "not-an-arn"), "ValidationException", "")

	const arn = "arn:aws:sqs:us-east-1:000000000000:q"

	for i := 1; i <= 5; i++ {
		if err := put(fmt.Sprintf("t%d", i), arn); err != nil {
			t.Fatalf("PutTargets t%d: %v", i, err)
		}
	}

	requireAPIError(t, put("t6", arn), "LimitExceededException", "")
}
