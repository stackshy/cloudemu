package mwaa_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsmwaa "github.com/aws/aws-sdk-go-v2/service/mwaa"
	mwtypes "github.com/aws/aws-sdk-go-v2/service/mwaa/types"

	"github.com/stackshy/cloudemu/v2"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

func TestSDKCreateEnvironmentValidation(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)

	noSubnets := createInput("no-subnets")
	noSubnets.NetworkConfiguration.SubnetIds = nil

	emptyRole := createInput("empty-role")
	emptyRole.ExecutionRoleArn = aws.String("")

	for label, in := range map[string]*awsmwaa.CreateEnvironmentInput{
		"blank name":  createInput(" "),
		"digit first": createInput("1abc"),
		"81 letters":  createInput(strings.Repeat("a", 81)),
		"no subnets":  noSubnets,
		"empty role":  emptyRole,
	} {
		_, err := c.CreateEnvironment(ctx, in)

		var ve *mwtypes.ValidationException
		if !errors.As(err, &ve) {
			t.Errorf("%s: got %v, want ValidationException", label, err)
		}
	}

	longest := strings.Repeat("a", 80)
	if _, err := c.CreateEnvironment(ctx, createInput(longest)); err != nil {
		t.Fatalf("80 letters: %v", err)
	}

	list, err := c.ListEnvironments(ctx, &awsmwaa.ListEnvironmentsInput{})
	if err != nil {
		t.Fatalf("ListEnvironments: %v", err)
	}

	if len(list.Environments) != 1 || list.Environments[0] != longest {
		t.Fatalf("Environments = %v, want only the 80-letter name", list.Environments)
	}
}

// The SDK refuses missing members itself, so this one is sent raw.
func TestCreateEnvironmentEmptyBody(t *testing.T) {
	srv := awsserver.New(awsserver.Drivers{MWAA: cloudemu.NewAWS().MWAA})

	for _, body := range []string{"", "{}"} {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/environments/env", strings.NewReader(body)))

		if w.Code != http.StatusBadRequest || w.Header().Get("X-Amzn-Errortype") != "ValidationException" {
			t.Errorf("body %q: got %d %s, want 400 ValidationException", body, w.Code, w.Header().Get("X-Amzn-Errortype"))
		}
	}
}

// The worker limits are checked by the server, so the SDK sees the refusal as
// the modeled ValidationException, a refused create stores nothing, and a
// refused update leaves the environment as it was.
func TestSDKWorkerLimitsValidation(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)

	above := createInput("above")
	above.MinWorkers = aws.Int32(9)
	above.MaxWorkers = aws.Int32(2)

	_, err := c.CreateEnvironment(ctx, above)

	var ve *mwtypes.ValidationException
	if !errors.As(err, &ve) {
		t.Fatalf("create 9/2: got %v, want ValidationException", err)
	}

	list, err := c.ListEnvironments(ctx, &awsmwaa.ListEnvironmentsInput{})
	if err != nil {
		t.Fatalf("ListEnvironments: %v", err)
	}

	if len(list.Environments) != 0 {
		t.Fatalf("refused create stored %v", list.Environments)
	}

	if _, err := c.CreateEnvironment(ctx, createInput("partial")); err != nil {
		t.Fatalf("create 1/10: %v", err)
	}

	tooHigh := int32(11)
	if _, err := c.UpdateEnvironment(ctx, &awsmwaa.UpdateEnvironmentInput{
		Name: aws.String("partial"), MinWorkers: &tooHigh,
	}); !errors.As(err, &ve) {
		t.Fatalf("update MinWorkers 11: got %v, want ValidationException", err)
	}

	got, err := c.GetEnvironment(ctx, &awsmwaa.GetEnvironmentInput{Name: aws.String("partial")})
	if err != nil {
		t.Fatalf("GetEnvironment: %v", err)
	}

	if aws.ToInt32(got.Environment.MinWorkers) != 1 || aws.ToInt32(got.Environment.MaxWorkers) != 10 {
		t.Fatalf("refused update changed the workers: %d/%d, want 1/10",
			aws.ToInt32(got.Environment.MinWorkers), aws.ToInt32(got.Environment.MaxWorkers))
	}

	two := int32(2)
	if _, err := c.UpdateEnvironment(ctx, &awsmwaa.UpdateEnvironmentInput{
		Name: aws.String("partial"), MinWorkers: &two,
	}); err != nil {
		t.Fatalf("update MinWorkers 2: %v", err)
	}
}

// The refusal is a 400 ValidationException on the wire, not only in the
// provider.
func TestCreateEnvironmentWorkerLimitsAre400(t *testing.T) {
	srv := awsserver.New(awsserver.Drivers{MWAA: cloudemu.NewAWS().MWAA})
	body := `{"ExecutionRoleArn":"arn:aws:iam::123456789012:role/r","SourceBucketArn":"arn:aws:s3:::b","DagS3Path":"dags","NetworkConfiguration":{"SubnetIds":["subnet-1","subnet-2"]},"MinWorkers":9,"MaxWorkers":2}`

	w := httptest.NewRecorder()
	srv.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/environments/env", strings.NewReader(body)))

	if w.Code != http.StatusBadRequest || w.Header().Get("X-Amzn-Errortype") != "ValidationException" {
		t.Fatalf("got %d %s, want 400 ValidationException", w.Code, w.Header().Get("X-Amzn-Errortype"))
	}
}
