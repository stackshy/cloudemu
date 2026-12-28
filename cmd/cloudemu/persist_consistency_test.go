//go:build unix

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/eventgrid/armeventgrid/v2"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	cwltypes "github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs/types"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	awseks "github.com/aws/aws-sdk-go-v2/service/eks"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	"github.com/aws/aws-sdk-go-v2/service/kinesis"
	kinesistypes "github.com/aws/aws-sdk-go-v2/service/kinesis/types"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/smithy-go/middleware"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// Budgets of the persistence consistency tests: each test's context ends
// there.
const (
	getWriteBudget     = 2 * time.Minute
	longRequestsBudget = 2 * time.Minute
	kubectlExecBudget  = 5 * time.Minute
)

const getWriteCIDR = "10.90.0.0/16"

// TestWritesDuringGetAreSaved: EC2's query protocol also takes a GET, so a
// write can come with no body. A signed GET CreateVpc reaches the state file
// like any other write and survives a crash.
func TestWritesDuringGetAreSaved(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), getWriteBudget)
	defer cancel()

	inst := servetest.Start(t, servetest.WithLeg(servetest.LegAWS), servetest.WithProviders(servetest.AWS),
		servetest.WithPersist("scheduled"), servetest.WithFlags("--persist-interval", "150ms"))

	since := time.Now()

	q := url.Values{"Action": {"CreateVpc"}, "Version": {"2016-11-15"}, "CidrBlock": {getWriteCIDR}}
	if err := signedEC2Get(ctx, inst, q); err != nil {
		t.Fatal(err)
	}

	inst.WaitSaved(since)
	inst.Restart(servetest.StopCrash)

	out, err := awsEC2(inst).DescribeVpcs(ctx, &ec2.DescribeVpcsInput{})
	if err != nil {
		t.Fatalf("DescribeVpcs after the crash restart: %v", err)
	}

	for _, v := range out.Vpcs {
		if aws.ToString(v.CidrBlock) == getWriteCIDR {
			return
		}
	}

	t.Fatalf("no VPC %s after the crash restart: the GET write was not saved", getWriteCIDR)
}

// signedEC2Get sends an EC2 query action as a GET signed with SigV4, as the
// SDKs of other languages and curl --aws-sigv4 can.
func signedEC2Get(ctx context.Context, inst *servetest.Instance, q url.Values) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, inst.URL[servetest.AWS]+"/?"+q.Encode(), http.NoBody)
	if err != nil {
		return err
	}

	empty := sha256.Sum256(nil)
	if err := v4.NewSigner().SignHTTP(ctx, aws.Credentials{AccessKeyID: "test", SecretAccessKey: "test"}, req,
		hex.EncodeToString(empty[:]), "ec2", awsRegion, time.Now()); err != nil {
		return err
	}

	resp, err := inst.HTTPClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}

	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "<vpcId>") {
		return fmt.Errorf("%w: GET %s = %d: %s", errStatus, q.Get("Action"), resp.StatusCode, body)
	}

	return nil
}

// snapshotBudget is how much longer GET /_cloudemu/snapshot may take while
// long requests are open than with none. The export itself carries the
// download's 16 MiB body, which takes longer than that through Docker's port
// forwarding, so the time without long requests is the base.
const snapshotBudget = time.Second

// longRequestsSettle lets the requests that have no first answer yet reach
// their handlers.
const longRequestsSettle = 500 * time.Millisecond

// longRequest opens one request that stays open until ctx ends. Requests that
// answer at once are open when it returns; the others run on wg.
type longRequest func(ctx context.Context, inst *servetest.Instance, wg *sync.WaitGroup) error

// TestLongRequestsDoNotBlockSnapshot: requests that stay open for a long time
// (an SQS long poll, a Kinesis subscription, a Logs Live Tail session, a
// Kubernetes watch, an upload whose body trickles in and a download the
// client stops reading) do not hold up GET /_cloudemu/snapshot.
func TestLongRequestsDoNotBlockSnapshot(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), longRequestsBudget)
	defer cancel()

	inst := servetest.Start(t, servetest.WithLeg(servetest.LegOther), servetest.WithProviders(servetest.AWS, servetest.K8s))

	if err := putStalledObject(ctx, inst); err != nil {
		t.Fatal(err)
	}

	base, err := timeSnapshot(ctx, inst)
	if err != nil {
		t.Fatalf("GET /_cloudemu/snapshot: %v", err)
	}

	held, release := context.WithCancel(ctx)

	var wg sync.WaitGroup

	defer func() {
		release()
		wg.Wait()
	}()

	for _, open := range []struct {
		name string
		fn   longRequest
	}{
		{"sqs-long-poll", holdSQSReceive},
		{"kinesis-subscribe-to-shard", holdKinesisSubscription},
		{"logs-live-tail", holdLiveTail},
		{"k8s-watch", holdWatch},
		{"s3-trickled-upload", holdTrickledUpload},
		{"s3-stalled-download", holdStalledDownload},
	} {
		if err := open.fn(held, inst, &wg); err != nil {
			t.Fatalf("open %s: %v", open.name, err)
		}
	}

	time.Sleep(longRequestsSettle)

	took, err := timeSnapshot(ctx, inst)
	if err != nil {
		t.Fatalf("GET /_cloudemu/snapshot with long requests open: %v", err)
	}

	if took > base+snapshotBudget {
		t.Fatalf("GET /_cloudemu/snapshot took %s with long requests open and %s without, want at most %s more",
			took, base, snapshotBudget)
	}
}

