package iam_test

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	smithy "github.com/aws/smithy-go"
)

func TestIAMNameValidationErrorCode(t *testing.T) {
	client := newClient(t)
	ctx := context.Background()

	_, userErr := client.CreateUser(ctx, &iam.CreateUserInput{UserName: aws.String("bad name!")})
	_, groupErr := client.CreateGroup(ctx, &iam.CreateGroupInput{GroupName: aws.String("bad group!")})
	_, roleErr := client.CreateRole(ctx, &iam.CreateRoleInput{
		RoleName:                 aws.String("bad role!"),
		AssumeRolePolicyDocument: aws.String(`{"Version":"2012-10-17","Statement":[]}`),
	})

	for op, err := range map[string]error{"CreateUser": userErr, "CreateGroup": groupErr, "CreateRole": roleErr} {
		var apiErr smithy.APIError
		if !errors.As(err, &apiErr) || apiErr.ErrorCode() != "ValidationError" {
			t.Errorf("%s: got error %v, want ValidationError", op, err)
		}
	}
}
