//go:build unix

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strings"
	"testing"

	"cloud.google.com/go/storage"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/blob"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/objectstorage"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/services/pricing"
)

// TestCLICost holds the `cloudemu cost` rows.
func TestCLICost(t *testing.T) {
	runServeRows(t, []serveRow{
		{Name: "CL11", Leg: servetest.LegAWS, Run: cliCost},
		{
			Name: "cli/cost-object-storage", Leg: servetest.LegOther,
			Opts: []servetest.Option{servetest.WithProviders(servetest.AWS, servetest.Azure, servetest.GCP, servetest.OCI)},
			Gap:  &servetest.Gap{Issues: []string{"H3"}, Symptom: `no line`},
			Run:  cliCostObjectStorage,
		},
		{
			Name: "cli/cost-oci-compute", Leg: servetest.LegOther,
			Opts: []servetest.Option{servetest.WithProviders(servetest.AWS, servetest.OCI)},
			Gap:  &servetest.Gap{Issues: []string{"H3"}, Symptom: `no line`},
			Run:  cliCostOCI,
		},
	})
}

const (
	costBucket = "cost-row"
	// costObjectSize is the size of each object of the storage row, 1/128 of a
	// gigabyte: --json carries the price unrounded, so it need not be big.
	costObjectSize = 8 << 20
	bytesPerGB     = 1 << 30
)

// costReport is what `cloudemu cost --json` prints.
type costReport struct {
	ByService map[string]float64 `json:"byService"`
	Resources []struct {
		Provider   string  `json:"provider"`
		Service    string  `json:"service"`
		Type       string  `json:"type"`
		ID         string  `json:"id"`
		MonthlyUSD float64 `json:"monthlyUsd"`
	} `json:"resources"`
}

func cliCostReport(ctx context.Context, inst *servetest.Instance) (costReport, error) {
	var rep costReport

	out, err := cloudemuVerb(ctx, inst, "cost", "--json")
	if err != nil {
		return rep, err
	}

	return rep, json.Unmarshal([]byte(out), &rep)
}

// wantLine checks the total of one service, in dollars a month.
func (r *costReport) wantLine(service string, want float64) error {
	got, ok := r.ByService[service]
	if !ok {
		return fmt.Errorf("%w: no line for %s in cloudemu cost: %v", errUnexpected, service, r.ByService)
	}

	if math.Abs(got-want) > want*1e-6 {
		return fmt.Errorf("%w: %s costs %v a month, want %v", errUnexpected, service, got, want)
	}

	return nil
}

// cliCostObjectStorage is W03b: each cloud's SDK writes one object in the
// default class and one in a colder class, and the cost is their size at each
// class's price per GB-month. The requests are not priced.
func cliCostObjectStorage(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	body := make([]byte, costObjectSize)

	for _, put := range []func(context.Context, *servetest.Instance, []byte) error{
		costPutS3, costPutBlob, costPutGCS, costPutOCI,
	} {
		if err := put(ctx, inst, body); err != nil {
			return err
		}
	}

	rep, err := cliCostReport(ctx, inst)
	if err != nil {
		return err
	}

	const size = float64(costObjectSize) / bytesPerGB

	for service, perGB := range map[string]float64{
		"aws/storage":   0.023 + 0.0125,  // STANDARD, STANDARD_IA
		"azure/storage": 0.0208 + 0.0152, // Hot, Cool
		"gcp/storage":   0.02 + 0.01,     // STANDARD, NEARLINE
		"oci/storage":   0.0255 + 0.01,   // Standard, InfrequentAccess
	} {
		if err := rep.wantLine(service, size*perGB); err != nil {
			return err
		}
	}

	return nil
}

func costPutS3(ctx context.Context, inst *servetest.Instance, body []byte) error {
	c := s3.NewFromConfig(awsConfig(inst, "us-east-1", fakeAWSKey), func(o *s3.Options) { o.UsePathStyle = true })

	if _, err := c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(costBucket)}); err != nil {
		return fmt.Errorf("CreateBucket: %w", err)
	}

	for _, class := range []s3types.StorageClass{s3types.StorageClassStandard, s3types.StorageClassStandardIa} {
		if _, err := c.PutObject(ctx, &s3.PutObjectInput{
			Bucket: aws.String(costBucket), Key: aws.String(string(class)), Body: bytes.NewReader(body), StorageClass: class,
		}); err != nil {
			return fmt.Errorf("PutObject %s: %w", class, err)
		}
	}

	return nil
}

func costPutBlob(ctx context.Context, inst *servetest.Instance, body []byte) error {
	c, err := azBlobClient(inst)
	if err != nil {
		return err
	}

	if _, err := c.CreateContainer(ctx, costBucket, nil); err != nil {
		return fmt.Errorf("CreateContainer: %w", err)
	}

	for _, tier := range []*blob.AccessTier{nil, to.Ptr(blob.AccessTierCool)} {
		name := "default"
		if tier != nil {
			name = string(*tier)
		}

		if _, err := c.UploadBuffer(ctx, costBucket, name, body, &azblob.UploadBufferOptions{AccessTier: tier}); err != nil {
			return fmt.Errorf("upload blob %s: %w", name, err)
		}
	}

	return nil
}

