//go:build unix

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/storage"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/persist"
)

// TestPersistRestorePolicy holds the rows that restore a bundle into a running
// server (POST /_cloudemu/snapshot, cloudemu snapshot load).
func TestPersistRestorePolicy(t *testing.T) {
	runPersistRows(t, persistRestoreRows())
}

// persistRestoreRows are the rows of TestPersistRestorePolicy.
func persistRestoreRows() []persistRow {
	return []persistRow{
		{label: "P14-empty-sections", leg: servetest.LegOther, run: restoreEmptySectionsOfStoppedProviders},
	}
}

const p14eBucket = "p14e-kept"

// restoreEmptySectionsOfStoppedProviders is P14e (owner decision 6): a bundle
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

	snap, err := persist.Decode(bundle)
	if err != nil {
		t.Fatal(err)
	}

	if len(snap.Providers["kubernetes"].Services["dataplane"]) == 0 {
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

	endpoint, err := eksCluster(ctx, inst, "data-plane-target")
	if err != nil {
		return err
	}

	cs, err := k8sClientset(ctx, inst, endpoint, "")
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

	snap, err := persist.Decode(bundle)
	if err != nil {
		return err
	}

	section, ok := snap.Providers["kubernetes"].Services["dataplane"]
	if !ok {
		return fmt.Errorf("%w: providers.kubernetes.dataplane missing", errMismatch)
	}

	if !bytes.Contains(section, []byte(dataPlaneConfigMap)) {
		return fmt.Errorf("%w: providers.kubernetes.dataplane does not hold the ConfigMap", errMismatch)
	}

	snap.Providers["kubernetes"].Services["dataplane"] = json.RawMessage(`{"clusters":{"broken":{}}}`)

	if bundle, err = json.Marshal(snap); err != nil {
		return err
	}

	code, body, err := inst.Admin().Restore(ctx, bundle)
	if err != nil {
		return err
	}

	if code != http.StatusBadRequest || !strings.Contains(string(body), "restore kubernetes: restore dataplane") {
		return fmt.Errorf("%w: restore of a broken data plane = %d: %s, want 400 naming kubernetes and dataplane", errStatus, code, body)
	}

	return nil
}

// TestRestoreInstallsClusterCA: a bundle exported from one server and loaded
// into another takes the cluster CA along, so client-go with the CA from the
// first server connects to the second.
func TestRestoreInstallsClusterCA(t *testing.T) {
	servetest.SkipInShort(t, "builds and execs a binary")

	gap := &servetest.Gap{Issues: []string{"A12"}, Symptom: "x509"}

	servetest.Expect(t, gap, "restore-installs-cluster-ca", func() error {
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

	return verifyDataPlane(is.endpoint, was.caPEM)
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
	if err := gcs.Create(ctx, "demo-project", nil); err != nil {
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