func timeSnapshot(ctx context.Context, inst *servetest.Instance) (time.Duration, error) {
	start := time.Now()
	_, err := inst.Admin().Export(ctx)

	return time.Since(start), err
}

const (
	// latencyDelay is the serve latency and the chaos delay of
	// TestLatencyDoesNotBlockSnapshot. It is far above snapshotBudget.
	latencyDelay  = 5 * time.Second
	latencyBudget = 2 * time.Minute
)

// TestLatencyDoesNotBlockSnapshot: a request that sleeps, for serve --latency
// or for a chaos scenario, does not hold up GET /_cloudemu/snapshot.
func TestLatencyDoesNotBlockSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name  string
		flags []string
		chaos *servetest.Scenario
	}{
		{name: "serve latency", flags: []string{"--latency", latencyDelay.String()}},
		{name: "chaos delay", chaos: &servetest.Scenario{
			Scenario: "latency", Cloud: "aws", Service: "messagequeue", Latency: latencyDelay.String(), Duration: latencyBudget.String(),
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), latencyBudget)
			defer cancel()

			inst := servetest.Start(t, servetest.WithLeg(servetest.LegOther), servetest.WithProviders(servetest.AWS),
				servetest.WithFlags(tc.flags...))

			if tc.chaos != nil {
				if _, err := inst.Admin().Chaos(ctx, tc.chaos); err != nil {
					t.Fatal(err)
				}
			}

			start, done := time.Now(), make(chan error, 1)

			go func() {
				_, err := awsSQS(inst).CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: aws.String("slow")})
				done <- err
			}()

			time.Sleep(longRequestsSettle)

			took, err := timeSnapshot(ctx, inst)
			if err != nil || took > snapshotBudget {
				t.Errorf("GET /_cloudemu/snapshot during the sleep took %s with error %v, want at most %s", took, err, snapshotBudget)
			}

			if err := <-done; err != nil {
				t.Fatal(err)
			}

			if slept := time.Since(start); slept < latencyDelay {
				t.Fatalf("CreateQueue took %s, want at least the delay of %s", slept, latencyDelay)
			}
		})
	}
}

func holdSQSReceive(ctx context.Context, inst *servetest.Instance, wg *sync.WaitGroup) error {
	c := awsSQS(inst)

	q, err := c.CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: aws.String("long-poll")})
	if err != nil {
		return err
	}

	wg.Go(func() {
		_, _ = c.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{QueueUrl: q.QueueUrl, WaitTimeSeconds: 20})
	})

	return nil
}

func holdKinesisSubscription(ctx context.Context, inst *servetest.Instance, wg *sync.WaitGroup) error {
	c := kinesis.NewFromConfig(sdkconfig.AWS(inst.URL[servetest.AWS], awsRegion, "test", "test", ""),
		func(o *kinesis.Options) { o.HTTPClient = streamingClient() })

	if _, err := c.CreateStream(ctx, &kinesis.CreateStreamInput{StreamName: aws.String("held"), ShardCount: aws.Int32(1)}); err != nil {
		return err
	}

	sum, err := c.DescribeStreamSummary(ctx, &kinesis.DescribeStreamSummaryInput{StreamName: aws.String("held")})
	if err != nil {
		return err
	}

	reg, err := c.RegisterStreamConsumer(ctx, &kinesis.RegisterStreamConsumerInput{
		StreamARN: sum.StreamDescriptionSummary.StreamARN, ConsumerName: aws.String("held"),
	})
	if err != nil {
		return err
	}

	shards, err := c.ListShards(ctx, &kinesis.ListShardsInput{StreamName: aws.String("held")})
	if err != nil {
		return err
	}

	out, err := c.SubscribeToShard(ctx, &kinesis.SubscribeToShardInput{
		ConsumerARN: reg.Consumer.ConsumerARN, ShardId: shards.Shards[0].ShardId,
		StartingPosition: &kinesistypes.StartingPosition{Type: kinesistypes.ShardIteratorTypeLatest},
	})
	if err != nil {
		return err
	}

	stream := out.GetStream()
	wg.Go(func() { drainUntil(ctx, stream.Events(), stream.Close) })

	return nil
}

func holdLiveTail(ctx context.Context, inst *servetest.Instance, wg *sync.WaitGroup) error {
	c := cloudwatchlogs.NewFromConfig(sdkconfig.AWS(inst.URL[servetest.AWS], awsRegion, "test", "test", ""),
		func(o *cloudwatchlogs.Options) {
			o.HTTPClient = streamingClient()
			o.APIOptions = append(o.APIOptions, noHostPrefix)
		})

	if _, err := c.CreateLogGroup(ctx, &cloudwatchlogs.CreateLogGroupInput{LogGroupName: aws.String("/held")}); err != nil {
		return err
	}

	groups, err := c.DescribeLogGroups(ctx, &cloudwatchlogs.DescribeLogGroupsInput{LogGroupNamePrefix: aws.String("/held")})
	if err != nil {
		return err
	}

	out, err := c.StartLiveTail(ctx, &cloudwatchlogs.StartLiveTailInput{
		LogGroupIdentifiers: []string{aws.ToString(groups.LogGroups[0].LogGroupArn)},
	})
	if err != nil {
		return err
	}

	stream := out.GetStream()

	if _, ok := (<-stream.Events()).(*cwltypes.StartLiveTailResponseStreamMemberSessionStart); !ok {
		stream.Close()

		return fmt.Errorf("%w: Live Tail did not start: %v", errUnexpected, stream.Err())
	}

	wg.Go(func() { drainUntil(ctx, stream.Events(), stream.Close) })

	return nil
}

