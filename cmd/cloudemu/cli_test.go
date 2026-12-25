//go:build unix

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestCLI holds the real CLI rows: aws, kubectl, az and gcloud used as a
// user uses them against serve. Each runs in a private environment built by
// servetest.CLIEnv, so no real credentials or cloud can be reached.
func TestCLI(t *testing.T) {
	runServeRows(t, []serveRow{
		{Name: "CL1", Leg: servetest.LegAWS, Run: cliAWS},
		{Name: "CL2", Leg: servetest.LegOther, Opts: []servetest.Option{servetest.WithProviders(servetest.AWS, servetest.K8s)}, Run: cliKubectl},
		{Name: "CL4", Leg: servetest.LegAzure, Run: cliAz},
		{Name: "CL5", Leg: servetest.LegGCP, Run: cliGcloud},
	})
}

// cliRun is how one CLI call ended.
type cliRun struct {
	out, errOut string
	code        int
}

// cliTimeout bounds one CLI call; az is the slowest.
const cliTimeout = 3 * time.Minute

// runTool runs a CLI with env. A non-zero exit is returned in cliRun, not as
// an error.
func runTool(ctx context.Context, env []string, path string, args ...string) (cliRun, error) {
	ctx, cancel := context.WithTimeout(ctx, cliTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = env

	var out, errOut bytes.Buffer

	cmd.Stdout, cmd.Stderr = &out, &errOut

	err := cmd.Run()

	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return cliRun{out: out.String(), errOut: errOut.String(), code: exitErr.ExitCode()}, nil
	}

	return cliRun{out: out.String(), errOut: errOut.String()}, err
}

// cli runs one tool with a fixed environment and fails on a non-zero exit
// unless the call says otherwise.
type cli struct {
	path string
	env  []string
}

func (c cli) ok(ctx context.Context, args ...string) (string, error) {
	r, err := runTool(ctx, c.env, c.path, args...)
	if err != nil {
		return "", err
	}

	if r.code != 0 {
		return "", fmt.Errorf("%w: %s %s exited %d: %s", errUnexpected, filepath.Base(c.path), strings.Join(args, " "), r.code, r.errOut)
	}

	return r.out, nil
}

func (c cli) json(ctx context.Context, v any, args ...string) error {
	out, err := c.ok(ctx, args...)
	if err != nil {
		return err
	}

	if err := json.Unmarshal([]byte(out), v); err != nil {
		return fmt.Errorf("%s: %w: %s", strings.Join(args, " "), err, out)
	}

	return nil
}

func (c cli) fails(ctx context.Context, args ...string) (cliRun, error) {
	r, err := runTool(ctx, c.env, c.path, args...)
	if err != nil {
		return r, err
	}

	if r.code == 0 {
		return r, fmt.Errorf("%w: %s %s succeeded", errUnexpected, filepath.Base(c.path), strings.Join(args, " "))
	}

	return r, nil
}

// awsCLI is the aws CLI aimed at inst with no pager.
func awsCLI(t *testing.T, inst *servetest.Instance) cli {
	return cli{path: servetest.RequireTool(t, "aws"), env: append(servetest.CLIEnv(t, inst, servetest.AWS), "AWS_PAGER=")}
}

// cliAWS is CL1: s3, dynamodb, sqs and ec2 through the aws CLI, and the exit
// code and message for a bucket that does not exist.
func cliAWS(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	aws := awsCLI(t, inst)

	for _, step := range []func(context.Context, *testing.T, cli) error{cliS3, cliDynamoDB, cliSQS, cliEC2} {
		if err := step(ctx, t, aws); err != nil {
			return err
		}
	}

	r, err := aws.fails(ctx, "s3", "ls", "s3://cl1-missing")
	if err != nil {
		return err
	}

	// aws CLI v2 exits 254 when the service answered with an error.
	if r.code != 254 || !strings.Contains(r.errOut, "NoSuchBucket") {
		return fmt.Errorf("%w: s3 ls of a missing bucket exited %d: %s", errUnexpected, r.code, r.errOut)
	}

	return nil
}

