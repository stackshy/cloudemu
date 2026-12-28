//go:build unix

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/storage"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/eventgrid/armeventgrid/v2"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
)

// TestPersistRestorePolicy holds the rows that restore a bundle into a running
// server (POST /_cloudemu/snapshot, cloudemu snapshot load).
func TestPersistRestorePolicy(t *testing.T) {
	runPersistRows(t, persistRestoreRows())
}

// persistRestoreRows are the rows of TestPersistRestorePolicy.
func persistRestoreRows() []persistRow {
	return []persistRow{
		{label: "P05", leg: servetest.LegAWS, run: restoreCorruptService},
		{label: "P05-no-bodies", leg: servetest.LegAWS, run: restoreBundleWithoutBodies},
		{label: "P06", leg: servetest.LegOther, run: loadCorruptService},
		{label: "P12", leg: servetest.LegAWS, run: restoreUnknownService},
		{label: "P14", leg: servetest.LegOther, run: restoreStoppedProviders},
		{label: "P14-empty-sections", leg: servetest.LegOther, run: restoreEmptySectionsOfStoppedProviders},
		{
			label: "aws-unknown-region-key", leg: servetest.LegAWS,
			run: restoreUnknownAWSRegion,
		},
	}
}

const (
	liveBucket   = "restore-policy-live"
	liveKey      = "object.txt"
	liveBody     = "still here"
	liveQueue    = "restore-policy-queue"
	awsUSEast1   = "aws@us-east-1"
	corruptState = `"corrupt"`
)

// restoreCorruptService: a bundle with one bad service answers 400
// naming it, and the live state is what it was.
func restoreCorruptService(t *testing.T, on servetest.Option) error {
	inst, before, err := startWithLiveState(t, on)
	if err != nil {
		return err
	}

	bad, err := editServices(t.Context(), before, awsUSEast1, func(s persist.Segments) { s["sqs"] = json.RawMessage(corruptState) })
	if err != nil {
		return err
	}

	return refusedRestore(t.Context(), inst, before, bad, "sqs")
}

// restoreUnknownService: a bundle with a service key this build does
// not know answers 400 naming it.
func restoreUnknownService(t *testing.T, on servetest.Option) error {
	inst, before, err := startWithLiveState(t, on)
	if err != nil {
		return err
	}

	bad, err := editServices(t.Context(), before, awsUSEast1, func(s persist.Segments) { s["s3renamed"] = json.RawMessage(`{}`) })
	if err != nil {
		return err
	}

	return refusedRestore(t.Context(), inst, before, bad, "s3renamed")
}

// loadCorruptService, on a running server: `cloudemu snapshot load` of
// the bundle of P05 exits non-zero naming the service, and the live state is
// what it was.
func loadCorruptService(t *testing.T, on servetest.Option) error {
	inst, before, err := startWithLiveState(t, on)
	if err != nil {
		return err
	}

	ctx := t.Context()

	if exit, err := inst.CLI(ctx, "snapshot", "save", "p06"); err != nil || exit.Code != 0 {
		return fmt.Errorf("%w: snapshot save: exit %d: %s: %w", errStatus, exit.Code, exit.Output, err)
	}

	path := filepath.Join(inst.Home, "snapshots", "p06.json")

	saved, err := os.ReadFile(path)
	if err != nil {
		return err
	}

	bad, err := editServices(t.Context(), saved, awsUSEast1, func(s persist.Segments) { s["sqs"] = json.RawMessage(corruptState) })
	if err != nil {
		return err
	}

	if err := os.WriteFile(path, bad, 0o600); err != nil {
		return err
	}

	exit, err := inst.CLI(ctx, "snapshot", "load", "p06")
	if err != nil {
		return err
	}

	if exit.Code == 0 {
		return fmt.Errorf("%w: snapshot load of a corrupt bundle: exit 0: %s", errStatus, exit.Output)
	}

	if !strings.Contains(exit.Output, "sqs") {
		return fmt.Errorf("%w: snapshot load does not name sqs: %s", errUnexpected, exit.Output)
	}

	return liveStateKept(ctx, inst, before)
}

