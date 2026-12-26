//go:build unix

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestServeInject holds the rows of POST /_cloudemu/inject.
func TestServeInject(t *testing.T) {
	onAWS := []servetest.Option{servetest.WithProviders(servetest.AWS)}

	runServeRows(t, []serveRow{
		{
			Name: "serve/inject-s3-throttled/reached", Leg: servetest.LegAWS, Opts: onAWS, Run: injectS3Reached,
		},
		{
			Name: "serve/inject-s3-throttled/shape", Leg: servetest.LegAWS, Opts: onAWS,
			Gap: &servetest.Gap{Issues: []string{"F1"}, Symptom: `status 500, want 503`}, Run: injectS3Shape,
		},
		{
			Name: "azure/deployments/what-if-read-error", Opts: []servetest.Option{servetest.WithProviders(servetest.Azure)},
			Gap: &servetest.Gap{Issues: []string{"G1"}, Symptom: `changeType Create for an unreadable resource`}, Run: whatIfReadError,
		},
		{Name: "cli/inject-aws-cli", Leg: servetest.LegAWS, Opts: onAWS, Run: cliInjectAWS},
		{Name: "cli/inject-and-chaos-verbs", Leg: servetest.LegAWS, Opts: onAWS, Run: cliFaultVerbs},
	})
}

// s3CreateBucketFault throttles the provider call an S3 CreateBucket makes.
func s3CreateBucketFault() servetest.Fault {
	return servetest.Fault{Native: "s3", Operation: "CreateBucketWithOptions", Code: "Throttled", Message: "injected c01"}
}

// s3CreateBuckets creates a new bucket on every call.
func s3CreateBuckets(ctx context.Context, inst *servetest.Instance, c *capture) (func() error, error) {
	s3c := s3.NewFromConfig(awsCaptured(inst, awsRegion, c), func(o *s3.Options) { o.UsePathStyle = true })
	n := 0

	return func() error {
		n++
		_, err := s3c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(fmt.Sprintf("fault-bucket-%d", n))})

		return err
	}, nil
}

// injectS3Reached is C01: an SDK's CreateBucket fails while the rule is set
// and succeeds once it is deleted.
func injectS3Reached(t *testing.T, inst *servetest.Instance) error {
	return injectReaches(t.Context(), inst, s3CreateBucketFault(), s3CreateBuckets)
}

// injectS3Shape: S3 answers a throttled call with 503 SlowDown.
func injectS3Shape(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	call, err := s3CreateBuckets(ctx, inst, newCapture(inst))
	if err != nil {
		return err
	}

	fault := s3CreateBucketFault()
	if err := inst.Admin().Inject(ctx, &fault); err != nil {
		return err
	}

	return wantAPIError("CreateBucket", call(), http.StatusServiceUnavailable, "SlowDown")
}

// cliInjectAWS: `cloudemu inject set` makes the aws CLI's put-object fail, and
// `cloudemu inject clear` lets it through again.
func cliInjectAWS(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	aws := awsCLI(t, inst)
	aws.env = append(aws.env, "AWS_MAX_ATTEMPTS=1")

	put := []string{"s3api", "put-object", "--bucket", "inject-cli", "--key", "k"}

	if _, err := aws.ok(ctx, "s3api", "create-bucket", "--bucket", "inject-cli"); err != nil {
		return err
	}

	if _, err := cloudemuVerb(ctx, inst, "inject", "set", "--native", "s3", "--operation", "PutObject", "--code", "Throttled",
		"--message", "injected by the CLI"); err != nil {
		return err
	}

	r, err := aws.fails(ctx, put...)
	if err != nil {
		return err
	}

	if !strings.Contains(r.errOut, "injected by the CLI") {
		return fmt.Errorf("%w: put-object failed with %q, want the injected message", errUnexpected, r.errOut)
	}

	if _, err := cloudemuVerb(ctx, inst, "inject", "clear"); err != nil {
		return err
	}

	_, err = aws.ok(ctx, put...)

	return err
}

