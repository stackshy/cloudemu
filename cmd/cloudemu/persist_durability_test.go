//go:build unix

package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// startDurable runs serve with the AWS, Azure, GCP and OCI providers and the
// given persistence settings.
func startDurable(t *testing.T, leg servetest.Leg, strategy, interval string) *servetest.Instance {
	t.Helper()

	return servetest.Start(t,
		servetest.WithLeg(leg),
		servetest.WithProviders(servetest.AWS, servetest.Azure, servetest.GCP, servetest.OCI),
		servetest.WithPersist(strategy),
		servetest.WithFlags("--persist-interval", interval),
	)
}

const durableBucketPolicy = `{"Version":"2012-10-17","Statement":[{"Sid":"AllowGet","Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::durable/*"}]}`

const durableRolePolicy = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:*","Resource":"*"}]}`

// durableObjectKey/Body is an S3 object WITH a non-empty body. It is the crux of
// the object-body durability case: a metadata-only periodic save would restore
// this key reporting its old Size via HEAD/List but return an EMPTY body via GET.
// With bodies persisted by default, GET must return these exact bytes.
const (
	durableObjectKey  = "durable-object.txt"
	durableObjectBody = "hello-durable-body-42"
)

// createDurableResources drives real SDK mutations across AWS/GCP/Azure,
// including the S3 and IAM Get-then-mutate sub-resource writes the request seam
// must catch (they never call a memstore mutator).
func createDurableResources(t *testing.T, inst *servetest.Instance) {
	t.Helper()

	ctx := context.Background()
	s3c := awsS3(inst)

	if _, err := s3c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String("durable")}); err != nil {
		t.Fatalf("CreateBucket: %v", err)
	}

	if _, err := s3c.PutBucketTagging(ctx, &s3.PutBucketTaggingInput{
		Bucket:  aws.String("durable"),
		Tagging: &types.Tagging{TagSet: []types.Tag{{Key: aws.String("env"), Value: aws.String("prod")}}},
	}); err != nil {
		t.Fatalf("PutBucketTagging: %v", err)
	}

	if _, err := s3c.PutBucketPolicy(ctx, &s3.PutBucketPolicyInput{
		Bucket: aws.String("durable"),
		Policy: aws.String(durableBucketPolicy),
	}); err != nil {
		t.Fatalf("PutBucketPolicy: %v", err)
	}

	if _, err := s3c.PutBucketEncryption(ctx, &s3.PutBucketEncryptionInput{
		Bucket: aws.String("durable"),
		ServerSideEncryptionConfiguration: &types.ServerSideEncryptionConfiguration{
			Rules: []types.ServerSideEncryptionRule{{
				ApplyServerSideEncryptionByDefault: &types.ServerSideEncryptionByDefault{SSEAlgorithm: types.ServerSideEncryptionAes256},
			}},
		},
	}); err != nil {
		t.Fatalf("PutBucketEncryption: %v", err)
	}

	if _, err := s3c.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String("durable"),
		Key:    aws.String(durableObjectKey),
		Body:   strings.NewReader(durableObjectBody),
	}); err != nil {
		t.Fatalf("PutObject: %v", err)
	}

	iamc := awsIAM(inst)
	if _, err := iamc.CreateRole(ctx, &iam.CreateRoleInput{
		RoleName:                 aws.String("durable-role"),
		AssumeRolePolicyDocument: aws.String(durableRolePolicy),
	}); err != nil {
		t.Fatalf("CreateRole: %v", err)
	}

	if _, err := iamc.PutRolePolicy(ctx, &iam.PutRolePolicyInput{
		RoleName:       aws.String("durable-role"),
		PolicyName:     aws.String("inline-durable"),
		PolicyDocument: aws.String(durableRolePolicy),
	}); err != nil {
		t.Fatalf("PutRolePolicy: %v", err)
	}

	gcs := gcpStorage(t, inst)
	if err := gcs.Bucket("gcp-durable").Create(ctx, "cloudemu-local", nil); err != nil {
		t.Fatalf("GCS Bucket.Create: %v", err)
	}

	createAzureContainer(t, inst)
	createAzureRG(t, inst)
	createOCIVCN(t, inst)
}

