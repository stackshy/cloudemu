//go:build unix

package main

import (
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestCLIEnv holds the `cloudemu env` rows.
func TestCLIEnv(t *testing.T) {
	runServeRows(t, []serveRow{
		{Name: "CL8", Leg: servetest.LegAWS, Run: cliEnv},
	})
}

// cliEnv is CL8: a shell evaluates the exports `cloudemu env` prints, and
// the aws CLI it then runs reaches the instance. env does not read the run
// dir, so the instance's port is passed as a user on a non-default port
// would pass it.
func cliEnv(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	if _, err := awsS3(inst).CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String("cl8-bucket")}); err != nil {
		return fmt.Errorf("CreateBucket: %w", err)
	}

	u, err := url.Parse(inst.URL[servetest.AWS])
	if err != nil {
		return err
	}

	exports, err := cloudemuVerb(ctx, inst, "env", "--aws-port", u.Port())
	if err != nil {
		return err
	}

	servetest.RequireTool(t, "aws")

	// The base environment has fake credentials and no endpoint: only the
	// evaluated exports can point aws at the instance.
	env := append(servetest.CLIEnv(t, nil, servetest.AWS), "AWS_PAGER=", "CLOUDEMU_EXPORTS="+exports)

	r, err := runTool(ctx, env, servetest.RequireTool(t, "sh"), "-c", `eval "$CLOUDEMU_EXPORTS" && aws s3 ls`)
	if err != nil {
		return err
	}

	if r.code != 0 || !strings.Contains(r.out, "cl8-bucket") {
		return fmt.Errorf("%w: aws s3 ls after eval exited %d: %s%s", errUnexpected, r.code, r.out, r.errOut)
	}

	return nil
}

// TestWriteEnvPrintsTheOCIOnRamp checks the OCI comment line and that it
// follows --oci-port and --host.
func TestWriteEnvPrintsTheOCIOnRamp(t *testing.T) {
	for want, args := range map[string][]string{
		`# OCI:   client.Host = "http://127.0.0.1:4571"`: nil,
		`client.Host = "http://10.0.0.5:5571"`:           {"--host", "10.0.0.5", "--oci-port", "5571"},
	} {
		var sb strings.Builder

		if err := writeEnv(&sb, args); err != nil {
			t.Fatalf("writeEnv %q: %v", args, err)
		}

		if !strings.Contains(sb.String(), want) {
			t.Errorf("env %q lacks %q:\n%s", args, want, sb.String())
		}
	}
}