func cliS3(ctx context.Context, t *testing.T, aws cli) error {
	file := filepath.Join(t.TempDir(), "k.txt")
	if err := os.WriteFile(file, []byte("cl1 body"), 0o600); err != nil {
		return err
	}

	for _, args := range [][]string{
		{"s3", "mb", "s3://cl1-bucket"},
		{"s3", "cp", file, "s3://cl1-bucket/dir/k.txt"},
	} {
		if _, err := aws.ok(ctx, args...); err != nil {
			return err
		}
	}

	ls, err := aws.ok(ctx, "s3", "ls", "s3://cl1-bucket/dir/")
	if err != nil {
		return err
	}

	if !strings.Contains(ls, "k.txt") {
		return fmt.Errorf("%w: s3 ls = %q, want k.txt", errUnexpected, ls)
	}

	for _, args := range [][]string{
		{"s3", "rm", "s3://cl1-bucket/dir/k.txt"},
		{"s3", "rb", "s3://cl1-bucket"},
	} {
		if _, err := aws.ok(ctx, args...); err != nil {
			return err
		}
	}

	return nil
}

func cliDynamoDB(ctx context.Context, _ *testing.T, aws cli) error {
	if _, err := aws.ok(ctx, "dynamodb", "create-table", "--table-name", "cl1",
		"--attribute-definitions", "AttributeName=pk,AttributeType=S", "--key-schema", "AttributeName=pk,KeyType=HASH",
		"--billing-mode", "PAY_PER_REQUEST"); err != nil {
		return err
	}

	if _, err := aws.ok(ctx, "dynamodb", "put-item", "--table-name", "cl1", "--item", `{"pk":{"S":"a"},"v":{"S":"cl1-value"}}`); err != nil {
		return err
	}

	var got struct {
		Item map[string]map[string]string
	}

	if err := aws.json(ctx, &got, "dynamodb", "get-item", "--table-name", "cl1", "--key", `{"pk":{"S":"a"}}`, "--output", "json"); err != nil {
		return err
	}

	if got.Item["v"]["S"] != "cl1-value" {
		return fmt.Errorf("%w: get-item = %+v", errUnexpected, got.Item)
	}

	return nil
}

func cliSQS(ctx context.Context, _ *testing.T, aws cli) error {
	var q struct{ QueueUrl string }

	if err := aws.json(ctx, &q, "sqs", "create-queue", "--queue-name", "cl1", "--output", "json"); err != nil {
		return err
	}

	if _, err := aws.ok(ctx, "sqs", "send-message", "--queue-url", q.QueueUrl, "--message-body", "cl1-hello"); err != nil {
		return err
	}

	var msgs struct{ Messages []struct{ Body string } }

	if err := aws.json(ctx, &msgs, "sqs", "receive-message", "--queue-url", q.QueueUrl, "--output", "json"); err != nil {
		return err
	}

	if len(msgs.Messages) != 1 || msgs.Messages[0].Body != "cl1-hello" {
		return fmt.Errorf("%w: receive-message = %+v", errUnexpected, msgs)
	}

	return nil
}

func cliEC2(ctx context.Context, _ *testing.T, aws cli) error {
	var vpc struct{ Vpc struct{ VpcId string } }

	if err := aws.json(ctx, &vpc, "ec2", "create-vpc", "--cidr-block", "10.70.0.0/16", "--output", "json"); err != nil {
		return err
	}

	var desc struct {
		Vpcs []struct{ VpcId, CidrBlock string }
	}

	if err := aws.json(ctx, &desc, "ec2", "describe-vpcs", "--vpc-ids", vpc.Vpc.VpcId, "--output", "json"); err != nil {
		return err
	}

	if len(desc.Vpcs) != 1 || desc.Vpcs[0].CidrBlock != "10.70.0.0/16" {
		return fmt.Errorf("%w: describe-vpcs = %+v", errUnexpected, desc)
	}

	return nil
}

// cl2Deployment is the deployment CL2 applies.
const cl2Deployment = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: cl2
  labels: {app: cl2}
spec:
  replicas: 1
  selector:
    matchLabels: {app: cl2}
  template:
    metadata:
      labels: {app: cl2}
    spec:
      containers:
      - name: web
        image: nginx:1.27