// assertDurableResourcesSurvive re-reads every resource after a crash+restart and
// fails if any is missing: the crux of #447.
func assertDurableResourcesSurvive(t *testing.T, inst *servetest.Instance) {
	t.Helper()

	ctx := context.Background()
	s3c := awsS3(inst)

	if _, err := s3c.GetBucketTagging(ctx, &s3.GetBucketTaggingInput{Bucket: aws.String("durable")}); err != nil {
		t.Fatalf("bucket tagging did not survive the crash: %v", err)
	}

	if _, err := s3c.GetBucketPolicy(ctx, &s3.GetBucketPolicyInput{Bucket: aws.String("durable")}); err != nil {
		t.Fatalf("bucket policy did not survive the crash: %v", err)
	}

	if _, err := s3c.GetBucketEncryption(ctx, &s3.GetBucketEncryptionInput{Bucket: aws.String("durable")}); err != nil {
		t.Fatalf("bucket encryption did not survive the crash: %v", err)
	}

	assertDurableObjectBodySurvives(t, s3c)

	iamc := awsIAM(inst)
	if _, err := iamc.GetRolePolicy(ctx, &iam.GetRolePolicyInput{
		RoleName: aws.String("durable-role"), PolicyName: aws.String("inline-durable"),
	}); err != nil {
		t.Fatalf("IAM inline role policy did not survive the crash: %v", err)
	}

	gcs := gcpStorage(t, inst)
	if _, err := gcs.Bucket("gcp-durable").Attrs(ctx); err != nil {
		t.Fatalf("GCP bucket did not survive the crash: %v", err)
	}

	assertAzureContainerExists(t, inst)
	assertAzureRGExists(t, inst)
	assertOCIVCNExists(t, inst)
}

// assertDurableObjectBodySurvives is the FIX-1 check: the restored object must
// return its ORIGINAL bytes via GET (not an empty body), and HEAD/List must
// report a size matching those bytes: no size/empty mismatch after a crash.
func assertDurableObjectBodySurvives(t *testing.T, s3c *s3.Client) {
	t.Helper()

	ctx := context.Background()

	got, err := s3c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String("durable"), Key: aws.String(durableObjectKey)})
	if err != nil {
		t.Fatalf("GetObject after crash: %v", err)
	}

	body, err := io.ReadAll(got.Body)
	_ = got.Body.Close()

	if err != nil {
		t.Fatalf("read restored object body: %v", err)
	}

	if string(body) != durableObjectBody {
		t.Fatalf("restored object body = %q, want %q (bodies must be crash-safe by default)", body, durableObjectBody)
	}

	// HEAD size must match the restored body: the mismatch this fix closes.
	head, err := s3c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String("durable"), Key: aws.String(durableObjectKey)})
	if err != nil {
		t.Fatalf("HeadObject after crash: %v", err)
	}

	if aws.ToInt64(head.ContentLength) != int64(len(durableObjectBody)) {
		t.Fatalf("HEAD size = %d, want %d (restored body length)", aws.ToInt64(head.ContentLength), len(durableObjectBody))
	}

	// List size must match too.
	list, err := s3c.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String("durable"), Prefix: aws.String(durableObjectKey)})
	if err != nil {
		t.Fatalf("ListObjectsV2 after crash: %v", err)
	}

	var found bool

	for _, o := range list.Contents {
		if aws.ToString(o.Key) == durableObjectKey {
			found = true

			if aws.ToInt64(o.Size) != int64(len(durableObjectBody)) {
				t.Fatalf("List size = %d, want %d (restored body length)", aws.ToInt64(o.Size), len(durableObjectBody))
			}
		}
	}

	if !found {
		t.Fatalf("restored object %q missing from List", durableObjectKey)
	}
}

