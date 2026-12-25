//go:build unix

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"testing"

	"cloud.google.com/go/storage"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	awseks "github.com/aws/aws-sdk-go-v2/service/eks"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/googleapis/gax-go/v2/apierror"
	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/core"
	"github.com/oracle/oci-go-sdk/v65/identity"
	"google.golang.org/api/googleapi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// Thin client wrappers for the real-user tests. Each one builds its client
// with internal/sdkconfig against a servetest instance, so no test builds an
// SDK configuration by hand. Rows build their clients on every call, because
// a restart gives the instance a new HTTP client.

const awsRegion = "us-east-1"

func awsS3(inst *servetest.Instance) *s3.Client {
	return s3.NewFromConfig(sdkconfig.AWS(inst.URL[servetest.AWS], awsRegion, "test", "test", ""), func(o *s3.Options) {
		o.UsePathStyle = true
	})
}

func awsIAM(inst *servetest.Instance) *iam.Client {
	return iam.NewFromConfig(sdkconfig.AWS(inst.URL[servetest.AWS], awsRegion, "test", "test", ""))
}

func awsEC2(inst *servetest.Instance) *ec2.Client {
	return ec2.NewFromConfig(sdkconfig.AWS(inst.URL[servetest.AWS], awsRegion, "test", "test", ""))
}

func awsDynamoDB(inst *servetest.Instance) *dynamodb.Client {
	return dynamodb.NewFromConfig(sdkconfig.AWS(inst.URL[servetest.AWS], awsRegion, "test", "test", ""))
}

func awsSQS(inst *servetest.Instance) *sqs.Client {
	return sqs.NewFromConfig(sdkconfig.AWS(inst.URL[servetest.AWS], awsRegion, "test", "test", ""))
}

func awsEKS(inst *servetest.Instance) *awseks.Client {
	return awseks.NewFromConfig(sdkconfig.AWS(inst.URL[servetest.AWS], awsRegion, "k", "s", ""))
}

func gcpStorage(t *testing.T, inst *servetest.Instance) *storage.Client {
	t.Helper()

	c, err := storage.NewClient(context.Background(), sdkconfig.GCP(inst.URL[servetest.GCP]+"/storage/v1/", nil, "")...)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = c.Close() })

	return c
}

// azureSubscription is serve's default subscription.
const azureSubscription = "00000000-0000-0000-0000-000000000000"

// sdkCred is the static bearer credential every Azure SDK client sends.
func sdkCred() azcore.TokenCredential { return sdkconfig.AzureCredential() }

// azureOpts points an ARM client at the instance's Azure listener over its
// current HTTP client.
func azureOpts(inst *servetest.Instance) *arm.ClientOptions {
	return sdkconfig.AzureClientOptions(inst.URL[servetest.Azure], inst.HTTPClient())
}

// azureEnsureSubscription makes sure the subscription the Azure rows use
// exists; today every id answers 200, and after WS3-36 it seeds it.
func azureEnsureSubscription(ctx context.Context, inst *servetest.Instance) error {
	return sdkconfig.EnsureAzureSubscription(ctx, inst.URL[servetest.Azure], inst.HTTPClient(),
		sdkconfig.AdminTarget{Endpoint: inst.URL[servetest.Azure], Token: inst.AdminToken}, azureSubscription)
}

// ociNoRetry makes the OCI SDK return the first answer, so a 404 after a
// reset is seen at once.
func ociNoRetry() common.RequestMetadata {
	p := common.NoRetryPolicy()

	return common.RequestMetadata{RetryPolicy: &p}
}

func ociNetwork(inst *servetest.Instance) (core.VirtualNetworkClient, error) {
	cfg, err := sdkconfig.OCI()
	if err != nil {
		return core.VirtualNetworkClient{}, err
	}

	c, err := core.NewVirtualNetworkClientWithConfigurationProvider(cfg)
	c.Host = inst.URL[servetest.OCI]

	return c, err
}

