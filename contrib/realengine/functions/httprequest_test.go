package functions_test

import (
	"context"
	"testing"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	sdrv "github.com/stackshy/cloudemu/v2/services/serverless/driver"

	"github.com/stackshy/cloudemu/contrib/realengine/functions"
	"github.com/stackshy/cloudemu/contrib/realengine/internal/rtest"
)

const gcfRequestHandler = `def main(request):
    return "%s %s %s %s" % (request.method, request.path, request.args.get("q"), request.headers.get("X-Trace"))
`

func TestPythonHTTPHandlerSeesRequest(t *testing.T) {
	rtest.RequireTool(t, "python3")

	eng := functions.New()
	defer func() { _ = eng.Close() }()

	cloud := cloudemu.NewGCP(config.WithFunctionEngine(eng))
	ctx := context.Background()

	if _, err := cloud.CloudFunctions.CreateFunction(ctx, sdrv.FunctionConfig{
		Name: "echo", Runtime: "python312", Handler: "main", Framework: "http",
		Code: zipFile(t, "main.py", gcfRequestHandler),
	}); err != nil {
		t.Fatalf("CreateFunction: %v", err)
	}

	ctx = sdrv.WithHTTPRequest(ctx, &sdrv.HTTPRequest{
		Method: "PUT", Path: "/items/7", RawQuery: "q=a", Headers: map[string][]string{"X-Trace": {"abc"}},
	})

	out, err := cloud.CloudFunctions.Invoke(ctx, sdrv.InvokeInput{FunctionName: "echo"})
	if err != nil {
		t.Fatalf("Invoke: %v", err)
	}

	if out.Error != "" || string(out.Payload) != "PUT /items/7 a abc" {
		t.Fatalf("payload = %q, error %q", out.Payload, out.Error)
	}
}
