//go:build unix

package main

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestServeInject holds the rows of POST /_cloudemu/inject.
func TestServeInject(t *testing.T) {
	onAWS := []servetest.Option{servetest.WithProviders(servetest.AWS)}

	runServeRows(t, []serveRow{
		{
			Name: "serve/inject-s3-throttled/reached", Leg: servetest.LegAWS, Opts: onAWS,
			Gap: &servetest.Gap{Issues: []string{"H1"}, Symptom: `inject: 404`}, Run: injectS3Reached,
		},
		{
			Name: "serve/inject-s3-throttled/shape", Leg: servetest.LegAWS, Opts: onAWS,
			Gap: &servetest.Gap{Issues: []string{"H1", "F1"}, Symptom: `inject: 404`}, Run: injectS3Shape,
		},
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

	if err := inst.Admin().Inject(ctx, s3CreateBucketFault()); err != nil {
		return err
	}

	return wantAPIError("CreateBucket", call(), http.StatusServiceUnavailable, "SlowDown")
}

// injectProbe is a call a listener answers through one provider method, and
// the rule that selects that method.
type injectProbe struct {
	fault servetest.Fault
	call  faultCall
}

// injectProbes holds one probe per listener, and one for the OpenShift
// Cluster Manager routes the AWS listener serves from a provider of their own.
func injectProbes() map[string]injectProbe {
	return map[string]injectProbe{
		string(servetest.AWS): {servetest.Fault{Native: "s3", Operation: "CreateBucketWithOptions"}, s3CreateBuckets},
		awsOCMProbe:           {servetest.Fault{Native: "ocm", Operation: "GetCluster"}, ocmGetCluster},
		string(servetest.Azure): {
			servetest.Fault{Native: "vnet", Operation: "DescribeVPCs"}, armListVNets,
		},
		string(servetest.GCP):     {servetest.Fault{Cloud: "gcp", Service: "compute", Operation: "DescribeInstances"}, gcpListInstances},
		string(servetest.GCPGRPC): {servetest.Fault{Native: "bigtable", Operation: "CreateInstance"}, bigtableCreateInstances},
		string(servetest.OCI):     {servetest.Fault{Native: "objectstorage", Operation: "ListBucketsIn"}, ociListBuckets},
		string(servetest.K8s):     {servetest.Fault{Cloud: "kubernetes"}, k8sGetConfigMap},
	}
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

			servetest.Expect(t, &servetest.Gap{Issues: []string{"H1"}, Symptom: `inject: 404`}, "listener "+key, func() error {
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