func ociIdentity(inst *servetest.Instance) (identity.IdentityClient, error) {
	cfg, err := sdkconfig.OCI()
	if err != nil {
		return identity.IdentityClient{}, err
	}

	c, err := identity.NewIdentityClientWithConfigurationProvider(cfg)
	c.Host = inst.URL[servetest.OCI]

	return c, err
}

// errStatus means a plain REST call answered with an unexpected status.
var errStatus = errors.New("unexpected status")

// restCall sends one JSON request over hc and returns the body when the status
// is one of want. A 404 that want does not list is servetest.ErrNotFound.
func restCall(ctx context.Context, hc *http.Client, method, url, body string, want ...int) ([]byte, error) {
	var rdr io.Reader
	if body != "" {
		rdr = bytes.NewReader([]byte(body))
	}

	req, err := http.NewRequestWithContext(ctx, method, url, rdr)
	if err != nil {
		return nil, err
	}

	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}

	defer resp.Body.Close()

	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	switch {
	case slices.Contains(want, resp.StatusCode):
		return b, nil
	case resp.StatusCode == http.StatusNotFound:
		return nil, fmt.Errorf("%w: %s %s = 404: %s", servetest.ErrNotFound, method, url, b)
	default:
		return nil, fmt.Errorf("%w: %s %s = %d: %s", errStatus, method, url, resp.StatusCode, b)
	}
}

// notFound turns an SDK error that means "gone" into servetest.ErrNotFound:
// an HTTP 404 from any SDK, or one of the service's own error codes (AWS
// services such as SQS and DynamoDB answer 400 for a missing resource).
func notFound(err error, awsCodes ...string) error {
	if err == nil {
		return nil
	}

	var (
		respErr *smithyhttp.ResponseError
		apiErr  smithy.APIError
		ociErr  common.ServiceError
		azErr   *azcore.ResponseError
		gErr    *googleapi.Error
		gaxErr  *apierror.APIError
	)

	switch {
	case errors.As(err, &apiErr) && slices.Contains(awsCodes, apiErr.ErrorCode()),
		errors.As(err, &respErr) && respErr.HTTPStatusCode() == http.StatusNotFound,
		errors.As(err, &ociErr) && ociErr.GetHTTPStatusCode() == http.StatusNotFound,
		errors.As(err, &azErr) && azErr.StatusCode == http.StatusNotFound,
		errors.As(err, &gErr) && gErr.Code == http.StatusNotFound,
		errors.As(err, &gaxErr) && (gaxErr.HTTPCode() == http.StatusNotFound || gaxErr.GRPCStatus().Code() == codes.NotFound),
		status.Code(err) == codes.NotFound,
		errors.Is(err, storage.ErrBucketNotExist), errors.Is(err, storage.ErrObjectNotExist):
		return fmt.Errorf("%w: %w", servetest.ErrNotFound, err)
	default:
		return err
	}
}

// flatJSON flattens a JSON document into path=value pairs ("a.b.0.c"), so a
// REST read can be compared leaf by leaf. Paths in skip (and below them) are
// left out.
func flatJSON(b []byte, skip ...string) (servetest.Observed, error) {
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, fmt.Errorf("decode %s: %w", b, err)
	}

	out := servetest.Observed{}
	flatten(out, "", v, skip)

	return out, nil
}

// observe adds every leaf of v, an SDK model, to obs under prefix: the
// model's own JSON is what the wire returned.
func observe(obs servetest.Observed, prefix string, v any, skip ...string) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}

	flat, err := flatJSON(b, skip...)
	if err != nil {
		return err
	}

	for k, val := range flat {
		obs[prefix+"."+k] = val
	}

	return nil
}

func flatten(out servetest.Observed, path string, v any, skip []string) {
	if slices.Contains(skip, path) {
		return
	}

	join := func(k string) string {
		if path == "" {
			return k
		}

		return path + "." + k
	}

	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			flatten(out, join(k), child, skip)
		}
	case []any:
		for i, child := range x {
			flatten(out, join(strconv.Itoa(i)), child, skip)
		}
	default:
		b, _ := json.Marshal(x)
		out[path] = string(b)
	}
}
