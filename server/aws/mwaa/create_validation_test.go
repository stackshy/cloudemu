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