// drainUntil reads an event stream until it ends, and closes it when ctx ends.
func drainUntil[E any](ctx context.Context, events <-chan E, closeStream func() error) {
	stop := context.AfterFunc(ctx, func() { _ = closeStream() })
	defer stop()

	for range events {
	}
}

// noHostPrefix keeps the Live Tail request on the listener's own host: the
// SDK puts "streaming-" in front of the host, and 127.0.0.1 has no such name.
func noHostPrefix(s *middleware.Stack) error {
	return s.Initialize.Add(middleware.InitializeMiddlewareFunc("cloudemuNoHostPrefix",
		func(ctx context.Context, in middleware.InitializeInput, next middleware.InitializeHandler) (
			middleware.InitializeOutput, middleware.Metadata, error,
		) {
			return next.HandleInitialize(smithyhttp.DisableEndpointHostPrefix(ctx, true), in)
		}), middleware.Before)
}

// streamingClient is the HTTP client of the event-stream calls. It hides the
// request body's WriteTo: the SDK closes the body as soon as the response
// headers arrive, and net/http's write loop would then fail with EOF and close
// the connection under the open stream.
func streamingClient() *http.Client {
	return &http.Client{Transport: readOnlyBody{http.DefaultTransport.(*http.Transport).Clone()}}
}

type readOnlyBody struct{ http.RoundTripper }

func (t readOnlyBody) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body == nil || r.Body == http.NoBody {
		return t.RoundTripper.RoundTrip(r)
	}

	r2 := r.Clone(r.Context())
	r2.Body = struct {
		io.Reader
		io.Closer
	}{r.Body, r.Body}

	return t.RoundTripper.RoundTrip(r2)
}

func holdWatch(ctx context.Context, inst *servetest.Instance, wg *sync.WaitGroup) error {
	cfg, err := eksCluster(ctx, inst, "held-watch")
	if err != nil {
		return err
	}

	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return err
	}

	w, err := cs.CoreV1().ConfigMaps(metav1.NamespaceDefault).Watch(ctx, metav1.ListOptions{})
	if err != nil {
		return err
	}

	wg.Go(func() {
		<-ctx.Done()
		w.Stop()
	})

	return nil
}

// trickleBytes is how much of the upload arrives before it stalls; the
// request announces twice as much.
const trickleBytes = 64 << 10

func holdTrickledUpload(ctx context.Context, inst *servetest.Instance, wg *sync.WaitGroup) error {
	c := awsS3(inst)

	if _, err := c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String("held-upload")}); err != nil {
		return err
	}

	signed, err := s3.NewPresignClient(c).PresignPutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String("held-upload"), Key: aws.String("trickled"),
	})
	if err != nil {
		return err
	}

	pr, pw := io.Pipe()

	req, err := http.NewRequestWithContext(ctx, signed.Method, signed.URL, pr)
	if err != nil {
		return err
	}

	req.ContentLength = 2 * trickleBytes

	for k, v := range signed.SignedHeader {
		req.Header[k] = v
	}

	wg.Go(func() {
		if _, err := pw.Write(make([]byte, trickleBytes)); err != nil {
			return
		}

		<-ctx.Done()
		pw.CloseWithError(ctx.Err())
	})

	wg.Go(func() {
		resp, err := inst.HTTPClient().Do(req)
		if err == nil {
			resp.Body.Close()
		}
	})

	return nil
}

// stalledBytes is large enough that the server blocks writing it to a client
// that does not read.
const stalledBytes = 16 << 20

// putStalledObject stores the object the stalled download reads.
func putStalledObject(ctx context.Context, inst *servetest.Instance) error {
	c := awsS3(inst)

	if _, err := c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String("held-download")}); err != nil {
		return err
	}

	_, err := c.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String("held-download"), Key: aws.String("big"), Body: bytes.NewReader(make([]byte, stalledBytes)),
	})

	return err
}

func holdStalledDownload(ctx context.Context, inst *servetest.Instance, wg *sync.WaitGroup) error {
	out, err := awsS3(inst).GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String("held-download"), Key: aws.String("big")})
	if err != nil {
		return err
	}

	wg.Go(func() {
		<-ctx.Done()
		out.Body.Close()
	})

	return nil
}

const (
	execCluster   = "exec-persist"
	execPod       = "exec-pod"
	execRounds    = 3
	execSaveEvery = "150ms"
)

