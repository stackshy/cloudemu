//go:build unix

package main

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"cloud.google.com/go/bigtable"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	pubsub "google.golang.org/api/pubsub/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// serveLatencyFlag is the --latency the C03 rows pass, and the least time
// every call must take.
const serveLatencyFlag = 50 * time.Millisecond

// wideLatencyFlag is the --latency of the rows that also time an answer that
// must not be delayed: wide enough that an undelayed call stays well below it.
const wideLatencyFlag = 150 * time.Millisecond

// adminTries is how many times the admin-exempt row times each health call.
// The fastest try counts, so one slow scheduling on a busy runner does not
// fail the row, while a delayed control plane is slow on every try.
const adminTries = 3

// TestServeLatency holds the --latency rows: every answer of an emulated API
// is delayed, including errors and the ones that reach no service, while the
// /_cloudemu control plane is not.
func TestServeLatency(t *testing.T) {
	latency := servetest.WithFlags("--latency", serveLatencyFlag.String())
	wide := servetest.WithFlags("--latency", wideLatencyFlag.String())

	runServeRows(t, []serveRow{
		{Name: "serve/latency", Leg: servetest.LegOther, Opts: []servetest.Option{latency}, Run: serveLatency},
		{
			Name: "serve/latency-on-rejected", Leg: servetest.LegOther,
			Opts: []servetest.Option{latency, servetest.WithEnforceAuth("")}, Run: serveLatencyOnRejected,
		},
		{
			Name: "serve/latency-error-answer", Leg: servetest.LegAWS,
			Opts: []servetest.Option{wide, servetest.WithProviders(servetest.AWS)}, Run: serveLatencyErrorAnswer,
		},
		{Name: "serve/latency-admin-exempt", Leg: servetest.LegOther, Opts: []servetest.Option{wide}, Run: serveLatencyAdminExempt},
		{
			Name: "serve/latency-k8s", Leg: servetest.LegOther,
			Opts: []servetest.Option{wide, servetest.WithProviders(servetest.AWS, servetest.K8s)}, Run: serveLatencyK8s,
		},
		{
			Name: "serve/latency-grpc", Leg: servetest.LegGCP,
			Opts: []servetest.Option{latency, servetest.WithProviders(servetest.GCP, servetest.GCPGRPC)},
			Gap:  &servetest.Gap{Issues: []string{"H2"}, Symptom: `took 0s`}, Run: serveLatencyGRPC,
		},
	})
}

// timedCall is one call a latency row times.
type timedCall struct {
	name string
	call func(ctx context.Context) error
}

// atLeastLatency runs each call and fails unless it succeeds (or answers as
// the call expects) and takes at least minimum.
func atLeastLatency(ctx context.Context, minimum time.Duration, calls []timedCall) error {
	for _, c := range calls {
		start := time.Now()

		if err := c.call(ctx); err != nil {
			return fmt.Errorf("%s: %w", c.name, err)
		}

		if d := time.Since(start); d < minimum {
			return fmt.Errorf("%w: %s took %v, want at least %v", errUnexpected, c.name, d, minimum)
		}
	}

	return nil
}

// serveLatency is C03: with --latency 50ms, SDK calls to AWS, Azure and GCP
// each take at least 50 ms.
func serveLatency(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	if err := ensureAzureSubscription(ctx, inst, azureSub); err != nil {
		return err
	}

	s3c := awsS3(inst)
	ddb := dynamodb.NewFromConfig(awsConfig(inst, "us-east-1", fakeAWSKey))

	ps, err := pubsub.NewService(ctx, gcpOpts(inst, "")...)
	if err != nil {
		return err
	}

	return atLeastLatency(ctx, serveLatencyFlag, []timedCall{
		{"s3 CreateBucket", func(ctx context.Context) error {
			_, err := s3c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String("c03-bucket")})
			return err
		}},
		{"s3 ListBuckets", func(ctx context.Context) error {
			_, err := s3c.ListBuckets(ctx, &s3.ListBucketsInput{})
			return err
		}},
		{"dynamodb ListTables", func(ctx context.Context) error {
			_, err := ddb.ListTables(ctx, &dynamodb.ListTablesInput{})
			return err
		}},
		{"azure resource group PUT", func(ctx context.Context) error {
			resp, err := rawCall(ctx, inst, http.MethodPut, armURL(inst, "/subscriptions/"+azureSub+"/resourcegroups/rg-c03", "2021-04-01"),
				`{"location":"eastus"}`, armHeaders())
			if err != nil {
				return err
			}

			return resp.want("resource group PUT", http.StatusOK, http.StatusCreated)
		}},
		{"pubsub topics create", func(ctx context.Context) error {
			_, err := ps.Projects.Topics.Create("projects/"+defaultProject+"/topics/c03", &pubsub.Topic{}).Context(ctx).Do()
			return err
		}},
	})
}

