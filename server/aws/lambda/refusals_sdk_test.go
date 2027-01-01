package lambda_test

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
	awslambda "github.com/aws/aws-sdk-go-v2/service/lambda"
	"github.com/aws/aws-sdk-go-v2/service/lambda/types"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

var updateRefusals = flag.Bool("update-refusals", false, "rewrite testdata/refusals.golden from today's answers")

const refusalRole = "arn:aws:iam::123456789012:role/r"

// answerLog answers SDK calls from h and keeps the last answer.
type answerLog struct {
	h    http.Handler
	last *httptest.ResponseRecorder
}

func (a *answerLog) RoundTrip(r *http.Request) (*http.Response, error) {
	in := r.Clone(r.Context())
	in.RequestURI = in.URL.RequestURI()

	if in.Body == nil {
		in.Body = http.NoBody
	}

	a.last = httptest.NewRecorder()
	a.h.ServeHTTP(a.last, in)

	return a.last.Result(), nil
}

// refusal is one SDK call Lambda refuses.
type refusal struct {
	name string
	call func(ctx context.Context, c *awslambda.Client) error
}

// createWith creates a valid function after change.
func createWith(name string, change func(*awslambda.CreateFunctionInput)) refusal {
	return refusal{name, func(ctx context.Context, c *awslambda.Client) error {
		in := newFunctionInput("new")
		change(in)

		_, err := c.CreateFunction(ctx, in)

		return err
	}}
}

func newFunctionInput(name string) *awslambda.CreateFunctionInput {
	return &awslambda.CreateFunctionInput{
		FunctionName: aws.String(name), Role: aws.String(refusalRole), Runtime: types.RuntimePython312, Handler: aws.String("i.h"),
		Code: &types.FunctionCode{ZipFile: []byte("zip")},
	}
}

func refusedCreates() []refusal {
	return []refusal{
		createWith("create role", func(in *awslambda.CreateFunctionInput) { in.Role = aws.String("bad") }),
		createWith("create environment key", func(in *awslambda.CreateFunctionInput) {
			in.Environment = &types.Environment{Variables: map[string]string{"1": "v"}}
		}),
		createWith("create without a runtime", func(in *awslambda.CreateFunctionInput) { in.Runtime = "" }),
		createWith("create without a handler", func(in *awslambda.CreateFunctionInput) { in.Handler = nil }),
		createWith("create zip without a runtime", func(in *awslambda.CreateFunctionInput) {
			in.Runtime, in.PackageType = "", types.PackageTypeZip
		}),
		createWith("create architecture", func(in *awslambda.CreateFunctionInput) { in.Architectures = []types.Architecture{"mips"} }),
		createWith("create storage", func(in *awslambda.CreateFunctionInput) {
			in.EphemeralStorage = &types.EphemeralStorage{Size: aws.Int32(511)}
		}),
		createWith("create qualified name", func(in *awslambda.CreateFunctionInput) { in.FunctionName = aws.String("new:1") }),
		createWith("create bucket without a key", func(in *awslambda.CreateFunctionInput) {
			in.Code = &types.FunctionCode{S3Bucket: aws.String("b")}
		}),
	}
}

func refusedChanges() []refusal {
	configure := func(name string, change func(*awslambda.UpdateFunctionConfigurationInput)) refusal {
		return refusal{name, func(ctx context.Context, c *awslambda.Client) error {
			in := &awslambda.UpdateFunctionConfigurationInput{FunctionName: aws.String("f")}
			change(in)

			_, err := c.UpdateFunctionConfiguration(ctx, in)

			return err
		}}
	}
	code := func(name string, in *awslambda.UpdateFunctionCodeInput) refusal {
		return refusal{name, func(ctx context.Context, c *awslambda.Client) error {
			_, err := c.UpdateFunctionCode(ctx, in)

			return err
		}}
	}

	return []refusal{
		configure("configure role", func(in *awslambda.UpdateFunctionConfigurationInput) { in.Role = aws.String("bad") }),
		configure("configure environment key", func(in *awslambda.UpdateFunctionConfigurationInput) {
			in.Environment = &types.Environment{Variables: map[string]string{"1": "v"}}
		}),
		configure("configure storage", func(in *awslambda.UpdateFunctionConfigurationInput) {
			in.EphemeralStorage = &types.EphemeralStorage{Size: aws.Int32(10241)}
		}),
		code("code architecture", &awslambda.UpdateFunctionCodeInput{
			FunctionName: aws.String("f"), ZipFile: []byte("z"), Architectures: []types.Architecture{"mips"},
		}),
		code("code without a package", &awslambda.UpdateFunctionCodeInput{FunctionName: aws.String("f")}),
		code("code of a missing function", &awslambda.UpdateFunctionCodeInput{FunctionName: aws.String("none"), ZipFile: []byte("z")}),
		{"version that is not there", func(ctx context.Context, c *awslambda.Client) error {
			_, err := c.GetFunction(ctx, &awslambda.GetFunctionInput{FunctionName: aws.String("f"), Qualifier: aws.String("9")})

			return err
		}},
		{"other qualifier than the name has", func(ctx context.Context, c *awslambda.Client) error {
			_, err := c.GetFunction(ctx, &awslambda.GetFunctionInput{FunctionName: aws.String("f:1"), Qualifier: aws.String("2")})

			return err
		}},
	}
}

// TestRefusalsGolden pins, byte for byte, what the AWS SDK gets for requests
// Lambda refuses. The rules live in the provider, the answer stays the same.
func TestRefusalsGolden(t *testing.T) {
	log := &answerLog{h: awsserver.New(awsserver.Drivers{Lambda: cloudemu.NewAWS().Lambda})}
	cfg := sdkconfig.AWS("http://127.0.0.1", "us-east-1", "test", "test", "")
	cfg.HTTPClient = &http.Client{Transport: log}
	client := awslambda.NewFromConfig(cfg)

	if _, err := client.CreateFunction(t.Context(), newFunctionInput("f")); err != nil {
		t.Fatal(err)
	}

	var got bytes.Buffer

	for _, row := range append(refusedCreates(), refusedChanges()...) {
		log.last = nil

		if err := row.call(t.Context(), client); err == nil || log.last == nil {
			t.Errorf("%s: err = %v, want a refusal of the server", row.name, err)
			continue
		}

		fmt.Fprintf(&got, "== %s\n%d %s %s\n%s\n", row.name, log.last.Code, log.last.Header().Get("Content-Type"),
			log.last.Header().Get("X-Amzn-Errortype"), bytes.TrimSpace(log.last.Body.Bytes()))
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