// TestKubectlExecWithPersistence: real kubectl exec sessions run while
// --persist saves every 150 ms. The saves made around the sessions succeed:
// the ConfigMaps written between sessions are back after a crash restart.
func TestKubectlExecWithPersistence(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), kubectlExecBudget)
	defer cancel()

	inst := servetest.Start(t, servetest.WithLeg(servetest.LegOther), servetest.WithProviders(servetest.AWS, servetest.K8s),
		servetest.WithPersist("scheduled"), servetest.WithFlags("--persist-interval", execSaveEvery))
	awsc := awsCLI(t, inst)
	kubectl := cli{path: servetest.RequireTool(t, "kubectl"), env: awsc.env}

	if _, err := awsc.ok(ctx, "eks", "create-cluster", "--name", execCluster, "--role-arn", "arn:aws:iam::000000000000:role/eks-cluster",
		"--resources-vpc-config", "subnetIds=subnet-1"); err != nil {
		t.Fatal(err)
	}

	if _, err := awsc.ok(ctx, "eks", "update-kubeconfig", "--name", execCluster); err != nil {
		t.Fatal(err)
	}

	if _, err := kubectl.ok(ctx, "run", execPod, "--image=nginx:1.27", "--restart=Never"); err != nil {
		t.Fatal(err)
	}

	if _, err := kubectl.ok(ctx, "wait", "--for=jsonpath={.status.phase}=Running", "pod/"+execPod, "--timeout=60s"); err != nil {
		t.Fatal(err)
	}

	since := time.Now()

	for i := range execRounds {
		if _, err := kubectl.ok(ctx, "create", "configmap", fmt.Sprintf("exec-%d", i), "--from-literal=round="+fmt.Sprint(i)); err != nil {
			t.Fatal(err)
		}

		out, err := kubectl.ok(ctx, "exec", execPod, "--", "echo", "persisted")
		if err != nil {
			t.Fatal(err)
		}

		if !strings.Contains(out, "cloudemu: exec echo persisted") {
			t.Fatalf("kubectl exec output = %q, want the echoed command", out)
		}
	}

	inst.WaitSaved(since)
	inst.Restart(servetest.StopCrash)

	// The kubeconfig from before the crash still works: the CA is saved state.
	for i := range execRounds {
		got, err := kubectl.ok(ctx, "get", "configmap", fmt.Sprintf("exec-%d", i), "-o", "jsonpath={.data.round}")
		if err != nil {
			t.Fatalf("after the crash restart: %v", err)
		}

		if got != fmt.Sprint(i) {
			t.Fatalf("configmap exec-%d round = %q after the crash restart, want %d", i, got, i)
		}
	}
}

// Sizes of the one-instant rows.
const (
	p10Snapshots     = 50
	p10Workers       = 4
	p18Snapshots     = 20
	eksExports       = 300
	eksWorkers       = 4
	childExports     = 300
	childWorkers     = 4
	raceExports      = 20
	churnPause       = 5 * time.Millisecond // keeps the state of a long churn small
	busyExportBudget = 10 * time.Second
	instantBudget    = 10 * time.Minute
)

var (
	// errOrphan means a snapshot holds a child whose parent it does not hold.
	errOrphan = errors.New("orphan in a snapshot")
	// errNoDataPlane means a snapshot holds a cluster and no data plane for it.
	errNoDataPlane = errors.New("no data plane in the snapshot")
	// errDeleting means a snapshot holds a resource that is being deleted.
	errDeleting = errors.New("resource in state Deleting in a snapshot")
)

// TestPersistConsistency holds the rows about what one snapshot contains.
func TestPersistConsistency(t *testing.T) {
	runServeRows(t, []serveRow{
		{
			Name: "P09", Leg: servetest.LegOther, Run: readsDoNotSave,
			Opts: []servetest.Option{
				servetest.WithProviders(servetest.AWS, servetest.Azure, servetest.OCI, servetest.K8s),
				servetest.WithPersist("scheduled"), servetest.WithFlags("--persist-interval", "1s"),
			},
		},
		{
			Name: "P10", Leg: servetest.LegOther, Run: snapshotsUnderChurn(p10Snapshots, p10Snapshots),
			Opts: []servetest.Option{servetest.WithProviders(servetest.AWS, servetest.Azure)},
		},
	})
}

const (
	p09Reads  = 200
	p09Run    = 5 * time.Second
	p09Settle = 3 * time.Second // three save intervals
	p09Wait   = 20 * time.Second
	p09Poll   = 100 * time.Millisecond
	p09Name   = "p09"
)

// readsDoNotSave: reads leave the state file as it is.
func readsDoNotSave(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	reads, err := p09Resources(ctx, inst)
	if err != nil {
		return err
	}

	before, err := settledStateFile(inst.StateFile)
	if err != nil {
		return err
	}

	for i := range p09Reads {
		if err := reads[i%len(reads)](); err != nil {
			return fmt.Errorf("read %d: %w", i, err)
		}

		time.Sleep(p09Run / p09Reads)
	}

	time.Sleep(p09Settle)

	after, err := os.Stat(inst.StateFile)
	if err != nil {
		return err
	}

	if !after.ModTime().Equal(before.ModTime()) {
		return fmt.Errorf("%w: mtime changed by %d reads: %s, then %s", errMismatch, p09Reads, before.ModTime(), after.ModTime())
	}

	return nil
}

// settledStateFile waits until the state file exists and no save has replaced
// it for p09Settle: on a busy machine the first save can take several intervals.
func settledStateFile(path string) (os.FileInfo, error) {
	var last os.FileInfo

	for since, deadline := time.Now(), time.Now().Add(p09Wait); time.Now().Before(deadline); time.Sleep(p09Poll) {
		fi, err := os.Stat(path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}

		if err != nil || last == nil || !fi.ModTime().Equal(last.ModTime()) {
			since = time.Now()
		}

		if err == nil {
			last = fi
		}

		if last != nil && time.Since(since) >= p09Settle {
			return last, nil
		}
	}

	return nil, fmt.Errorf("%w: %s was not saved and left alone within %s", errUnexpected, path, p09Wait)
}

