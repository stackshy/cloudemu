package lambda_test

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awslambda "github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/persist"
)

// TestLayerBytesSurviveProviderRestore publishes a layer, restores the
// provider into a fresh one the way a --persist restart does, and creates a
// function importing the layer there: its Layers entry reports the layer's
// real size, which only the saved bytes give.
func TestLayerBytesSurviveProviderRestore(t *testing.T) {
	ctx := context.Background()
	src := cloudemu.NewAWS()

	content := zipWith(t, "python/helper.py", "def greet():\n    return 'hi'\n")

	lv, err := sdkClientFor(t, src).PublishLayerVersion(ctx, &awslambda.PublishLayerVersionInput{
		LayerName: aws.String("kept-layer"), Content: &lambdatypes.LayerVersionContentInput{ZipFile: content},
	})
	if err != nil {
		t.Fatalf("PublishLayerVersion: %v", err)
	}

	srcServices, err := src.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	snap, err := persist.Export(ctx, srcServices, persist.Options{IncludeAssets: true})
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	dst := cloudemu.NewAWS()
	dstServices, err := dst.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	if err := persist.Restore(ctx, dstServices, &snap); err != nil {
		t.Fatalf("restore: %v", err)
	}

	fn, err := sdkClientFor(t, dst).CreateFunction(ctx, &awslambda.CreateFunctionInput{
		FunctionName: aws.String("uses-kept-layer"), Runtime: lambdatypes.RuntimePython312,
		Handler: aws.String("index.handler"), Role: aws.String("arn:aws:iam::000000000000:role/test"),
		Code:   &lambdatypes.FunctionCode{ZipFile: zipWith(t, "index.py", "def handler(e, c):\n    return 1\n")},
		Layers: []string{aws.ToString(lv.LayerVersionArn)},
	})
	if err != nil {
		t.Fatalf("CreateFunction: %v", err)
	}

	if len(fn.Layers) != 1 || fn.Layers[0].CodeSize != int64(len(content)) {
		t.Fatalf("function layers = %+v, want one with CodeSize %d", fn.Layers, len(content))
	}
}