`

// cliKubectl is CL2: an EKS cluster from the aws CLI and `aws eks
// update-kubeconfig`, then kubectl as a user runs it, one sub-case per
// command. An explain sub-case waits for def-kubectl-explain in
// docs/architecture.md.
func cliKubectl(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	aws := awsCLI(t, inst)
	kubectl := cli{path: servetest.RequireTool(t, "kubectl"), env: aws.env}

	if _, err := aws.ok(ctx, "eks", "create-cluster", "--name", "cl2", "--role-arn", "arn:aws:iam::000000000000:role/eks-cluster",
		"--resources-vpc-config", "subnetIds=subnet-1"); err != nil {
		return err
	}

	if _, err := aws.ok(ctx, "eks", "update-kubeconfig", "--name", "cl2"); err != nil {
		return err
	}

	var failed []string

	for _, sc := range []struct {
		name string
		run  func(context.Context, *testing.T, cli) error
	}{
		{"apply-deploy-yaml", cliKubectlApply},
	} {
		t.Run(sc.name, func(t *testing.T) {
			if err := sc.run(t.Context(), t, kubectl); err != nil {
				failed = append(failed, sc.name)

				t.Error(err)
			}
		})
	}

	if len(failed) > 0 {
		return fmt.Errorf("%w: CL2 sub-cases failed: %s", errUnexpected, strings.Join(failed, ", "))
	}

	return nil
}

// cliKubectlApply is CL2/apply-deploy-yaml: `kubectl apply -f deploy.yaml`
// creates the deployment, its pod runs, and deleting it removes the pod.
func cliKubectlApply(ctx context.Context, t *testing.T, kubectl cli) error {
	manifest := filepath.Join(t.TempDir(), "deploy.yaml")
	if err := os.WriteFile(manifest, []byte(cl2Deployment), 0o600); err != nil {
		return err
	}

	if _, err := kubectl.ok(ctx, "apply", "-f", manifest); err != nil {
		return err
	}

	if err := waitPhase(ctx, kubectl, "Running"); err != nil {
		return err
	}

	if _, err := kubectl.ok(ctx, "delete", "deployment", "cl2", "--wait=true"); err != nil {
		return err
	}

	return waitPhase(ctx, kubectl, "")
}

// waitPhase polls the phases of the cl2 pods until they are want ("" means
// no pod).
func waitPhase(ctx context.Context, kubectl cli, want string) error {
	var got string

	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
		out, err := kubectl.ok(ctx, "get", "pods", "-l", "app=cl2", "-o", "jsonpath={.items[*].status.phase}")
		if err != nil {
			return err
		}

		if got = strings.TrimSpace(out); got == want {
			return nil
		}
	}

	return fmt.Errorf("%w: cl2 pod phases %q, want %q", errUnexpected, got, want)
}

// Azure identities az logs in with: the emulator accepts any service
// principal secret.
const (
	azAppID  = "00000000-0000-0000-0000-000000000001"
	azTenant = "11111111-1111-1111-1111-111111111111"
)

// cliAz is CL4: the az CLI through the loopback proxy registers the emulator
// as a cloud, logs in, and manages a resource group, a storage account and a
// VNet.
func cliAz(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	if err := ensureAzureSubscription(ctx, inst, azureSub); err != nil {
		return err
	}

	az, err := azCLI(ctx, t, inst)
	if err != nil {
		return err
	}

	for _, args := range [][]string{
		{"group", "create", "-n", "cl4-rg", "-l", "eastus"},
		{"group", "show", "-n", "cl4-rg"},
		{"storage", "account", "create", "-n", "cl4account", "-g", "cl4-rg", "-l", "eastus", "--sku", "Standard_LRS"},
		{"network", "vnet", "create", "-n", "cl4-vnet", "-g", "cl4-rg", "--address-prefix", "10.80.0.0/16"},
	} {
		if _, err := az.ok(ctx, args...); err != nil {
			return err
		}
	}

	var groups []struct{ Name string }

	if err := az.json(ctx, &groups, "group", "list", "-o", "json"); err != nil {
		return err
	}

	if !containsName(groups, "cl4-rg") {
		return fmt.Errorf("%w: group list = %+v, want cl4-rg", errUnexpected, groups)
	}

	if _, err := az.ok(ctx, "group", "delete", "-n", "cl4-rg", "--yes"); err != nil {
		return err
	}

	r, err := az.fails(ctx, "group", "show", "-n", "cl4-rg")
	if err != nil {
		return err
	}

	if !strings.Contains(r.errOut, "ResourceGroupNotFound") {
		return fmt.Errorf("%w: group show after delete: %s", errUnexpected, r.errOut)
	}

	return nil
}