// restoreStoppedProviders: a bundle that holds Azure and GCP resources
// does not load into a server that runs only AWS: 400 naming both.
func restoreStoppedProviders(t *testing.T, on servetest.Option) error {
	ctx := t.Context()
	src := servetest.Start(t, on, servetest.WithProviders(servetest.AWS, servetest.Azure, servetest.GCP))

	groups, err := armresources.NewResourceGroupsClient(azureSub, sdkconfig.AzureCredential(), azureOpts(src))
	if err != nil {
		return err
	}

	if _, err := groups.CreateOrUpdate(ctx, "p14-group",
		armresources.ResourceGroup{Location: aws.String("eastus")}, nil); err != nil {
		return err
	}

	if err := gcpStorage(t, src).Bucket("p14-bucket").Create(ctx, defaultProject, nil); err != nil {
		return err
	}

	bundle, err := src.Admin().Export(ctx)
	if err != nil {
		return err
	}

	dst, before, err := startWithLiveState(t, on)
	if err != nil {
		return err
	}

	return refusedRestore(ctx, dst, before, bundle, "azure", "gcp")
}

// restoreBundleWithoutBodies: with --persist, a bundle whose object bodies are
// gone answers 400, the live state is what it was, and the save on stop writes
// that state, body included, not half of the bundle.
func restoreBundleWithoutBodies(t *testing.T, on servetest.Option) error {
	inst, before, err := startWithLiveState(t, on, servetest.WithPersist("scheduled"))
	if err != nil {
		return err
	}

	ctx := t.Context()

	bad, err := withoutBodies(ctx, before)
	if err != nil {
		return err
	}

	if err := refusedRestore(ctx, inst, before, bad, "s3"); err != nil {
		return err
	}

	inst.Restart(servetest.StopGraceful)

	return s3ObjectHasBody(ctx, inst, liveBucket, liveKey, liveBody)
}

// startWithLiveState starts an AWS server that holds an S3 object and an SQS
// queue, and returns it with its export. It has no ticks: the metrics of the
// queue would change the next export.
func startWithLiveState(t *testing.T, on ...servetest.Option) (inst *servetest.Instance, export []byte, err error) {
	t.Helper()

	ctx := t.Context()
	inst = servetest.Start(t, append([]servetest.Option{
		servetest.WithProviders(servetest.AWS), servetest.WithFlags("--tick-interval", "0"),
	}, on...)...)

	if err := putS3Object(ctx, inst, liveBucket, liveKey, liveBody); err != nil {
		return nil, nil, err
	}

	if _, err := awsSQS(inst).CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: aws.String(liveQueue)}); err != nil {
		return nil, nil, err
	}

	export, err = inst.Admin().Export(ctx)

	return inst, export, err
}

// refusedRestore posts bad to inst: 400 naming every one of names, and the
// live state is still the one of before.
func refusedRestore(ctx context.Context, inst *servetest.Instance, before, bad []byte, names ...string) error {
	code, body, err := inst.Admin().Restore(ctx, bad)
	if err != nil {
		return err
	}

	if code != http.StatusBadRequest {
		return fmt.Errorf("%w: restore of a bad bundle: status %d: %s, want 400", errStatus, code, body)
	}

	for _, name := range names {
		if !strings.Contains(string(body), name) {
			return fmt.Errorf("%w: the 400 does not name %s: %s", errUnexpected, name, body)
		}
	}

	return liveStateKept(ctx, inst, before)
}

// liveStateKept compares the export of inst with before.
func liveStateKept(ctx context.Context, inst *servetest.Instance, before []byte) error {
	after, err := inst.Admin().Export(ctx)
	if err != nil {
		return err
	}

	want, err := withoutIDCounter(before)
	if err != nil {
		return err
	}

	got, err := withoutIDCounter(after)
	if err != nil {
		return err
	}

	if !bytes.Equal(got, want) {
		return fmt.Errorf("%w: live state changed by a refused restore", errMismatch)
	}

	return nil
}

// withoutIDCounter is the state in bundle without the id counter: it only moves
// forward, and building a provider set to restore into uses ids.
func withoutIDCounter(bundle []byte) ([]byte, error) {
	state, err := persist.ReadBundle(bytes.NewReader(bundle))
	if err != nil {
		return nil, err
	}

	state.IDCounter = 0

	return json.Marshal(state)
}