// p09Resources creates a resource group, a VNet, a VCN and a ConfigMap, and
// returns a read of each.
func p09Resources(ctx context.Context, inst *servetest.Instance) ([]func() error, error) {
	if err := azureEnsureSubscription(ctx, inst); err != nil {
		return nil, err
	}

	groups, err := armresources.NewResourceGroupsClient(azureSubscription, sdkCred(), azureOpts(inst))
	if err != nil {
		return nil, err
	}

	if _, err := groups.CreateOrUpdate(ctx, p09Name, armresources.ResourceGroup{Location: to.Ptr("eastus")}, nil); err != nil {
		return nil, err
	}

	vnets, err := armnetwork.NewVirtualNetworksClient(azureSubscription, sdkCred(), azureOpts(inst))
	if err != nil {
		return nil, err
	}

	poll, err := vnets.BeginCreateOrUpdate(ctx, p09Name, p09Name, armnetwork.VirtualNetwork{
		Location: to.Ptr("eastus"),
		Properties: &armnetwork.VirtualNetworkPropertiesFormat{
			AddressSpace: &armnetwork.AddressSpace{AddressPrefixes: []*string{to.Ptr("10.9.0.0/16")}},
		},
	}, nil)
	if err != nil {
		return nil, err
	}

	if _, err := poll.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: time.Millisecond}); err != nil {
		return nil, err
	}

	env := &servetest.Env{Inst: inst}

	vcn, err := ociVCNCreate(ctx, env)
	if err != nil {
		return nil, err
	}

	cfg, err := eksCluster(ctx, inst, p09Name)
	if err != nil {
		return nil, err
	}

	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}

	maps := cs.CoreV1().ConfigMaps(metav1.NamespaceDefault)
	if _, err := maps.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: p09Name}}, metav1.CreateOptions{}); err != nil {
		return nil, err
	}

	return []func() error{
		func() error { _, err := groups.Get(ctx, p09Name, nil); return err },
		func() error { _, err := vnets.Get(ctx, p09Name, p09Name, nil); return err },
		func() error { _, err := ociVCNRead(ctx, env, vcn); return err },
		func() error { _, err := maps.Get(ctx, p09Name, metav1.GetOptions{}); return err },
	}, nil
}

// churnStep is one round of a churn worker: it creates a parent and a child
// and deletes both.
type churnStep func(ctx context.Context, worker, round int) error

// startChurn runs every step on n workers, round after round, until stop,
// which lets the rounds end and returns the first error.
func startChurn(ctx context.Context, n int, steps ...churnStep) (stop func() error) {
	var (
		over atomic.Bool
		wg   sync.WaitGroup
		errs = make(chan error, n*len(steps))
	)

	for s, step := range steps {
		for w := range n {
			wg.Go(func() {
				for round := 0; !over.Load(); round++ {
					if err := step(ctx, s*n+w, round); err != nil {
						errs <- fmt.Errorf("churn round %d: %w", round, err)

						return
					}
				}
			})
		}
	}

	return func() error {
		over.Store(true)
		wg.Wait()
		close(errs)

		return <-errs
	}
}

// exportState takes a snapshot. A server whose writers are busy answers 503
// and asks for a retry, as `cloudemu snapshot save` does.
func exportState(ctx context.Context, inst *servetest.Instance) ([]byte, error) {
	for deadline := time.Now().Add(busyExportBudget); ; {
		b, err := inst.Admin().Export(ctx)
		if err == nil || !strings.Contains(err.Error(), "writers busy") || time.Now().After(deadline) {
			return b, err
		}

		time.Sleep(100 * time.Millisecond)
	}
}

// churnedExports takes n snapshots of inst while steps run on workers. It
// returns the files in dir that hold them: together they are too large for the
// memory of a CI machine.
func churnedExports(ctx context.Context, dir string, inst *servetest.Instance, n, workers int, steps ...churnStep) ([]string, error) {
	for i, step := range steps {
		steps[i] = func(ctx context.Context, worker, round int) error {
			time.Sleep(churnPause)

			return step(ctx, worker, round)
		}
	}

	stop := startChurn(ctx, workers, steps...)

	files := make([]string, 0, n)

	for i := range n {
		b, err := exportState(ctx, inst)
		if err == nil {
			files = append(files, filepath.Join(dir, fmt.Sprintf("%04d.json", i)))
			err = os.WriteFile(files[i], b, 0o600)
		}

		if err != nil {
			return nil, errors.Join(err, stop())
		}
	}

	return files, stop()
}

// eachSnapshot calls check with the snapshot in each file.
func eachSnapshot(files []string, check func(state []byte) error) error {
	for i, file := range files {
		state, err := os.ReadFile(file)
		if err == nil {
			err = check(state)
		}

		if err != nil {
			return fmt.Errorf("snapshot %d: %w", i, err)
		}
	}

	return nil
}

// snapshotsUnderChurn returns the row of P10 and J09: snapshots taken while a
// VPC with a subnet and a resource group with a VNet come and go restore into
// a second instance with no child whose parent is missing. pr snapshots in a
// pull request, large ones under CLOUDEMU_SCALE=1.
func snapshotsUnderChurn(pr, large int) func(t *testing.T, inst *servetest.Instance) error {
	return func(t *testing.T, inst *servetest.Instance) error {
		ctx, cancel := context.WithTimeout(t.Context(), instantBudget)
		defer cancel()

		azure, err := newAzureClients(ctx, inst)
		if err != nil {
			return err
		}

		files, err := churnedExports(ctx, t.TempDir(), inst, servetest.Size(pr, large), p10Workers, vpcChurn(awsEC2(inst)), vnetChurn(azure))
		if err != nil {
			return err
		}

		second := servetest.Start(t, servetest.WithLeg(servetest.LegOther), servetest.WithProviders(servetest.AWS, servetest.Azure))

		return eachSnapshot(files, func(state []byte) error {
			if err := restoreState(ctx, second, state); err != nil {
				return err
			}

			return errors.Join(noOrphanSubnet(ctx, awsEC2(second)), noOrphanInGroups(ctx, second))
		})
	}
}