func costPutGCS(ctx context.Context, inst *servetest.Instance, body []byte) error {
	c, err := storage.NewClient(ctx, gcpOpts(inst, "/storage/v1/")...)
	if err != nil {
		return err
	}

	defer func() { _ = c.Close() }()

	bkt := c.Bucket(costBucket)
	if err := bkt.Create(ctx, defaultProject, &storage.BucketAttrs{Location: "us-central1"}); err != nil {
		return fmt.Errorf("create GCS bucket: %w", err)
	}

	for _, class := range []string{"STANDARD", "NEARLINE"} {
		w := bkt.Object(class).NewWriter(ctx)
		w.StorageClass = class

		if _, err := w.Write(body); err != nil {
			return fmt.Errorf("write GCS object %s: %w", class, err)
		}

		if err := w.Close(); err != nil {
			return fmt.Errorf("close GCS object %s: %w", class, err)
		}
	}

	return nil
}

func costPutOCI(ctx context.Context, inst *servetest.Instance, body []byte) error {
	c, err := ociObjectStorage(inst)
	if err != nil {
		return err
	}

	ns, err := c.GetNamespace(ctx, objectstorage.GetNamespaceRequest{RequestMetadata: ociNoRetry()})
	if err != nil {
		return fmt.Errorf("get namespace: %w", err)
	}

	if _, err := c.CreateBucket(ctx, objectstorage.CreateBucketRequest{
		NamespaceName: ns.Value,
		CreateBucketDetails: objectstorage.CreateBucketDetails{
			Name: common.String(costBucket), CompartmentId: common.String(config.DefaultTenancyOCID),
		},
		RequestMetadata: ociNoRetry(),
	}); err != nil {
		return fmt.Errorf("create OCI bucket: %w", err)
	}

	for _, tier := range []objectstorage.PutObjectStorageTierEnum{
		objectstorage.PutObjectStorageTierStandard, objectstorage.PutObjectStorageTierInfrequentaccess,
	} {
		if _, err := c.PutObject(ctx, objectstorage.PutObjectRequest{
			NamespaceName: ns.Value, BucketName: common.String(costBucket), ObjectName: common.String(string(tier)),
			PutObjectBody: io.NopCloser(bytes.NewReader(body)), ContentLength: common.Int64(int64(len(body))),
			StorageTier: tier, RequestMetadata: ociNoRetry(),
		}); err != nil {
			return fmt.Errorf("put OCI object %s: %w", tier, err)
		}
	}

	return nil
}

// cliCostOCI: an OCI instance costs its OCPUs and memory at the shape's
// prices, and an OCI bucket has a line too.
func cliCostOCI(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	id, _, err := twoOCIInstances(ctx, inst)
	if err != nil {
		return err
	}

	if err := costPutOCI(ctx, inst, make([]byte, costObjectSize)); err != nil {
		return err
	}

	rep, err := cliCostReport(ctx, inst)
	if err != nil {
		return err
	}

	const size = float64(costObjectSize) / bytesPerGB
	if err := rep.wantLine("oci/storage", size*(0.0255+0.01)); err != nil {
		return err
	}

	for _, r := range rep.Resources {
		if r.Provider != "oci" || r.Type != "Instance" || r.ID != id {
			continue
		}

		// One E4 OCPU and 16 GB of memory.
		if want := (0.025 + 16*0.0015) * pricing.HoursPerMonth; math.Abs(r.MonthlyUSD-want) > want*1e-6 {
			return fmt.Errorf("%w: the OCI instance costs %v a month, want %v", errUnexpected, r.MonthlyUSD, want)
		}

		return nil
	}

	return fmt.Errorf("%w: no line for OCI instance %s in cloudemu cost: %+v", errUnexpected, id, rep.Resources)
}

// cliCost is CL11: a running EC2 instance shows as a priced aws/compute
// line of `cloudemu cost`.
func cliCost(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	if _, err := ec2.NewFromConfig(awsConfig(inst, "us-east-1", fakeAWSKey)).RunInstances(ctx, &ec2.RunInstancesInput{
		ImageId: aws.String("ami-12345678"), InstanceType: ec2types.InstanceTypeT3Micro, MinCount: aws.Int32(1), MaxCount: aws.Int32(1),
	}); err != nil {
		return fmt.Errorf("RunInstances: %w", err)
	}

	out, err := cloudemuVerb(ctx, inst, "cost")
	if err != nil {
		return err
	}

	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == "aws/compute" && fields[1] != "$0.00" {
			return nil
		}
	}

	return fmt.Errorf("%w: no priced aws/compute line in cloudemu cost:\n%s", errUnexpected, out)
}