// withoutBodies returns bundle without its object bodies, and with an end
// marker that fits.
func withoutBodies(ctx context.Context, bundle []byte) ([]byte, error) {
	state, err := persist.ReadBundle(bytes.NewReader(bundle))
	if err != nil {
		return nil, err
	}

	state.Bodies = nil

	return persisttest.Bundle(ctx, state)
}

// minuteOld returns bundle as if it was taken a minute ago.
func minuteOld(ctx context.Context, bundle []byte) ([]byte, error) {
	state, err := persist.ReadBundle(bytes.NewReader(bundle))
	if err != nil {
		return nil, err
	}

	now := time.Now()

	err = shiftTimes(state, now, now.Add(-time.Minute-time.Second))
	if err != nil {
		return nil, err
	}

	return persisttest.Bundle(ctx, state)
}

// editServices returns bundle with the services of one provider section
// changed by edit.
func editServices(ctx context.Context, bundle []byte, provider string, edit func(persist.Segments)) ([]byte, error) {
	state, err := persist.ReadBundle(bytes.NewReader(bundle))
	if err != nil {
		return nil, err
	}

	services, ok := state.Providers[provider]
	if !ok {
		return nil, fmt.Errorf("%w: the bundle has no %s section", errMismatch, provider)
	}

	edit(services)

	return persisttest.Bundle(ctx, state)
}

const p14eBucket = "p14e-kept"

// restoreEmptySectionsOfStoppedProviders: a bundle
// exported from an AWS, Azure and GCP server whose Azure and GCP sections hold
// no resources restores into a server that runs only AWS: 200, and the AWS
// state is back.
func restoreEmptySectionsOfStoppedProviders(t *testing.T, on servetest.Option) error {
	ctx := t.Context()
	src := servetest.Start(t, on, servetest.WithProviders(servetest.AWS, servetest.Azure, servetest.GCP))

	if _, err := awsS3(src).CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(p14eBucket)}); err != nil {
		return err
	}

	bundle, err := src.Admin().Export(ctx)
	if err != nil {
		return err
	}

	var shape struct {
		Providers map[string]json.RawMessage `json:"providers"`
	}

	if err := json.Unmarshal(bundle, &shape); err != nil {
		return err
	}

	for _, p := range []string{"azure", "gcp"} {
		if _, ok := shape.Providers[p]; !ok {
			return fmt.Errorf("%w: the bundle has no %s section; the row needs one", errMismatch, p)
		}
	}

	dst := servetest.Start(t, on, servetest.WithProviders(servetest.AWS))

	code, body, err := dst.Admin().Restore(ctx, bundle)
	if err != nil {
		return err
	}

	if code != http.StatusOK {
		return fmt.Errorf("%w: restore into --providers aws = %d: %s, want 200", errStatus, code, body)
	}

	if _, err := awsS3(dst).HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(p14eBucket)}); err != nil {
		return fmt.Errorf("bucket after the restore: %w", err)
	}

	return nil
}

const unknownRegionBucket = "unknown-region-kept"

// restoreUnknownAWSRegion: a bundle with a section for a region AWS does not
// have is refused with a 400 naming the section, and the running state stays.
func restoreUnknownAWSRegion(t *testing.T, on servetest.Option) error {
	ctx := t.Context()
	inst := servetest.Start(t, on, servetest.WithProviders(servetest.AWS))

	bundle, err := inst.Admin().Export(ctx)
	if err != nil {
		return err
	}

	state, err := persist.ReadBundle(bytes.NewReader(bundle))
	if err != nil {
		return err
	}

	state.Providers["aws@zz-fake-1"] = state.Providers[awsUSEast1]

	if bundle, err = persisttest.Bundle(ctx, state); err != nil {
		return err
	}

	if _, err := awsS3(inst).CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(unknownRegionBucket)}); err != nil {
		return err
	}

	code, body, err := inst.Admin().Restore(ctx, bundle)
	if err != nil {
		return err
	}

	if code != http.StatusBadRequest || !strings.Contains(string(body), "aws@zz-fake-1") {
		return fmt.Errorf("%w: restore of aws@zz-fake-1: status %d %s, want 400 naming the key", errStatus, code, body)
	}

	if _, err := awsS3(inst).HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(unknownRegionBucket)}); err != nil {
		return fmt.Errorf("the refused restore lost the running state: %w", err)
	}

	return nil
}