// cliFaultVerbs runs the inject and chaos verbs with every kind of argument
// and checks what they print, and that a mistake exits with an error.
func cliFaultVerbs(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	for _, v := range []struct {
		args string
		want string // regexp of the output
	}{
		{"inject list", `^none\n$`},
		{"inject set --native s3 --operation GetObject --code Unavailable", `^native=s3 operation=GetObject -> Unavailable \(always\): `},
		{"inject set --cloud aws --service database --code Throttled --policy nth --n 3", `^cloud=aws service=database -> Throttled \(nth n=3\): `},
		{"inject list", `(?s)operation=GetObject.*nth n=3`},
		{"inject list --json", `"policy":\{"type":"nth","n":3\}`},
		{"inject clear --native s3", `^removed 1 rule`},
		{"inject clear", `^removed 1 rule`},
		{"chaos apply --scenario latency --native s3 --latency 5ms --duration 1m", `^c-1: latency 5ms on native=s3 until 20`},
		{"chaos apply --scenario throttle --cloud aws --rps 5 --duration 1m", `^c-2: throttle rps=5 on cloud=aws until 20`},
		{"chaos stop c-1", `^stopped`},
		{"chaos list", `^c-2: throttle rps=5`},
		{"chaos stop", `^stopped`},
		{"chaos list", `^none\n$`},
	} {
		out, err := cloudemuVerb(ctx, inst, strings.Fields(v.args)...)
		if err != nil {
			return err
		}

		if !regexp.MustCompile(v.want).MatchString(out) {
			return fmt.Errorf("%w: cloudemu %s printed %q, want %s", errUnexpected, v.args, out, v.want)
		}
	}

	for args, want := range map[string]string{
		"inject":                              "usage: cloudemu inject",
		"inject set --native s3 --code Frob":  "unknown code",
		"inject clear --nativ s3":             "flag provided but not defined",
		"chaos apply --scenario outage extra": "unexpected argument",
		"chaos stop c-9":                      "no chaos scenario",
	} {
		if out, err := cloudemuVerb(ctx, inst, strings.Fields(args)...); err == nil || !strings.Contains(out, want) {
			return fmt.Errorf("%w: cloudemu %s printed %q (%w), want an error with %q", errUnexpected, args, out, err, want)
		}
	}

	return nil
}

// injectProbe is a call a listener answers through one provider method, and
// the rule that selects that method.
type injectProbe struct {
	fault servetest.Fault
	call  faultCall
	gap   *servetest.Gap
}

// injectProbes holds one probe per listener, and one for the OpenShift
// Cluster Manager routes the AWS listener serves from a provider of their own.
func injectProbes() map[string]injectProbe {
	return map[string]injectProbe{
		string(servetest.AWS):   {fault: servetest.Fault{Native: "s3", Operation: "CreateBucketWithOptions"}, call: s3CreateBuckets},
		awsOCMProbe:             {fault: servetest.Fault{Native: "ocm", Operation: "GetCluster"}, call: ocmGetCluster},
		string(servetest.Azure): {fault: servetest.Fault{Native: "vnet", Operation: "DescribeVPCs"}, call: armListVNets},
		string(servetest.GCP): {
			fault: servetest.Fault{Cloud: "gcp", Service: "compute", Operation: "DescribeInstances"}, call: gcpListInstances,
		},
		string(servetest.GCPGRPC): {fault: servetest.Fault{Native: "bigtable", Operation: "CreateInstance"}, call: bigtableCreateInstances},
		string(servetest.OCI):     {fault: servetest.Fault{Native: "objectstorage", Operation: "ListBucketsIn"}, call: ociListBuckets},
		string(servetest.K8s):     {fault: servetest.Fault{Cloud: "kubernetes"}, call: k8sGetConfigMap, gap: k8sNotInjectable()},
	}
}

// k8sNotInjectable is the gap of the Kubernetes data plane, whose methods run
// no interceptors until WS4-03b.
func k8sNotInjectable() *servetest.Gap {
	return &servetest.Gap{Issues: []string{"H1"}, Symptom: `succeeded despite rule`}
}

const awsOCMProbe = "aws-ocm"

// TestGuardInjectReachesEveryListener starts serve with every listener and
// injects an error into one provider method behind each: the listener's own
// client must see it. A listener without a probe fails, so a new listener
// cannot ship out of reach of fault injection.
func TestGuardInjectReachesEveryListener(t *testing.T) {
	inst := servetest.Start(t,
		servetest.WithLeg(servetest.LegOther),
		servetest.InTestJob(),
		servetest.WithProviders(servetest.AWS, servetest.Azure, servetest.GCP, servetest.GCPGRPC, servetest.OCI, servetest.K8s),
	)

	probes := injectProbes()
	keys := []string{awsOCMProbe}

	for c := range inst.Listeners() {
		keys = append(keys, string(c))
	}

	slices.Sort(keys)

	for _, key := range keys {
		t.Run(key, func(t *testing.T) {
			p, ok := probes[key]
			if !ok {
				t.Fatalf("listener %s has no fault probe: add one to injectProbes", key)
			}

			p.fault.Code, p.fault.Message = "Unavailable", "injected "+key

			servetest.Expect(t, p.gap, "listener "+key, func() error {
				return injectReaches(t.Context(), inst, p.fault, p.call)
			})
		})
	}
}