func vpcChurn(c *ec2.Client) churnStep {
	return func(ctx context.Context, worker, _ int) error {
		cidr := func(mask int) *string { return aws.String(fmt.Sprintf("10.%d.0.0/%d", worker, mask)) }

		v, err := c.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: cidr(16)})
		if err != nil {
			return err
		}

		s, err := c.CreateSubnet(ctx, &ec2.CreateSubnetInput{VpcId: v.Vpc.VpcId, CidrBlock: cidr(24)})
		if err != nil {
			return err
		}

		if _, err := c.DeleteSubnet(ctx, &ec2.DeleteSubnetInput{SubnetId: s.Subnet.SubnetId}); err != nil {
			return err
		}

		_, err = c.DeleteVpc(ctx, &ec2.DeleteVpcInput{VpcId: v.Vpc.VpcId})

		return err
	}
}

func vnetChurn(c *azureClients) churnStep {
	return func(ctx context.Context, worker, round int) error {
		rg := fmt.Sprintf("rg-churn-%d-%d", worker, round)
		if err := c.group(ctx, rg); err != nil {
			return err
		}

		if err := c.vnet(ctx, rg, "vnet"); err != nil {
			return err
		}

		return c.deleteGroup(ctx, rg)
	}
}

func (c *azureClients) deleteGroup(ctx context.Context, rg string) error {
	poller, err := c.groups.BeginDelete(ctx, rg, nil)
	if err != nil {
		return fmt.Errorf("delete resource group %s: %w", rg, err)
	}

	_, err = poller.PollUntilDone(ctx, nil)

	return err
}

func noOrphanSubnet(ctx context.Context, c *ec2.Client) error {
	vpcs, err := c.DescribeVpcs(ctx, &ec2.DescribeVpcsInput{})
	if err != nil {
		return err
	}

	subnets, err := c.DescribeSubnets(ctx, &ec2.DescribeSubnetsInput{})
	if err != nil {
		return err
	}

	have := map[string]bool{}
	for _, v := range vpcs.Vpcs {
		have[aws.ToString(v.VpcId)] = true
	}

	for _, s := range subnets.Subnets {
		if !have[aws.ToString(s.VpcId)] {
			return fmt.Errorf("%w: subnet %s of the missing VPC %s", errOrphan, aws.ToString(s.SubnetId), aws.ToString(s.VpcId))
		}
	}

	return nil
}

// groupMember is a listed ARM resource: its id and provisioning state.
type groupMember struct{ id, state string }

// noOrphanInGroups lists the storage accounts, VNets, Service Bus namespaces
// and Event Grid topics of inst. Each one's resource group exists and none is
// being deleted.
func noOrphanInGroups(ctx context.Context, inst *servetest.Instance) error {
	c, err := newAzureClients(ctx, inst)
	if err != nil {
		return err
	}

	groups := map[string]bool{}

	for p := c.groups.NewListPager(nil); p.More(); {
		page, err := p.NextPage(ctx)
		if err != nil {
			return err
		}

		for _, g := range page.Value {
			groups[strings.ToLower(*g.Name)] = true

			if g.Properties != nil && *g.Properties.ProvisioningState == "Deleting" {
				return fmt.Errorf("%w: %s", errDeleting, *g.ID)
			}
		}
	}

	members, err := c.members(ctx, inst)
	if err != nil {
		return err
	}

	for _, m := range members {
		if m.state == "Deleting" {
			return fmt.Errorf("%w: %s", errDeleting, m.id)
		}

		// /subscriptions/{sub}/resourceGroups/{rg}/...
		if part := strings.Split(m.id, "/"); len(part) < 5 || !groups[strings.ToLower(part[4])] {
			return fmt.Errorf("%w: %s of a missing resource group", errOrphan, m.id)
		}
	}

	return nil
}

func (c *azureClients) members(ctx context.Context, inst *servetest.Instance) (out []groupMember, err error) {
	for p := c.accounts.NewListPager(nil); p.More(); {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, err
		}

		for _, a := range page.Value {
			out = append(out, groupMember{*a.ID, string(*a.Properties.ProvisioningState)})
		}
	}

	for p := c.vnets.NewListAllPager(nil); p.More(); {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, err
		}

		for _, v := range page.Value {
			out = append(out, groupMember{*v.ID, string(*v.Properties.ProvisioningState)})
		}
	}

	for p := c.sbus.NewListPager(nil); p.More(); {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, err
		}

		for _, n := range page.Value {
			out = append(out, groupMember{*n.ID, *n.Properties.ProvisioningState})
		}
	}

	topics, err := eventGridTopics(inst)
	if err != nil {
		return nil, err
	}

	for p := topics.NewListBySubscriptionPager(nil); p.More(); {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, err
		}

		for _, tp := range page.Value {
			out = append(out, groupMember{*tp.ID, string(*tp.Properties.ProvisioningState)})
		}
	}

	return out, nil
}

func eventGridTopics(inst *servetest.Instance) (*armeventgrid.TopicsClient, error) {
	return armeventgrid.NewTopicsClient(azureSub, sdkconfig.AzureCredential(), azureOpts(inst))
}

