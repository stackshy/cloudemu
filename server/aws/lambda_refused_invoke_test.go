package aws

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	lambdasdk "github.com/aws/aws-sdk-go-v2/service/lambda"
	"github.com/aws/smithy-go"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

// TestLambdaRefusedInvokeAnswer: an Invoke that neither IAM nor the function's
// resource policy allows is refused on the real route like any other Lambda
// call: a 403, AccessDeniedException in X-Amzn-Errortype and the message in the
// body.
func TestLambdaRefusedInvokeAnswer(t *testing.T) {
	ts, cloud := matrixServer(t, nil)
	newFunction(t, cloud, "refused", nil)

	caller := userWithPolicy(t, cloud, "refused-caller", allow("dynamodb:ListTables"))
	c := lambdasdk.NewFromConfig(sdkconfig.AWS(ts.URL, "us-east-1", caller.AccessKeyID, caller.SecretAccessKey, caller.SessionToken))

	_, err := c.Invoke(t.Context(), &lambdasdk.InvokeInput{FunctionName: awssdk.String("refused")})

	var (
		api  smithy.APIError
		resp *awshttp.ResponseError
	)

	if !errors.As(err, &api) || !errors.As(err, &resp) {
		t.Fatalf("Invoke = %v, want an API error", err)
	}

	if api.ErrorCode() != "AccessDeniedException" || !strings.Contains(api.ErrorMessage(), "lambda:InvokeFunction") {
		t.Errorf("error = %s: %s", api.ErrorCode(), api.ErrorMessage())
	}

	if got := resp.Response.Header.Get("X-Amzn-Errortype"); resp.HTTPStatusCode() != http.StatusForbidden || got != "AccessDeniedException" {
		t.Errorf("status %d, X-Amzn-Errortype %q", resp.HTTPStatusCode(), got)
	}

	status, body := doSigned(t, ts, caller, invokeReq("refused"))

	var out map[string]string
	if err := json.Unmarshal([]byte(body), &out); err != nil || status != http.StatusForbidden || out["message"] != api.ErrorMessage() {
		t.Errorf("body = %d %s (%v), want the message %q", status, body, err, api.ErrorMessage())
	}
}