// createOCIVCN creates a VCN through the OCI wire REST API. It's the 4th wired
// provider, whose wrapDirty + SnapshotServices path was previously untested for
// SIGKILL durability.
func createOCIVCN(t *testing.T, inst *servetest.Instance) {
	t.Helper()

	// The seeded root tenancy compartment always exists, so the create clears
	// the compartment-existence gate; a bogus compartment would (correctly) 404.
	body := `{"compartmentId":"` + config.DefaultTenancyOCID + `","cidrBlock":"10.77.0.0/16","displayName":"oci-durable-vcn"}`

	resp, err := http.Post(inst.URL[servetest.OCI]+"/20160918/vcns", "application/json", strings.NewReader(body)) //nolint:noctx // short-lived test call
	if err != nil {
		t.Fatalf("OCI CreateVcn: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("OCI CreateVcn = %d: %s", resp.StatusCode, b)
	}
}

// assertOCIVCNExists lists VCNs in the durable compartment and fails if the one
// created before the crash is gone. Compartment scope is itself persisted, so the
// scoped list resolves after a restart.
func assertOCIVCNExists(t *testing.T, inst *servetest.Instance) {
	t.Helper()

	url := inst.URL[servetest.OCI] + "/20160918/vcns?compartmentId=" + config.DefaultTenancyOCID

	resp, err := http.Get(url) //nolint:noctx // short-lived test call
	if err != nil {
		t.Fatalf("OCI ListVcns: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("OCI ListVcns = %d: %s", resp.StatusCode, b)
	}

	var vcns []struct {
		DisplayName string `json:"displayName"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&vcns); err != nil {
		t.Fatalf("decode OCI ListVcns: %v", err)
	}

	for _, v := range vcns {
		if v.DisplayName == "oci-durable-vcn" {
			return
		}
	}

	t.Fatal("OCI VCN did not survive the crash")
}

func createAzureContainer(t *testing.T, inst *servetest.Instance) {
	t.Helper()

	if _, err := azureBlob(t, inst).CreateContainer(context.Background(), "durable-container", nil); err != nil {
		t.Fatalf("Azure CreateContainer: %v", err)
	}
}

func assertAzureContainerExists(t *testing.T, inst *servetest.Instance) {
	t.Helper()

	cc := azureBlob(t, inst).ServiceClient().NewContainerClient("durable-container")
	if _, err := cc.GetProperties(context.Background(), nil); err != nil {
		t.Fatalf("Azure blob container did not survive the crash: %v", err)
	}
}

// Azure ARM paths for the durable resource group and a user-assigned identity
// inside it. The subscription is serve's default.
const (
	durableRGPath = "/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/durable-rg"
	durableUAI    = durableRGPath + "/providers/Microsoft.ManagedIdentity/userAssignedIdentities/durable-uai"
)

// createAzureRG creates an ARM resource group and a resource inside it, so a
// restart that loses the group shows up as ResourceGroupNotFound on the child.
func createAzureRG(t *testing.T, inst *servetest.Instance) {
	t.Helper()

	azureARM(t, inst, http.MethodPut, durableRGPath, `{"location":"westeurope"}`, http.StatusCreated)
	azureARM(t, inst, http.MethodPut, durableUAI, `{"location":"westeurope"}`, http.StatusCreated)
}

func assertAzureRGExists(t *testing.T, inst *servetest.Instance) {
	t.Helper()

	azureARM(t, inst, http.MethodGet, durableRGPath, "", http.StatusOK)
	azureARM(t, inst, http.MethodGet, durableUAI, "", http.StatusOK)
}

// TestPersistCrashDurability is the #447 acceptance test: with an always-on
// strategy, resources created via real SDKs survive a SIGKILL (no graceful
// shutdown) and a restart, which today's shutdown-only --persist loses entirely.
// It runs for both scheduled and on-request, and asserts the S3/IAM
// Get-then-mutate writes (caught only by the request-boundary seam) survive too.
func TestPersistCrashDurability(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and execs a binary; skipped in -short")
	}

	for _, strategy := range []string{"scheduled", "on-request"} {
		t.Run(strategy, func(t *testing.T) {
			inst := startDurable(t, servetest.LegOther, strategy, "150ms")

			since := time.Now()
			createDurableResources(t, inst)

			// Wait for a background save that holds every write to land BEFORE
			// the hard kill: this is the durability window under test.
			inst.WaitSaved(since)
			inst.Restart(servetest.StopCrash)

			assertDurableResourcesSurvive(t, inst)
		})
	}
}

// TestPersistManualDoesNotAutoSave locks the manual contract end to end: nothing
// is saved automatically, and (the regression guard for the replaced
// unconditional shutdown save) nothing is saved even on a graceful SIGTERM
// shutdown.
func TestPersistManualDoesNotAutoSave(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and execs a binary; skipped in -short")
	}

	inst := startDurable(t, servetest.LegAWS, "manual", "50ms")

	s3c := awsS3(inst)
	if _, err := s3c.CreateBucket(context.Background(), &s3.CreateBucketInput{Bucket: aws.String("manual-bucket")}); err != nil {
		t.Fatalf("CreateBucket: %v", err)
	}

	// Give any (wrongly-present) periodic saver time to fire.
	time.Sleep(300 * time.Millisecond)

	// Graceful shutdown: manual must still NOT save.
	inst.Stop(servetest.StopGraceful)

	if b, err := os.ReadFile(inst.StateFile); err == nil && strings.Contains(string(b), "manual-bucket") {
		t.Fatalf("manual strategy saved state to disk (bucket present); it must never auto-save")
	}
}

// TestPersistAdminRestoreSurvivesCrash proves the explicit dirty-set in
// App.restore: a POST /_cloudemu/snapshot restore, with NO subsequent provider
// request, is persisted on the next tick and survives a SIGKILL. It's the
// admin-surface analogue of the Get-then-mutate hole.
func TestPersistAdminRestoreSurvivesCrash(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and execs a binary; skipped in -short")
	}

	ctx := context.Background()
	inst := startDurable(t, servetest.LegAWS, "scheduled", "150ms")
	admin := inst.Admin()

	// Seed a bucket, then capture the whole-emulator snapshot JSON.
	s3c := awsS3(inst)
	if _, err := s3c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String("restore-src")}); err != nil {
		t.Fatalf("CreateBucket: %v", err)
	}

	snapshot, err := admin.Export(ctx)
	if err != nil {
		t.Fatalf("GET /_cloudemu/snapshot: %v", err)
	}

	// Wipe, then restore from the captured snapshot. The restore is the LAST
	// state-mutating call: no provider request follows it.
	if err := admin.Reset(ctx); err != nil {
		t.Fatalf("POST /_cloudemu/reset: %v", err)
	}

	since := time.Now()

	if code, body, err := admin.Restore(ctx, snapshot); err != nil || code != http.StatusOK {
		t.Fatalf("POST /_cloudemu/snapshot = %d %s, %v", code, body, err)
	}

	// The restore marked state dirty, so the scheduled tick persists it.
	inst.WaitSaved(since)
	inst.Restart(servetest.StopCrash)

	out, err := awsS3(inst).ListBuckets(ctx, &s3.ListBucketsInput{})
	if err != nil {
		t.Fatalf("ListBuckets after restart: %v", err)
	}

	var found bool

	for _, b := range out.Buckets {
		if aws.ToString(b.Name) == "restore-src" {
			found = true
		}
	}

	if !found {
		t.Fatal("restored bucket did not survive the crash; App.restore did not mark state dirty")
	}
}