const emptyDataPlaneBucket = "data-plane-off"

// TestRestoreEmptyDataPlaneSection: an export of a default server carries a
// Kubernetes section with no clusters in it. It restores into a server
// started with --k8s-port "" (no data plane): 200, and the cloud state is
// back.
func TestRestoreEmptyDataPlaneSection(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()

	clouds := []servetest.Cloud{servetest.AWS, servetest.Azure, servetest.GCP}
	src := servetest.Start(t, servetest.WithLeg(servetest.LegOther), servetest.WithProviders(append(clouds, servetest.K8s)...))

	if _, err := awsS3(src).CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(emptyDataPlaneBucket)}); err != nil {
		t.Fatal(err)
	}

	bundle, err := src.Admin().Export(ctx)
	if err != nil {
		t.Fatal(err)
	}

	snap, err := persist.ReadBundle(bytes.NewReader(bundle))
	if err != nil {
		t.Fatal(err)
	}

	if len(snap.Providers["kubernetes"]["dataplane"]) == 0 {
		t.Fatal("the export of a server with the data plane has no kubernetes section; the test needs one")
	}

	dst := servetest.Start(t, servetest.WithLeg(servetest.LegOther), servetest.WithProviders(clouds...))

	code, body, err := dst.Admin().Restore(ctx, bundle)
	if err != nil {
		t.Fatal(err)
	}

	if code != http.StatusOK {
		t.Fatalf("restore into a server without the data plane = %d: %s, want 200", code, body)
	}

	if _, err := awsS3(dst).HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(emptyDataPlaneBucket)}); err != nil {
		t.Fatalf("bucket after the restore: %v", err)
	}
}

const dataPlaneConfigMap = "in-the-data-plane"

// TestDataPlaneIsARegularTarget: the Kubernetes data plane is in the bundle
// as the service dataplane of the provider kubernetes, next to the clouds, and
// a bundle where only that section is broken answers 400 and names it.
func TestDataPlaneIsARegularTarget(t *testing.T) {
	servetest.SkipInShort(t, "builds and execs a binary")

	servetest.Expect(t, nil, "data-plane-target", func() error {
		return dataPlaneIsARegularTarget(t)
	})
}

func dataPlaneIsARegularTarget(t *testing.T) error {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()

	inst := servetest.Start(t, servetest.WithLeg(servetest.LegOther), servetest.WithProviders(servetest.AWS, servetest.K8s))

	cfg, err := eksCluster(ctx, inst, "data-plane-target")
	if err != nil {
		return err
	}

	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return err
	}

	if _, err := cs.CoreV1().ConfigMaps(metav1.NamespaceDefault).Create(ctx, &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: dataPlaneConfigMap},
	}, metav1.CreateOptions{}); err != nil {
		return err
	}

	bundle, err := inst.Admin().Export(ctx)
	if err != nil {
		return err
	}

	snap, err := persist.ReadBundle(bytes.NewReader(bundle))
	if err != nil {
		return err
	}

	section, ok := snap.Providers["kubernetes"]["dataplane"]
	if !ok {
		return fmt.Errorf("%w: providers.kubernetes.dataplane missing", errMismatch)
	}

	if !bytes.Contains(section, []byte(dataPlaneConfigMap)) {
		return fmt.Errorf("%w: providers.kubernetes.dataplane does not hold the ConfigMap", errMismatch)
	}

	snap.Providers["kubernetes"]["dataplane"] = json.RawMessage(`{"clusters":{"broken":{}}}`)

	if bundle, err = persisttest.Bundle(ctx, snap); err != nil {
		return err
	}

	code, body, err := inst.Admin().Restore(ctx, bundle)
	if err != nil {
		return err
	}

	if code != http.StatusBadRequest || !strings.Contains(string(body), "kubernetes/dataplane: ") {
		return fmt.Errorf("%w: restore of a broken data plane = %d: %s, want 400 naming kubernetes and dataplane", errStatus, code, body)
	}

	return nil
}

// TestRestoreInstallsClusterCA: a bundle exported from one server and loaded
// into another takes the cluster CA along, so client-go with the CA from the
// first server connects to the second.
func TestRestoreInstallsClusterCA(t *testing.T) {
	servetest.SkipInShort(t, "builds and execs a binary")

	servetest.Expect(t, nil, "restore-installs-cluster-ca", func() error {
		return restoreInstallsClusterCA(t)
	})
}

