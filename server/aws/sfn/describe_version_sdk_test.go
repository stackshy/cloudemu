package sfn_test

import (
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awssfn "github.com/aws/aws-sdk-go-v2/service/sfn"
	sfntypes "github.com/aws/aws-sdk-go-v2/service/sfn/types"
)

func TestSDKDescribeStateMachineVersion(t *testing.T) {
	c := newSFNClient(t)

	sm, err := c.CreateStateMachine(t.Context(), &awssfn.CreateStateMachineInput{
		Name: aws.String("versioned"), Definition: aws.String(definition), RoleArn: aws.String("arn:aws:iam::123456789012:role/svc"),
		Publish: true, VersionDescription: aws.String("first"),
	})
	if err != nil {
		t.Fatalf("CreateStateMachine: %v", err)
	}

	out, err := c.DescribeStateMachine(t.Context(), &awssfn.DescribeStateMachineInput{StateMachineArn: sm.StateMachineVersionArn})
	if err != nil {
		t.Fatalf("DescribeStateMachine of a version: %v", err)
	}

	if aws.ToString(out.StateMachineArn) != aws.ToString(sm.StateMachineVersionArn) || aws.ToString(out.Definition) != definition {
		t.Fatalf("version = %s %s", aws.ToString(out.StateMachineArn), aws.ToString(out.Definition))
	}

	var missing *sfntypes.StateMachineDoesNotExist

	_, err = c.DescribeStateMachine(t.Context(), &awssfn.DescribeStateMachineInput{StateMachineArn: aws.String(aws.ToString(sm.StateMachineArn) + ":9")})
	if !errors.As(err, &missing) {
		t.Fatalf("a version nobody published: %v, want StateMachineDoesNotExist", err)
	}
}
