package iam_test

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsiam "github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/iam/types"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

var updateRefusals = flag.Bool("update-refusals", false, "rewrite testdata/refusals.golden from today's answers")

// answerLog answers SDK calls from h and keeps the last answer.
type answerLog struct {
	h    http.Handler
	last *httptest.ResponseRecorder
}

func (a *answerLog) RoundTrip(r *http.Request) (*http.Response, error) {
	in := r.Clone(r.Context())
	in.RequestURI = in.URL.RequestURI()

	a.last = httptest.NewRecorder()
	a.h.ServeHTTP(a.last, in)

	return a.last.Result(), nil
}

// refusal is one SDK call IAM refuses.
type refusal struct {
	name string
	call func(ctx context.Context, c *awsiam.Client) error
}

// refusedDocuments sends doc to every operation that takes a policy.
func refusedDocuments(name, doc string) []refusal {
	d, x := aws.String(doc), aws.String("x")

	return []refusal{
		{name + " role", func(ctx context.Context, c *awsiam.Client) error {
			_, err := c.CreateRole(ctx, &awsiam.CreateRoleInput{RoleName: x, AssumeRolePolicyDocument: d})

			return err
		}},
		{name + " trust policy", func(ctx context.Context, c *awsiam.Client) error {
			_, err := c.UpdateAssumeRolePolicy(ctx, &awsiam.UpdateAssumeRolePolicyInput{RoleName: x, PolicyDocument: d})

			return err
		}},
		{name + " policy", func(ctx context.Context, c *awsiam.Client) error {
			_, err := c.CreatePolicy(ctx, &awsiam.CreatePolicyInput{PolicyName: x, PolicyDocument: d})

			return err
		}},
		{name + " policy version", func(ctx context.Context, c *awsiam.Client) error {
			_, err := c.CreatePolicyVersion(ctx, &awsiam.CreatePolicyVersionInput{PolicyArn: x, PolicyDocument: d})

			return err
		}},
		{name + " role policy", func(ctx context.Context, c *awsiam.Client) error {
			_, err := c.PutRolePolicy(ctx, &awsiam.PutRolePolicyInput{RoleName: x, PolicyName: x, PolicyDocument: d})

			return err
		}},
		{name + " user policy", func(ctx context.Context, c *awsiam.Client) error {
			_, err := c.PutUserPolicy(ctx, &awsiam.PutUserPolicyInput{UserName: x, PolicyName: x, PolicyDocument: d})

			return err
		}},
		{name + " group policy", func(ctx context.Context, c *awsiam.Client) error {
			_, err := c.PutGroupPolicy(ctx, &awsiam.PutGroupPolicyInput{GroupName: x, PolicyName: x, PolicyDocument: d})

			return err
		}},
	}
}

func refusedReads() []refusal {
	return []refusal{
		{"authorization details filter", func(ctx context.Context, c *awsiam.Client) error {
			_, err := c.GetAccountAuthorizationDetails(ctx, &awsiam.GetAccountAuthorizationDetailsInput{
				Filter: []types.EntityType{types.EntityTypeUser, "Robot"},
			})

			return err
		}},
		{"simulate principal without actions", func(ctx context.Context, c *awsiam.Client) error {
			_, err := c.SimulatePrincipalPolicy(ctx, &awsiam.SimulatePrincipalPolicyInput{
				PolicySourceArn: aws.String("arn:aws:iam::123456789012:user/x"), ActionNames: []string{},
			})

			return err
		}},
		{"simulate custom without actions", func(ctx context.Context, c *awsiam.Client) error {
			_, err := c.SimulateCustomPolicy(ctx, &awsiam.SimulateCustomPolicyInput{ActionNames: []string{}, PolicyInputList: []string{"{}"}})

			return err
		}},
		{"simulate custom without policies", func(ctx context.Context, c *awsiam.Client) error {
			_, err := c.SimulateCustomPolicy(ctx, &awsiam.SimulateCustomPolicyInput{
				ActionNames: []string{"s3:GetObject"}, PolicyInputList: []string{},
			})

			return err
		}},
	}
}

// TestRefusalsGolden pins, byte for byte, what the AWS SDK gets for requests IAM
// refuses. The rules live in the provider, the answer stays the same.
func TestRefusalsGolden(t *testing.T) {
	log := &answerLog{h: awsserver.New(awsserver.Drivers{IAM: cloudemu.NewAWS().IAM})}
	cfg := sdkconfig.AWS("http://127.0.0.1", "us-east-1", "test", "test", "")
	cfg.HTTPClient = &http.Client{Transport: log}
	client := awsiam.NewFromConfig(cfg)

	var got bytes.Buffer

	rows := refusedDocuments("text as a", "not json")
	rows = append(rows, refusedDocuments("no statement in a", `{"Version":"2012-10-17"}`)...)

	for _, row := range append(rows, refusedReads()...) {
		log.last = nil

		if err := row.call(t.Context(), client); err == nil || log.last == nil {
			t.Errorf("%s: err = %v, want a refusal of the server", row.name, err)
			continue
		}

		fmt.Fprintf(&got, "== %s\n%d %s\n%s\n", row.name, log.last.Code, log.last.Header().Get("Content-Type"),
			bytes.TrimSpace(log.last.Body.Bytes()))
	}

	const golden = "testdata/refusals.golden"

	if *updateRefusals {
		if err := os.WriteFile(golden, got.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(got.Bytes(), want) {
		t.Errorf("the answers changed:\ngot\n%s\nwant\n%s", got.String(), want)
	}
}