func restoreInstallsClusterCA(t *testing.T) error {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()

	on := []servetest.Option{servetest.WithLeg(servetest.LegOther), servetest.WithProviders(servetest.AWS, servetest.K8s)}
	src, dst := servetest.Start(t, on...), servetest.Start(t, on...)

	if err := caEKSCreate(ctx, src); err != nil {
		return err
	}

	was, err := caEKSAccess(ctx, src)
	if err != nil {
		return err
	}

	bundle, err := src.Admin().Export(ctx)
	if err != nil {
		return err
	}

	code, body, err := dst.Admin().Restore(ctx, bundle)
	if err != nil {
		return err
	}

	if code != http.StatusOK {
		return fmt.Errorf("%w: restore into the second server = %d: %s, want 200", errStatus, code, body)
	}

	is, err := caEKSAccess(ctx, dst)
	if err != nil {
		return err
	}

	return verifyDataPlane(is.Host, was.CAData)
}

const (
	sameBodyBucket = "same-body"
	sameBodySize   = 1 << 20
)

// TestSameBodyStoredOnce: two S3 objects and one GCS object with the same
// 1 MiB content take the room of one in GET /_cloudemu/snapshot, and all of
// them come back from it.
func TestSameBodyStoredOnce(t *testing.T) {
	servetest.SkipInShort(t, "builds and execs a binary")

	servetest.Expect(t, nil, "same-body", func() error {
		return sameBodyStoredOnce(t)
	})
}

func sameBodyStoredOnce(t *testing.T) error {
	t.Helper()

	ctx := t.Context()
	inst := servetest.Start(t, servetest.WithLeg(servetest.LegOther), servetest.WithProviders(servetest.AWS, servetest.GCP))

	body := make([]byte, sameBodySize)
	if _, err := rand.Read(body); err != nil {
		return err
	}

	if err := putS3Object(ctx, inst, sameBodyBucket, "one", string(body)); err != nil {
		return err
	}

	if _, err := awsS3(inst).PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(sameBodyBucket), Key: aws.String("two"), Body: bytes.NewReader(body),
	}); err != nil {
		return err
	}

	gcs := gcpStorage(t, inst).Bucket(sameBodyBucket)
	if err := gcs.Create(ctx, defaultProject, nil); err != nil {
		return err
	}

	if err := writeGCSObject(ctx, gcs.Object("three"), body); err != nil {
		return err
	}

	bundle, err := inst.Admin().Export(ctx)
	if err != nil {
		return err
	}

	if n := bytes.Count(bundle, []byte(base64.StdEncoding.EncodeToString(body))); n != 1 {
		return fmt.Errorf("%w: the snapshot holds %d copies, want 1", errMismatch, n)
	}

	return sameBodyRestores(t, inst, bundle, body)
}

// sameBodyRestores resets inst, restores bundle and reads the three objects.
func sameBodyRestores(t *testing.T, inst *servetest.Instance, bundle, body []byte) error {
	t.Helper()

	ctx := t.Context()

	if code, msg, err := inst.Admin().Restore(ctx, bundle); err != nil || code != http.StatusOK {
		return fmt.Errorf("%w: restore = %d: %s: %w", errStatus, code, msg, err)
	}

	for _, key := range []string{"one", "two"} {
		if err := s3ObjectHasBody(ctx, inst, sameBodyBucket, key, string(body)); err != nil {
			return err
		}
	}

	r, err := gcpStorage(t, inst).Bucket(sameBodyBucket).Object("three").NewReader(ctx)
	if err != nil {
		return err
	}
	defer r.Close()

	got, err := io.ReadAll(r)
	if err != nil {
		return err
	}

	if !bytes.Equal(got, body) {
		return fmt.Errorf("%w: the GCS object has other bytes after the restore", errBodyChanged)
	}

	return nil
}

func writeGCSObject(ctx context.Context, obj *storage.ObjectHandle, body []byte) error {
	w := obj.NewWriter(ctx)
	if _, err := w.Write(body); err != nil {
		return err
	}

	return w.Close()
}

