//go:build unix

package servetest

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

const (
	deadProxy     = "http://127.0.0.1:9"
	noProxy       = "127.0.0.1,localhost"
	fakeAccessKey = "test"
	fakeRegion    = "us-east-1"
	fakeProject   = "cloudemu-local"
	fakeGCPToken  = "servetest-fake-token"
)

// RequireTool returns the path of a CLI. A missing tool skips the test with
// servetest-skip(tool-missing), or fails it when CLOUDEMU_REQUIRE_TOOLS lists
// the tool (the Real-user legs).
func RequireTool(tb testing.TB, name string) string {
	tb.Helper()

	p, err := exec.LookPath(name)
	if err == nil {
		return p
	}

	if requiredTools()[name] {
		tb.Fatalf("servetest: %s lists %s, but it is not installed: %v", envRequireTools, name, err)
	}

	skipf(tb, markerToolMissing, "%s is not installed", name)

	return ""
}

// CLIEnv returns the whole environment for a real CLI aimed at inst for cloud
// c. It is built from scratch: fake credentials, private config dirs, a dead
// proxy for anything that is not 127.0.0.1, and no AWS_*, AZURE_*, ARM_*,
// GOOGLE_*, OCI_* or CLOUDSDK_* value from the parent. Never print it.
func CLIEnv(tb testing.TB, inst *Instance, c Cloud) []string {
	tb.Helper()

	dir := tb.TempDir()
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + dir,
		"TMPDIR=" + os.TempDir(),
		"HTTP_PROXY=" + deadProxy, "HTTPS_PROXY=" + deadProxy, "http_proxy=" + deadProxy, "https_proxy=" + deadProxy,
		"NO_PROXY=" + noProxy, "no_proxy=" + noProxy,
		"AWS_CONFIG_FILE=" + filepath.Join(dir, "aws", "config"),
		"AWS_SHARED_CREDENTIALS_FILE=" + filepath.Join(dir, "aws", "credentials"),
		"AWS_ACCESS_KEY_ID=" + fakeAccessKey, "AWS_SECRET_ACCESS_KEY=" + fakeAccessKey,
		"AWS_REGION=" + fakeRegion, "AWS_DEFAULT_REGION=" + fakeRegion, "AWS_EC2_METADATA_DISABLED=true",
		"AZURE_CONFIG_DIR=" + filepath.Join(dir, "azure"),
		"CLOUDSDK_CONFIG=" + filepath.Join(dir, "gcloud"),
		"CLOUDSDK_CORE_DISABLE_PROMPTS=1",
		"KUBECONFIG=" + filepath.Join(dir, "kube", "config"),
	}

	if inst == nil {
		return env
	}

	switch c {
	case AWS:
		env = append(env, "AWS_ENDPOINT_URL="+inst.URL[AWS])
	case Azure:
		ca := filepath.Join(dir, "azure-ca.pem")
		if err := os.WriteFile(ca, []byte(inst.AzureCA), keyFileMode); err != nil {
			tb.Fatalf("servetest: %v", err)
		}

		env = append(env, "REQUESTS_CA_BUNDLE="+ca)
	case GCP, GCPGRPC:
		env = append(env, "CLOUDSDK_CORE_PROJECT="+fakeProject, "CLOUDSDK_AUTH_ACCESS_TOKEN="+fakeGCPToken)
	case OCI, K8s:
	}

	return env
}

// CLI runs a host-side cloudemu verb against the instance, the way a user runs
// it against a daemon in ~/.cloudemu: HOME is the parent of Home, so the verb
// finds the endpoints file and admin token there. A non-zero exit is returned
// in Exit, not as an error.
func (i *Instance) CLI(ctx context.Context, args ...string) (Exit, error) {
	if i.bin == "" {
		i.bin = binary(i.tb) // Docker mode builds the host binary only when a verb runs
	}

	cmd := exec.CommandContext(ctx, i.bin, args...) //nolint:gosec // the harness runs its own build
	cmd.Env = i.env()

	out, err := cmd.CombinedOutput()

	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return Exit{Code: exitErr.ExitCode(), Output: string(out)}, nil
	}

	if err != nil {
		return Exit{}, err
	}

	return Exit{Output: string(out)}, nil
}