func containsName(items []struct{ Name string }, name string) bool {
	for _, i := range items {
		if i.Name == name {
			return true
		}
	}

	return false
}

// azCLI sets up az the way the kit's e2e.sh does: no instance discovery, the
// emulator registered as the active cloud, a service principal login. Every
// HTTPS tunnel goes through the loopback proxy to the Azure listener. It
// stops when a cloud endpoint az would use is not the emulator.
func azCLI(ctx context.Context, t *testing.T, inst *servetest.Instance) (cli, error) {
	proxy := servetest.StartAzureCLIProxy(t, inst)
	t.Cleanup(func() { t.Logf("hosts az asked the proxy for: %v", proxy.Hosts()) })

	az := cli{path: servetest.RequireTool(t, "az"), env: append(servetest.CLIEnv(t, inst, servetest.Azure),
		"HTTPS_PROXY="+proxy.URL, "HTTP_PROXY="+proxy.URL, "https_proxy="+proxy.URL, "http_proxy="+proxy.URL,
		"AZURE_CORE_COLLECT_TELEMETRY=false", "AZURE_CORE_NO_COLOR=1", "AZURE_CORE_ONLY_SHOW_ERRORS=true")}

	arm := inst.URL[servetest.Azure]

	for _, args := range [][]string{
		{"config", "set", "core.instance_discovery=false"},
		{"cloud", "register", "-n", "cloudemu", "--endpoint-resource-manager", arm + "/"},
		{"cloud", "set", "-n", "cloudemu"},
	} {
		if _, err := az.ok(ctx, args...); err != nil {
			return cli{}, err
		}
	}

	for _, k := range []string{"resourceManager", "activeDirectory"} {
		u, err := az.ok(ctx, "cloud", "show", "--query", "endpoints."+k, "-o", "tsv")
		if err != nil {
			return cli{}, err
		}

		if !strings.HasPrefix(strings.TrimSpace(u), arm) {
			t.Fatalf("STOP: az %s endpoint is %q, not the emulator %s", k, strings.TrimSpace(u), arm)
		}
	}

	if _, err := az.ok(ctx, "login", "--service-principal", "-u", azAppID, "-p", "fake", "--tenant", azTenant); err != nil {
		return cli{}, err
	}

	return az, nil
}

// cliGcloud is CL5: gcloud with a private config dir on every call, a fake
// token and endpoint overrides creates and lists Pub/Sub topics and Cloud
// Storage buckets in the default project.
func cliGcloud(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	gcp := inst.URL[servetest.GCP]
	gcloud := cli{path: servetest.RequireTool(t, "gcloud"), env: append(servetest.CLIEnv(t, inst, servetest.GCP),
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_PUBSUB="+gcp+"/",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_STORAGE="+gcp+"/storage/v1/",
		"CLOUDSDK_CORE_DISABLE_USAGE_REPORTING=true",
		"CLOUDSDK_COMPONENT_MANAGER_DISABLE_UPDATE_CHECK=true")}

	// The config dir is private, so it holds no account; stop if it does.
	account, err := gcloud.ok(ctx, "config", "list", "--format=value(core.account)")
	if err != nil {
		return err
	}

	if strings.TrimSpace(account) != "" {
		t.Fatalf("STOP: gcloud sees account %q in its private config", strings.TrimSpace(account))
	}

	for _, args := range [][]string{
		{"pubsub", "topics", "create", "cl5-topic"},
		{"storage", "buckets", "create", "gs://cl5-bucket"},
	} {
		if _, err := gcloud.ok(ctx, args...); err != nil {
			return err
		}
	}

	topics, err := gcloud.ok(ctx, "pubsub", "topics", "list", "--format=value(name)")
	if err != nil {
		return err
	}

	if !strings.Contains(topics, "projects/"+defaultProject+"/topics/cl5-topic") {
		return fmt.Errorf("%w: topics list = %q", errUnexpected, topics)
	}

	buckets, err := gcloud.ok(ctx, "storage", "ls")
	if err != nil {
		return err
	}

	if !strings.Contains(buckets, "gs://cl5-bucket/") {
		return fmt.Errorf("%w: storage ls = %q", errUnexpected, buckets)
	}

	return nil
}