const (
	metadataOnlyBucket = "metadata-only"
	metadataOnlyKey    = "object"
	metadataOnlySize   = 1 << 10
	emptyBodyETag      = `"d41d8cd98f00b204e9800998ecf8427e"`
)

// TestMetadataOnlyRestoreIsConsistent: with --persist-metadata-only an object
// comes back empty, and HEAD, GET, the list and the ETag all say so. A size
// with no bytes behind it makes a client that reads the body fail.
func TestMetadataOnlyRestoreIsConsistent(t *testing.T) {
	servetest.SkipInShort(t, "builds and execs a binary")

	servetest.Expect(t, nil, "metadata-only", func() error {
		return metadataOnlyRestoreIsConsistent(t)
	})
}

func metadataOnlyRestoreIsConsistent(t *testing.T) error {
	t.Helper()

	ctx := t.Context()
	inst := servetest.Start(t, servetest.WithLeg(servetest.LegAWS), servetest.WithProviders(servetest.AWS),
		servetest.WithPersist("scheduled"), servetest.WithFlags("--persist-metadata-only"))

	if err := putS3Object(ctx, inst, metadataOnlyBucket, metadataOnlyKey, strings.Repeat("m", metadataOnlySize)); err != nil {
		return err
	}

	inst.Restart(servetest.StopGraceful)

	c := awsS3(inst)

	head, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(metadataOnlyBucket), Key: aws.String(metadataOnlyKey)})
	if err != nil {
		return fmt.Errorf("object after the restart: %w", err)
	}

	body, err := s3ObjectBody(ctx, inst, metadataOnlyBucket, metadataOnlyKey)
	if err != nil {
		return err
	}

	if aws.ToInt64(head.ContentLength) != 0 || body != "" {
		return fmt.Errorf("%w: head size %d, body %d", errMismatch, aws.ToInt64(head.ContentLength), len(body))
	}

	list, err := c.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String(metadataOnlyBucket)})
	if err != nil {
		return err
	}

	if len(list.Contents) != 1 || aws.ToInt64(list.Contents[0].Size) != 0 {
		return fmt.Errorf("%w: list %+v, want one object of size 0", errMismatch, list.Contents)
	}

	if etag := aws.ToString(head.ETag); etag != emptyBodyETag || aws.ToString(list.Contents[0].ETag) != etag {
		return fmt.Errorf("%w: ETag %s, list %s, want %s", errMismatch, etag, aws.ToString(list.Contents[0].ETag), emptyBodyETag)
	}

	return nil
}

const (
	checkpointObjectMB = 32
	checkpointBudgetMB = 8
)

// TestCheckpointDoesNotCopyBodies: a time-travel save shares the object bytes
// of the live state, so it needs next to no memory for a large object.
func TestCheckpointDoesNotCopyBodies(t *testing.T) {
	inst := servetest.Start(t, servetest.WithLeg(servetest.LegOther), servetest.WithProviders(servetest.AWS))

	servetest.Expect(t, nil, "checkpoint", func() error {
		ctx, c := t.Context(), awsS3(inst)

		if _, err := c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String("checkpoint")}); err != nil {
			return err
		}

		// The first save builds views that later ones use again.
		if err := inst.Admin().Save(ctx, "small"); err != nil {
			return err
		}

		if _, err := c.PutObject(ctx, &s3.PutObjectInput{
			Bucket: aws.String("checkpoint"), Key: aws.String("large"),
			Body: bytes.NewReader(make([]byte, checkpointObjectMB*mebibyte)),
		}); err != nil {
			return err
		}

		before := peakRSS(t, inst)

		if err := inst.Admin().Save(ctx, "large"); err != nil {
			return err
		}

		grown := peakRSS(t, inst) - before
		t.Logf("a checkpoint of a %d MiB object grew the peak by %d KiB", checkpointObjectMB, grown>>10)

		if grown >= checkpointBudgetMB*mebibyte {
			return fmt.Errorf("%w: over budget: the checkpoint grew the peak memory by %d MiB, want under %d",
				errUnexpected, grown/mebibyte, checkpointBudgetMB)
		}

		return nil
	})
}

