//go:build unix

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	cwltypes "github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs/types"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/kinesis"
	kinesistypes "github.com/aws/aws-sdk-go-v2/service/kinesis/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/smithy-go/middleware"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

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
	endpoint, err := eksCluster(ctx, inst, "held-watch")
	if err != nil {
		return err
	}

	cs, err := k8sClientset(ctx, inst, endpoint, "")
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

	// The serving CA changes on each start while the cluster still advertises
	// the first one (A12), so kubectl trusts the CA the listener presents now.
	ca, err := inst.K8sPresentedCA(ctx)
	if err != nil {
		t.Fatal(err)
	}

	caFile := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caFile, ca, 0o600); err != nil {
		t.Fatal(err)
	}

	for i := range execRounds {
		got, err := kubectl.ok(ctx, "--certificate-authority", caFile, "get", "configmap", fmt.Sprintf("exec-%d", i), "-o", "jsonpath={.data.round}")
		if err != nil {
			t.Fatalf("after the crash restart: %v", err)
		}

		if got != fmt.Sprint(i) {
			t.Fatalf("configmap exec-%d round = %q after the crash restart, want %d", i, got, i)
		}
	}
}
