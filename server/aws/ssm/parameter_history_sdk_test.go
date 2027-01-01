package ssm_test

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsssm "github.com/aws/aws-sdk-go-v2/service/ssm"
	ssmtypes "github.com/aws/aws-sdk-go-v2/service/ssm/types"
)

func TestSDKParameterHistoryDescriptions(t *testing.T) {
	c := newSSMClient(t)
	name := aws.String("/history")

	for _, description := range []string{"first", "second"} {
		if _, err := c.PutParameter(t.Context(), &awsssm.PutParameterInput{
			Name: name, Value: aws.String("v"), Type: ssmtypes.ParameterTypeString, Description: aws.String(description), Overwrite: aws.Bool(true),
		}); err != nil {
			t.Fatalf("PutParameter: %v", err)
		}
	}

	out, err := c.GetParameterHistory(t.Context(), &awsssm.GetParameterHistoryInput{Name: name})
	if err != nil || len(out.Parameters) != 2 {
		t.Fatalf("GetParameterHistory: %+v, %v; want two versions", out, err)
	}

	for i, want := range []string{"first", "second"} {
		if got := aws.ToString(out.Parameters[i].Description); got != want {
			t.Errorf("version %d: description %q, want %q", i+1, got, want)
		}
	}
}