// TestRestoreRejectsInconsistentBundle holds the rows that restore a bundle
// where every service loads but two of them do not fit: a child without its
// parent. The answer is a 400 that names both.
func TestRestoreRejectsInconsistentBundle(t *testing.T) {
	runPersistRows(t, []persistRow{
		{label: "orphan-topic", leg: servetest.LegAzure, run: restoreOrphanTopic},
		{label: "cluster-without-dataplane", leg: servetest.LegOther, run: restoreClusterWithoutDataPlane},
		{label: "lease-without-holder", leg: servetest.LegGCP, run: restoreLeaseWithoutHolder},
	})
}

const (
	orphanGroup   = "validate-rg"
	orphanTopic   = "validate-topic"
	orphanCluster = "validate-eks"
)

// restoreOrphanTopic drops the resource group of an Event Grid topic.
func restoreOrphanTopic(t *testing.T, on servetest.Option) error {
	ctx := t.Context()
	inst := servetest.Start(t, servetest.WithProviders(servetest.Azure), on)

	if err := azGroup(ctx, inst, orphanGroup, nil); err != nil {
		return err
	}

	topics, err := armeventgrid.NewTopicsClient(azureSubscription, sdkCred(), azureOpts(inst))
	if err != nil {
		return err
	}

	p, err := topics.BeginCreateOrUpdate(ctx, orphanGroup, orphanTopic, armeventgrid.Topic{Location: to.Ptr(azLocation)}, nil)
	if err != nil {
		return err
	}

	if _, err := p.PollUntilDone(ctx, nil); err != nil {
		return err
	}

	return refusedWithout(ctx, inst, "azure", "resourcegroups", nil, orphanGroup, orphanGroup, orphanTopic)
}

// restoreClusterWithoutDataPlane drops the data plane of an EKS cluster.
func restoreClusterWithoutDataPlane(t *testing.T, on servetest.Option) error {
	ctx := t.Context()
	inst := servetest.Start(t, servetest.WithProviders(servetest.AWS, servetest.K8s), on)

	cfg, err := eksCluster(ctx, inst, orphanCluster)
	if err != nil {
		return err
	}

	uid := cfg.Host[strings.LastIndex(cfg.Host, "/")+1:]

	return refusedWithout(ctx, inst, "kubernetes", "dataplane", []string{"clusters"}, uid, orphanCluster, uid)
}

// restoreLeaseWithoutHolder drops the instance that leases a subnet IP.
func restoreLeaseWithoutHolder(t *testing.T, on servetest.Option) error {
	ctx := t.Context()
	inst := servetest.Start(t, servetest.WithProviders(servetest.GCP), on)

	ref, err := networkCreate(ctx, &servetest.Env{Inst: inst})
	if err != nil {
		return err
	}

	return refusedWithout(ctx, inst, "gcp", "gce", []string{"instances"}, ref["vm"], ref["subnet"], ref["vm"])
}

// refusedWithout exports inst, drops every entry that names name from the map
// at path of one service, and wants the restore of the rest refused with names
// in the answer.
func refusedWithout(ctx context.Context, inst *servetest.Instance, provider, service string, path []string, name string, names ...string) error {
	before, err := inst.Admin().Export(ctx)
	if err != nil {
		return err
	}

	var editErr error

	bad, err := editServices(ctx, before, provider, func(s persist.Segments) { s[service], editErr = dropEntries(s[service], path, name) })
	if err = errors.Join(err, editErr); err != nil {
		return err
	}

	return refusedRestore(ctx, inst, before, bad, names...)
}

// dropEntries removes the entries whose key or value holds name from the map at
// path in state, a JSON object. Dropping none is an error.
func dropEntries(state json.RawMessage, path []string, name string) (json.RawMessage, error) {
	var root map[string]json.RawMessage
	if err := json.Unmarshal(state, &root); err != nil {
		return nil, err
	}

	if len(path) > 0 {
		child, err := dropEntries(root[path[0]], path[1:], name)
		if err != nil {
			return nil, err
		}

		root[path[0]] = child

		return json.Marshal(root)
	}

	n := len(root)
	maps.DeleteFunc(root, func(key string, v json.RawMessage) bool {
		return strings.Contains(key, name) || bytes.Contains(v, []byte(name))
	})

	if len(root) == n {
		return nil, fmt.Errorf("%w: no entry names %s", errMismatch, name)
	}

	return json.Marshal(root)
}
