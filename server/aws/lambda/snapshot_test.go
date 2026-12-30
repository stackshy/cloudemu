package lambda_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awslambda "github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// TestLambdaLayerAfterRestore publishes a layer, restores the provider into a
// fresh one the way a --persist restart does, and creates a function that
// imports the layer there. The function reports the size and hash of its own
// zip and the layer's real size, and an invocation runs the layer's files.
func TestLambdaLayerAfterRestore(t *testing.T) {
	ctx := context.Background()
	src := cloudemu.NewAWS()

	content := zipWith(t, "python/helper.py", "def greet():\n    return 'hi'\n")

	lv, err := sdkClientFor(t, src).PublishLayerVersion(ctx, &awslambda.PublishLayerVersionInput{
		LayerName: aws.String("kept-layer"), Content: &lambdatypes.LayerVersionContentInput{ZipFile: content},
	})
	if err != nil {
		t.Fatalf("PublishLayerVersion: %v", err)
	}

	if got := aws.ToString(lv.Content.CodeSha256); got != base64SHA256(content) {
		t.Errorf("layer CodeSha256 = %s, want %s", got, base64SHA256(content))
	}

	srcServices, err := src.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	snap, err := persisttest.Save(ctx, srcServices, persist.Options{IncludeBodies: true})
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	// The engine answers an invocation with the package it runs.
	dst := cloudemu.NewAWS(config.WithFunctionEngine(newRecordEngine()))

	dstServices, err := dst.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	if err := persisttest.Load(ctx, dstServices, snap); err != nil {
		t.Fatalf("restore: %v", err)
	}

	client := sdkClientFor(t, dst)
	code := zipWith(t, "index.py", "def handler(e, c):\n    return 1\n")

	fn, err := client.CreateFunction(ctx, &awslambda.CreateFunctionInput{
		FunctionName: aws.String("uses-kept-layer"), Runtime: lambdatypes.RuntimePython312,
		Handler: aws.String("index.handler"), Role: aws.String("arn:aws:iam::000000000000:role/test"),
		Code:   &lambdatypes.FunctionCode{ZipFile: code},
		Layers: []string{aws.ToString(lv.LayerVersionArn)},
	})
	if err != nil {
		t.Fatalf("CreateFunction: %v", err)
	}

	if fn.CodeSize != int64(len(code)) || aws.ToString(fn.CodeSha256) != base64SHA256(code) {
		t.Errorf("function CodeSize %d, CodeSha256 %s; want %d, %s",
			fn.CodeSize, aws.ToString(fn.CodeSha256), len(code), base64SHA256(code))
	}

	if len(fn.Layers) != 1 || fn.Layers[0].CodeSize != int64(len(content)) {
		t.Fatalf("function layers = %+v, want one with CodeSize %d", fn.Layers, len(content))
	}

	wantPackage(t, client, "uses-kept-layer", "index.py", "helper.py")

	// New code keeps the layer, and an empty list removes it.
	newCode := zipWith(t, "index2.py", "x = 1\n")

	upd, err := client.UpdateFunctionCode(ctx, &awslambda.UpdateFunctionCodeInput{
		FunctionName: aws.String("uses-kept-layer"), ZipFile: newCode,
	})
	if err != nil {
		t.Fatalf("UpdateFunctionCode: %v", err)
	}

	if aws.ToString(upd.CodeSha256) != base64SHA256(newCode) || len(upd.Layers) != 1 {
		t.Errorf("after UpdateFunctionCode: CodeSha256 %s, layers %+v", aws.ToString(upd.CodeSha256), upd.Layers)
	}

	wantPackage(t, client, "uses-kept-layer", "index2.py", "helper.py")

	cfg, err := client.UpdateFunctionConfiguration(ctx, &awslambda.UpdateFunctionConfigurationInput{
		FunctionName: aws.String("uses-kept-layer"), Layers: []string{},
	})
	if err != nil {
		t.Fatalf("UpdateFunctionConfiguration: %v", err)
	}

	if len(cfg.Layers) != 0 || aws.ToString(cfg.CodeSha256) != base64SHA256(newCode) {
		t.Errorf("after removing the layers: CodeSha256 %s, layers %+v", aws.ToString(cfg.CodeSha256), cfg.Layers)
	}

	wantPackage(t, client, "uses-kept-layer", "index2.py")
}

// TestLayerVersionFromS3: a layer version published from an S3 object holds
// that object's zip, as one published inline does.
func TestLayerVersionFromS3(t *testing.T) {
	ctx := context.Background()
	cloud := cloudemu.NewAWS()

	ts := httptest.NewServer(awsserver.NewFromProvider(cloud))
	t.Cleanup(ts.Close)

	client := awslambda.New(awslambda.Options{
		Region: "us-east-1", BaseEndpoint: aws.String(ts.URL),
		Credentials: sdkconfig.AWS("", "", "test", "test", "").Credentials,
	})

	content := zipWith(t, "python/helper.py", "x = 1\n")

	if err := cloud.S3.CreateBucket(ctx, "artifacts"); err != nil {
		t.Fatal(err)
	}

	if err := cloud.S3.PutObject(ctx, "artifacts", "layer.zip", content, "application/zip", nil); err != nil {
		t.Fatal(err)
	}

	lv, err := client.PublishLayerVersion(ctx, &awslambda.PublishLayerVersionInput{
		LayerName: aws.String("s3-layer"),
		Content:   &lambdatypes.LayerVersionContentInput{S3Bucket: aws.String("artifacts"), S3Key: aws.String("layer.zip")},
	})
	if err != nil {
		t.Fatalf("PublishLayerVersion: %v", err)
	}

	if lv.Content.CodeSize != int64(len(content)) || aws.ToString(lv.Content.CodeSha256) != base64SHA256(content) {
		t.Fatalf("layer content = %d bytes, %s; want the %d bytes of the object",
			lv.Content.CodeSize, aws.ToString(lv.Content.CodeSha256), len(content))
	}
}

func base64SHA256(b []byte) string {
	sum := sha256.Sum256(b)

	return base64.StdEncoding.EncodeToString(sum[:])
}

// wantPackage invokes a function of a recordEngine and compares the files of
// the package it ran.
func wantPackage(t *testing.T, client *awslambda.Client, name string, files ...string) {
	t.Helper()

	out, err := client.Invoke(context.Background(), &awslambda.InvokeInput{FunctionName: aws.String(name)})
	if err != nil {
		t.Fatalf("Invoke: %v", err)
	}

	got := zipNames(t, out.Payload)

	for _, f := range files {
		if !got[f] {
			t.Errorf("the function ran without %s: %v", f, got)
		}
	}

	if len(got) != len(files) {
		t.Errorf("the function ran %v, want %v", got, files)
	}
}
