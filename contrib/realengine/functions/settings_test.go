package functions_test

import (
	"archive/zip"
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"

	"github.com/stackshy/cloudemu/contrib/realengine/functions"
	"github.com/stackshy/cloudemu/contrib/realengine/internal/rtest"
	"github.com/stackshy/cloudemu/v2/config"
)

const stagePython = `import os, time

def one(event, context):
    return "python one " + os.environ.get("STAGE", "unset")

def two(event, context):
    return "python two " + os.environ.get("STAGE", "unset")

def slow(event, context):
    time.sleep(30)
`

const stageNode = `exports.one = async () => "node one " + process.env.STAGE;
`

func stageZip(t *testing.T) []byte {
	t.Helper()

	var buf bytes.Buffer

	zw := zip.NewWriter(&buf)

	for name, content := range map[string]string{"app.py": stagePython, "app.js": stageNode} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}

		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}

	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	return buf.Bytes()
}

// TestLambdaConfigurationUpdateE2E changes a function's configuration with the
// AWS SDK and checks that the next invocation runs with it, while a published
// version keeps the configuration it was published with.
func TestLambdaConfigurationUpdateE2E(t *testing.T) {
	rtest.RequireTool(t, "python3")
	rtest.RequireTool(t, "node")

	ctx := context.Background()

	client, cleanup := lambdaClient(t)
	defer cleanup()

	createFn(t, client, "stage", "python3.12", "app.one", stageZip(t))

	update := func(in *lambda.UpdateFunctionConfigurationInput) {
		t.Helper()

		in.FunctionName = aws.String("stage")
		if _, err := client.UpdateFunctionConfiguration(ctx, in); err != nil {
			t.Fatalf("UpdateFunctionConfiguration: %v", err)
		}
	}
	assertReturns := func(qualifier, want string) {
		t.Helper()

		out, err := client.Invoke(ctx, &lambda.InvokeInput{FunctionName: aws.String("stage"), Qualifier: aws.String(qualifier)})
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}

		if got := string(out.Payload); got != `"`+want+`"` {
			t.Errorf("invoke %s returned %s, want %q", qualifier, got, want)
		}
	}
	stage := func(v string) *lambdatypes.Environment {
		return &lambdatypes.Environment{Variables: map[string]string{"STAGE": v}}
	}

	update(&lambda.UpdateFunctionConfigurationInput{Environment: stage("a")})
	assertReturns("$LATEST", "python one a")

	if _, err := client.PublishVersion(ctx, &lambda.PublishVersionInput{FunctionName: aws.String("stage")}); err != nil {
		t.Fatalf("PublishVersion: %v", err)
	}

	update(&lambda.UpdateFunctionConfigurationInput{Environment: stage("b"), Handler: aws.String("app.two")})
	assertReturns("$LATEST", "python two b")
	assertReturns("1", "python one a")

	update(&lambda.UpdateFunctionConfigurationInput{Runtime: lambdatypes.RuntimeNodejs22x, Handler: aws.String("app.one")})
	assertReturns("$LATEST", "node one b")
	assertReturns("1", "python one a")
}

func TestInvokeReadsSettings(t *testing.T) {
	rtest.RequireTool(t, "python3")
	rtest.RequireTool(t, "node")

	ctx := context.Background()

	eng := functions.New()
	defer func() { _ = eng.Close() }()

	err := eng.Deploy(ctx, config.FunctionDeployment{
		Name: "f", Runtime: "python3.12", Handler: "app.one", Code: stageZip(t), Env: map[string]string{"STAGE": "old"},
	})
	if err != nil {
		t.Fatal(err)
	}

	invoke := func(name string, settings config.FunctionSettings) (config.FunctionResult, error) {
		return eng.Invoke(config.WithFunctionSettings(ctx, settings), name, nil)
	}

	t.Run("empty runtime and handler keep the deployed ones", func(t *testing.T) {
		res, err := invoke("f", config.FunctionSettings{})
		if err != nil || string(res.Payload) != `"python one unset"` {
			t.Errorf("got %s, %v", res.Payload, err)
		}
	})

	t.Run("timeout applies", func(t *testing.T) {
		if _, err := invoke("f", config.FunctionSettings{Handler: "app.slow", Timeout: 1}); err == nil {
			t.Error("want an error once the timeout passes")
		}
	})

	t.Run("unsupported runtime", func(t *testing.T) {
		_, err := invoke("f", config.FunctionSettings{Runtime: "java21"})
		if err == nil || !strings.Contains(err.Error(), "unsupported runtime") {
			t.Errorf("err = %v, want unsupported runtime", err)
		}
	})

	t.Run("unknown function", func(t *testing.T) {
		if _, err := invoke("nope", config.FunctionSettings{}); err == nil {
			t.Error("want an error for a function that was never deployed")
		}
	})

	t.Run("concurrent first runs under a new runtime", func(t *testing.T) {
		var wg sync.WaitGroup

		for range 8 {
			wg.Go(func() {
				res, err := invoke("f", config.FunctionSettings{Runtime: "nodejs22.x", Env: map[string]string{"STAGE": "x"}})
				if err != nil || string(res.Payload) != `"node one x"` {
					t.Errorf("got %s, %v", res.Payload, err)
				}
			})
		}

		wg.Wait()
	})
}