// TestRGDeleteNeverSnapshotsDeleting is row P18: snapshots taken while the
// delete of a resource group removes its storage account, VNet and Service Bus
// namespace hold neither a resource whose group is gone nor one in state
// Deleting.
func TestRGDeleteNeverSnapshotsDeleting(t *testing.T) {
	servetest.SkipInShort(t, "builds and execs a binary")

	on := servetest.Options(servetest.WithLeg(servetest.LegAzure), servetest.WithProviders(servetest.Azure))
	inst := servetest.Start(t, on)

	servetest.Expect(t, nil, "P18", func() error {
		ctx, cancel := context.WithTimeout(t.Context(), instantBudget)
		defer cancel()

		states, err := exportsDuringGroupDelete(ctx, inst, p18Snapshots)
		if err != nil {
			return err
		}

		second := servetest.Start(t, on)

		for i, state := range states {
			if err := restoreState(ctx, second, state); err != nil {
				return fmt.Errorf("snapshot %d: %w", i, err)
			}

			if err := noOrphanInGroups(ctx, second); err != nil {
				return fmt.Errorf("snapshot %d: %w", i, err)
			}
		}

		return nil
	})
}

// exportsDuringGroupDelete deletes one filled resource group after the other
// and returns the snapshots taken while a delete ran, n or more.
func exportsDuringGroupDelete(ctx context.Context, inst *servetest.Instance, n int) (states [][]byte, err error) {
	c, err := newAzureClients(ctx, inst)
	if err != nil {
		return nil, err
	}

	for i := 0; len(states) < n; i++ {
		rg := fmt.Sprintf("rg-p18-%d", i)

		if err := c.group(ctx, rg); err != nil {
			return nil, err
		}

		if err := errors.Join(c.storageAccount(ctx, rg, fmt.Sprintf("p18account%d", i)), c.vnet(ctx, rg, "p18-vnet"),
			c.serviceBus(ctx, rg, fmt.Sprintf("p18-bus-ns-%d", i))); err != nil {
			return nil, err
		}

		deleted := make(chan error, 1)
		go func() { deleted <- c.deleteGroup(ctx, rg) }()

		for running := true; running; {
			b, err := exportState(ctx, inst)
			if err != nil {
				return nil, errors.Join(err, <-deleted)
			}

			states = append(states, b)

			select {
			case err := <-deleted:
				if err != nil {
					return nil, err
				}

				running = false
			default:
			}
		}
	}

	return states, nil
}

// TestEKSClusterAndDataPlaneOneInstant: a snapshot taken while EKS clusters
// come and go holds the data plane of every cluster it holds.
func TestEKSClusterAndDataPlaneOneInstant(t *testing.T) {
	servetest.Heavy(t)

	inst := servetest.Start(t, servetest.WithLeg(servetest.LegOther), servetest.WithProviders(servetest.AWS, servetest.K8s))

	servetest.Expect(t, nil, "EKS and data plane", func() error {
		ctx, cancel := context.WithTimeout(t.Context(), instantBudget)
		defer cancel()

		files, err := churnedExports(ctx, t.TempDir(), inst, eksExports, eksWorkers, eksChurn(inst))
		if err != nil {
			return err
		}

		return eachSnapshot(files, everyClusterHasDataPlane)
	})
}

func eksChurn(inst *servetest.Instance) churnStep {
	c := awsEKS(inst) // one client keeps its connections

	return func(ctx context.Context, worker, round int) error {
		name := fmt.Sprintf("instant-%d-%d", worker, round)
		if _, err := c.CreateCluster(ctx, &awseks.CreateClusterInput{
			Name: aws.String(name), RoleArn: aws.String("arn:aws:iam::123456789012:role/eks"),
			ResourcesVpcConfig: &ekstypes.VpcConfigRequest{SubnetIds: []string{"subnet-a", "subnet-b"}},
		}); err != nil {
			return err
		}

		_, err := c.DeleteCluster(ctx, &awseks.DeleteClusterInput{Name: aws.String(name)})

		return err
	}
}

func everyClusterHasDataPlane(state []byte) error {
	var snap struct {
		Providers map[string]struct {
			EKS struct {
				State struct {
					Clusters map[string]json.RawMessage `json:"clusters"`
					K8sUIDs  map[string]string          `json:"k8sUids"`
				} `json:"state"`
			} `json:"eks"`
			DataPlane struct {
				State struct {
					Clusters map[string]json.RawMessage `json:"clusters"`
				} `json:"state"`
			} `json:"dataplane"`
		} `json:"providers"`
	}

	if err := json.Unmarshal(state, &snap); err != nil {
		return err
	}

	eks, plane := snap.Providers["aws@"+awsRegion].EKS.State, snap.Providers["kubernetes"].DataPlane.State

	for name := range eks.Clusters {
		uid := eks.K8sUIDs[name]
		if _, ok := plane.Clusters[uid]; uid == "" || !ok {
			return fmt.Errorf("%w: cluster %s (uid %q)", errNoDataPlane, name, uid)
		}
	}

	return nil
}

// TestSnapshotNeverHoldsChildWithoutParent: snapshots taken while Event Grid
// topics with their resource group and Lambda mappings with their queue come
// and go hold the parent of each child, with and without background saves.
func TestSnapshotNeverHoldsChildWithoutParent(t *testing.T) {
	servetest.Heavy(t)

	for name, opts := range map[string][]servetest.Option{
		"without persist": nil,
		"with persist":    {servetest.WithPersist("scheduled"), servetest.WithFlags("--persist-interval", "150ms")},
	} {
		t.Run(name, func(t *testing.T) {
			on := servetest.Options(servetest.WithLeg(servetest.LegOther), servetest.WithProviders(servetest.AWS, servetest.Azure))
			inst := servetest.Start(t, append(opts, on)...)

			servetest.Expect(t, nil, name, func() error {
				return childrenKeepParents(t, inst, on)
			})
		})
	}
}