// serveLatencyOnRejected is C03c: under --enforce-auth the refusals of an
// unsigned AWS call and an Azure call without a token, and the answer to a
// route serve does not implement, each take at least 50 ms.
func serveLatencyOnRejected(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	if err := ensureAzureSubscription(ctx, inst, azureSub); err != nil {
		return err
	}

	raw := func(op, method, url, body string, header map[string]string, status ...int) func(context.Context) error {
		return func(ctx context.Context) error {
			resp, err := rawCall(ctx, inst, method, url, body, header)
			if err != nil {
				return err
			}

			return resp.want(op, status...)
		}
	}

	rg := "/subscriptions/" + azureSub + "/resourcegroups/rg-c03c"

	return atLeastLatency(ctx, serveLatencyFlag, []timedCall{
		{"unsigned s3 PUT", raw("unsigned s3 PUT", http.MethodPut, inst.URL[servetest.AWS]+"/c03c-bucket", "", nil,
			http.StatusForbidden)},
		{"azure PUT without a token", raw("azure PUT without a token", http.MethodPut, armURL(inst, rg, "2021-04-01"),
			`{"location":"eastus"}`, map[string]string{"Content-Type": "application/json"}, http.StatusUnauthorized)},
		{"azure resource group PUT", raw("azure resource group PUT", http.MethodPut, armURL(inst, rg, "2021-04-01"),
			`{"location":"eastus"}`, armHeaders(), http.StatusOK, http.StatusCreated)},
		{"unknown azure provider", raw("unknown azure provider", http.MethodPut,
			armURL(inst, rg+"/providers/Microsoft.Frob/things/x", "2023-01-01"), `{"location":"eastus"}`, armHeaders(),
			http.StatusNotImplemented)},
	})
}

// serveLatencyErrorAnswer: with --latency 150ms, an error answer is delayed
// too. HeadBucket on a missing bucket gets its 404 after at least 150 ms.
func serveLatencyErrorAnswer(t *testing.T, inst *servetest.Instance) error {
	s3c := awsS3(inst)

	return atLeastLatency(t.Context(), wideLatencyFlag, []timedCall{
		{"s3 HeadBucket on a missing bucket", func(ctx context.Context) error {
			_, err := s3c.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String("latency-missing-bucket")})
			return wantAPIError("HeadBucket", err, http.StatusNotFound, "NotFound")
		}},
	})
}

// serveLatencyAdminExempt: with --latency 150ms, GET /_cloudemu/health on
// every cloud listener answers in less than 150 ms. The delay is for the
// emulated cloud APIs, not the control plane.
func serveLatencyAdminExempt(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	for _, c := range []servetest.Cloud{servetest.AWS, servetest.Azure, servetest.GCP} {
		fastest := time.Duration(-1)

		for range adminTries {
			start := time.Now()

			resp, err := rawCall(ctx, inst, http.MethodGet, inst.URL[c]+"/_cloudemu/health", "", nil)
			if err != nil {
				return err
			}

			if err := resp.want(string(c)+" GET /_cloudemu/health", http.StatusOK); err != nil {
				return err
			}

			if d := time.Since(start); fastest < 0 || d < fastest {
				fastest = d
			}
		}

		if fastest >= wideLatencyFlag {
			return fmt.Errorf("%w: %s GET /_cloudemu/health took %v at best, want less than %v",
				errUnexpected, c, fastest, wideLatencyFlag)
		}
	}

	return nil
}

// latencyK8sCluster and latencyK8sConfigMap are what the k8s latency row
// creates before it times the list.
const (
	latencyK8sCluster   = "latency-eks"
	latencyK8sConfigMap = "latency-config"
)

// serveLatencyK8s: with --latency 150ms, a client-go List of ConfigMaps on
// an EKS cluster, sent to the Kubernetes listener, takes at least 150 ms and
// returns the ConfigMap created before it.
func serveLatencyK8s(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	endpoint, err := eksCluster(ctx, inst, latencyK8sCluster)
	if err != nil {
		return err
	}

	cs, err := k8sClientset(ctx, inst, endpoint, "")
	if err != nil {
		return err
	}

	if _, err := cs.CoreV1().ConfigMaps(metav1.NamespaceDefault).Create(ctx, &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: latencyK8sConfigMap},
		Data:       map[string]string{"k": "v"},
	}, metav1.CreateOptions{}); err != nil {
		return err
	}

	return atLeastLatency(ctx, wideLatencyFlag, []timedCall{
		{"kubernetes List ConfigMaps", func(ctx context.Context) error {
			list, err := cs.CoreV1().ConfigMaps(metav1.NamespaceDefault).List(ctx, metav1.ListOptions{})
			if err != nil {
				return err
			}

			for _, cm := range list.Items {
				if cm.Name == latencyK8sConfigMap {
					return nil
				}
			}

			return fmt.Errorf("%w: List ConfigMaps has no %s: %d items", errUnexpected, latencyK8sConfigMap, len(list.Items))
		}},
	})
}

// serveLatencyGRPC is C03b: with --latency 50ms, a Bigtable Admin call to the
// gRPC listener takes at least 50 ms. The fastest of a few calls counts, so
// dialing and a busy runner do not look like the delay. The error prints the
// whole delays seen: 0s when none was added.
func serveLatencyGRPC(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	ia, err := bigtable.NewInstanceAdminClient(ctx, defaultProject, sdkconfig.GCPGRPC(inst.URL[servetest.GCPGRPC], "")...)
	if err != nil {
		return err
	}
	defer ia.Close()

	fastest := time.Duration(-1)

	for range adminTries {
		start := time.Now()

		if _, err := ia.Instances(ctx); err != nil {
			return err
		}

		if d := time.Since(start); fastest < 0 || d < fastest {
			fastest = d
		}
	}

	if fastest < serveLatencyFlag {
		return fmt.Errorf("%w: bigtable ListInstances took %v, want >= %v", errUnexpected,
			fastest.Truncate(serveLatencyFlag), serveLatencyFlag)
	}

	return nil
}
