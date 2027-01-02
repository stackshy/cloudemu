package lambda_test

import (
	"context"
	"strings"
	"testing"
)

func TestSDKCreateFunctionNameValidation(t *testing.T) {
	tests := []struct {
		name     string
		function string
		wantCode string
	}{
		{name: "space", function: "bad name", wantCode: "ValidationException"},
		{name: "dot", function: "bad.name", wantCode: "ValidationException"},
		{name: "over 64 characters", function: strings.Repeat("a", 65), wantCode: "ValidationException"},
		{name: "exactly 64 characters", function: strings.Repeat("a", 64)},
		{name: "hyphen and underscore", function: "My_func-1"},
		{name: "full ARN of this account", function: "arn:aws:lambda:us-east-1:000000000000:function:from-arn"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			client, _ := newSDKClient(t)

			_, err := client.CreateFunction(context.Background(), createInput(tc.function, validRoleARN, nil))
			if tc.wantCode == "" {
				if err != nil {
					t.Fatalf("CreateFunction(%q): %v", tc.function, err)
				}

				return
			}

			requireLambdaErrCode(t, err, tc.wantCode)
		})
	}
}