func childrenKeepParents(t *testing.T, inst *servetest.Instance, on servetest.Option) error {
	ctx, cancel := context.WithTimeout(t.Context(), instantBudget)
	defer cancel()

	topics, err := topicChurn(ctx, inst)
	if err != nil {
		return err
	}

	mappings, err := mappingChurn(ctx, inst)
	if err != nil {
		return err
	}

	files, err := churnedExports(ctx, t.TempDir(), inst, childExports, childWorkers, topics, mappings)
	if err != nil {
		return err
	}

	second := servetest.Start(t, on)

	return eachSnapshot(files, func(state []byte) error {
		if err := restoreState(ctx, second, state); err != nil {
			return err
		}

		return errors.Join(noOrphanInGroups(ctx, second), noOrphanMapping(ctx, second))
	})
}

func topicChurn(ctx context.Context, inst *servetest.Instance) (churnStep, error) {
	c, err := newAzureClients(ctx, inst)
	if err != nil {
		return nil, err
	}

	topics, err := eventGridTopics(inst)
	if err != nil {
		return nil, err
	}

	return func(ctx context.Context, worker, round int) error {
		rg := fmt.Sprintf("rg-topic-%d-%d", worker, round)
		if err := c.group(ctx, rg); err != nil {
			return err
		}

		poller, err := topics.BeginCreateOrUpdate(ctx, rg, "topic-"+rg, armeventgrid.Topic{Location: to.Ptr("eastus")}, nil)
		if err != nil {
			return err
		}

		if _, err := poller.PollUntilDone(ctx, nil); err != nil {
			return err
		}

		return c.deleteGroup(ctx, rg)
	}, nil
}

func mappingChurn(ctx context.Context, inst *servetest.Instance) (churnStep, error) {
	const fn = "instant-fn"

	zip, err := layerFunctionZip()
	if err != nil {
		return nil, err
	}

	lc, qc := awsLambda(inst), awsSQS(inst)

	if _, err := lc.CreateFunction(ctx, &lambda.CreateFunctionInput{
		FunctionName: aws.String(fn), Role: aws.String("arn:aws:iam::000000000000:role/fn"), Handler: aws.String("index.handler"),
		Runtime: lambdatypes.RuntimePython312, Code: &lambdatypes.FunctionCode{ZipFile: zip},
	}); err != nil {
		return nil, err
	}

	return func(ctx context.Context, worker, round int) error {
		name := fmt.Sprintf("instant-%d-%d", worker, round)

		q, err := qc.CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: aws.String(name)})
		if err != nil {
			return err
		}

		m, err := lc.CreateEventSourceMapping(ctx, &lambda.CreateEventSourceMappingInput{
			FunctionName: aws.String(fn), EventSourceArn: aws.String("arn:aws:sqs:" + awsRegion + ":000000000000:" + name),
		})
		if err != nil {
			return err
		}

		if _, err := lc.DeleteEventSourceMapping(ctx, &lambda.DeleteEventSourceMappingInput{UUID: m.UUID}); err != nil {
			return err
		}

		_, err = qc.DeleteQueue(ctx, &sqs.DeleteQueueInput{QueueUrl: q.QueueUrl})

		return err
	}, nil
}

func noOrphanMapping(ctx context.Context, inst *servetest.Instance) error {
	queues, err := awsSQS(inst).ListQueues(ctx, &sqs.ListQueuesInput{})
	if err != nil {
		return err
	}

	have := map[string]bool{}
	for _, u := range queues.QueueUrls {
		have[u[strings.LastIndex(u, "/")+1:]] = true
	}

	maps, err := awsLambda(inst).ListEventSourceMappings(ctx, &lambda.ListEventSourceMappingsInput{})
	if err != nil {
		return err
	}

	for _, m := range maps.EventSourceMappings {
		arn := aws.ToString(m.EventSourceArn)
		if !have[arn[strings.LastIndex(arn, ":")+1:]] {
			return fmt.Errorf("%w: event source mapping %s of the missing queue %s", errOrphan, aws.ToString(m.UUID), arn)
		}
	}

	return nil
}

// TestCaptureUnderLoadRace: snapshots and background saves while requests of
// every kind above write. Start's log scan fails the test on a data race that a
// serve built with -race (CLOUDEMU_SERVE_RACE=1) reports.
func TestCaptureUnderLoadRace(t *testing.T) {
	servetest.Heavy(t)

	inst := servetest.Start(t, servetest.WithLeg(servetest.LegOther),
		servetest.WithProviders(servetest.AWS, servetest.Azure, servetest.K8s),
		servetest.WithPersist("scheduled"), servetest.WithFlags("--persist-interval", "150ms"))

	ctx, cancel := context.WithTimeout(t.Context(), instantBudget)
	defer cancel()

	azure, err := newAzureClients(ctx, inst)
	if err != nil {
		t.Fatal(err)
	}

	mappings, err := mappingChurn(ctx, inst)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := churnedExports(ctx, t.TempDir(), inst, raceExports, childWorkers,
		vpcChurn(awsEC2(inst)), vnetChurn(azure), eksChurn(inst), mappings); err != nil {
		t.Fatal(err)
	}
}
