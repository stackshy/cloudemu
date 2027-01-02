package aws

import (
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	cfn "github.com/stackshy/cloudemu/v2/services/cloudformation"
)

func TestCFNGeneratedFunctionNameFitsLambdaLimit(t *testing.T) {
	p := New()
	longStack := "my-really-long-application-stack-name-for-the-orders-service-prod"
	longLogical := "OrdersProcessingFunctionForTheBillingPipeline"

	res, err := (lambdaFunctionProvisioner{p.Lambda.Mock}).Create(t.Context(), cfn.ResourceRequest{
		LogicalID: longLogical, Type: "AWS::Lambda::Function", StackName: longStack,
		Properties: map[string]any{"Runtime": "python3.12", "Handler": "i.h"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	if len(res.PhysicalID) != 64 || !strings.HasPrefix(res.PhysicalID, longStack[:10]) {
		t.Fatalf("generated name = %q, want a 64-character name beginning with the stack", res.PhysicalID)
	}
}

func TestCFNInvalidExplicitFunctionName(t *testing.T) {
	p := New()
	_, err := (lambdaFunctionProvisioner{p.Lambda.Mock}).Create(t.Context(), cfn.ResourceRequest{
		LogicalID: "Function", Type: "AWS::Lambda::Function", StackName: "app",
		Properties: map[string]any{"FunctionName": "bad name", "Runtime": "python3.12", "Handler": "i.h"},
	})
	if !cerrors.IsInvalidArgument(err) || cerrors.ReasonOf(err) != "ValidationException" {
		t.Fatalf("Create with invalid explicit name = %v, want ValidationException", err)
	}
}