// ocmGetCluster reads a ROSA cluster over the OCM API of the AWS listener.
func ocmGetCluster(ctx context.Context, inst *servetest.Instance, _ *capture) (func() error, error) {
	env := &servetest.Env{Inst: inst}

	ref, err := ocmClusterCreate(ctx, env)

	return func() error {
		_, err := ocmClusterRead(ctx, env, ref)

		return err
	}, err
}

// bigtableCreateInstances creates a new instance on every call. The admin
// client does not retry a create, so one injected Unavailable is one error.
func bigtableCreateInstances(ctx context.Context, inst *servetest.Instance, _ *capture) (func() error, error) {
	addr := inst.URL[servetest.GCPGRPC]
	n := 0

	return func() error {
		n++

		return createBigtableInstance(ctx, addr, "", fmt.Sprintf("fault-%d", n))
	}, nil
}

// whatIfReadError previews a virtual network that exists while its reads
// fail: What-If cannot know the change, so it reports the resource Unsupported
// with the reason instead of Create.
func whatIfReadError(t *testing.T, inst *servetest.Instance) error {
	const (
		group = "rt-whatif-error"
		name  = "unreadable"
	)

	ctx := t.Context()

	if err := azGroup(ctx, inst, group, nil); err != nil {
		return err
	}

	vnets, err := armnetwork.NewVirtualNetworksClient(azureSubscription, sdkCred(), azureOpts(inst))
	if err != nil {
		return err
	}

	create, err := vnets.BeginCreateOrUpdate(ctx, group, name, armnetwork.VirtualNetwork{
		Location: to.Ptr(azLocation),
		Properties: &armnetwork.VirtualNetworkPropertiesFormat{
			AddressSpace: &armnetwork.AddressSpace{AddressPrefixes: []*string{to.Ptr("10.72.0.0/16")}},
		},
	}, nil)
	if err != nil {
		return err
	}

	if _, err := create.PollUntilDone(ctx, nil); err != nil {
		return err
	}

	if err := inst.Admin().Inject(ctx, &servetest.Fault{
		Native: "vnet", Operation: "DescribeVPCs", Code: "Internal", Message: "injected read failure",
	}); err != nil {
		return err
	}

	deployments, err := armresources.NewDeploymentsClient(azureSubscription, sdkCred(), azureOpts(inst))
	if err != nil {
		return err
	}

	preview, err := deployments.BeginWhatIf(ctx, group, "preview", armresources.DeploymentWhatIf{
		Properties: &armresources.DeploymentWhatIfProperties{
			Mode: to.Ptr(armresources.DeploymentModeIncremental),
			Template: json.RawMessage(`{
				"$schema": "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
				"contentVersion": "1.0.0.0",
				"resources": [{
					"type": "Microsoft.Network/virtualNetworks", "apiVersion": "2023-09-01", "name": "` + name + `", "location": "eastus",
					"properties": {"addressSpace": {"addressPrefixes": ["10.72.0.0/16"]}}
				}]
			}`),
		},
	}, nil)
	if err != nil {
		return err
	}

	res, err := preview.PollUntilDone(ctx, nil)
	if err != nil {
		return err
	}

	for _, c := range res.Properties.Changes {
		if !strings.HasSuffix(*c.ResourceID, "/virtualNetworks/"+name) {
			continue
		}

		if *c.ChangeType != armresources.ChangeTypeUnsupported {
			return fmt.Errorf("%w: changeType %s for an unreadable resource, want Unsupported", errUnexpected, *c.ChangeType)
		}

		if c.UnsupportedReason == nil || !strings.Contains(*c.UnsupportedReason, "injected read failure") {
			return fmt.Errorf("%w: unsupportedReason %v, want the error of the read", errUnexpected, c.UnsupportedReason)
		}

		return nil
	}

	return fmt.Errorf("%w: What-If reports no change for %s", errUnexpected, name)
}
