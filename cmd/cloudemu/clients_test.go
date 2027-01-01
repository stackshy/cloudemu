//go:build unix

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/storage"
	"github.com/Azure/azure-kusto-go/kusto"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	awseks "github.com/aws/aws-sdk-go-v2/service/eks"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	"github.com/aws/aws-sdk-go-v2/service/resourceexplorer2"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/savingsplans"
	"github.com/aws/aws-sdk-go-v2/service/servicequotas"
	"github.com/aws/aws-sdk-go-v2/service/sns"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/databricks/databricks-sdk-go"
	"github.com/databricks/databricks-sdk-go/apierr"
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

func awsLambda(inst *servetest.Instance) *lambda.Client {
	return lambda.NewFromConfig(sdkconfig.AWS(inst.URL[servetest.AWS], awsRegion, "test", "test", ""))
}

func awsResourceExplorer(inst *servetest.Instance) *resourceexplorer2.Client {
	return resourceexplorer2.NewFromConfig(sdkconfig.AWS(inst.URL[servetest.AWS], awsRegion, "test", "test", ""))
}

// awsSavingsPlans signs with region, so a row can read the account-wide plans
// through more than one region.
func awsSavingsPlans(inst *servetest.Instance, region string) *savingsplans.Client {
	return savingsplans.NewFromConfig(sdkconfig.AWS(inst.URL[servetest.AWS], region, "test", "test", ""))
}

func awsServiceQuotas(inst *servetest.Instance) *servicequotas.Client {
	return servicequotas.NewFromConfig(sdkconfig.AWS(inst.URL[servetest.AWS], awsRegion, "test", "test", ""))
}

func awsEKS(inst *servetest.Instance) *awseks.Client {
	return awseks.NewFromConfig(sdkconfig.AWS(inst.URL[servetest.AWS], awsRegion, "k", "s", ""))
}

func awsSNS(inst *servetest.Instance) *sns.Client {
	return sns.NewFromConfig(sdkconfig.AWS(inst.URL[servetest.AWS], awsRegion, "test", "test", ""))
}

func awsSTS(inst *servetest.Instance) *sts.Client {
	return sts.NewFromConfig(sdkconfig.AWS(inst.URL[servetest.AWS], awsRegion, "test", "test", ""))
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
// exists.
func azureEnsureSubscription(ctx context.Context, inst *servetest.Instance) error {
	return sdkconfig.EnsureAzureSubscription(ctx, inst.URL[servetest.Azure], inst.HTTPClient(),
		sdkconfig.AdminTarget{Endpoint: inst.URL[servetest.Azure], Token: inst.AdminToken}, azureSubscription)
}

// databricksToken is the personal access token the Databricks rows send.
const databricksToken = "dapi-servetest"

// databricksClient talks to the Databricks workspace at host through the
// instance's Azure listener, trusting the chain it presents now.
func databricksClient(inst *servetest.Instance, host string) (*databricks.WorkspaceClient, error) {
	return databricks.NewWorkspaceClient(sdkconfig.Databricks(inst.URL[servetest.Azure], host, databricksToken, []byte(inst.AzureCA)))
}

// kustoClient is a Kusto data-plane client of the cluster at host
// (<cluster>.<region>.kusto.windows.net) through the instance's Azure
// listener.
func kustoClient(inst *servetest.Instance, host string) (*kusto.Client, error) {
	token := azureJWT("https://kusto.kusto.windows.net", time.Now().Add(time.Hour))

	return kusto.New(kusto.NewConnectionStringBuilder("https://"+host).WitAadUserToken(token),
		kusto.WithHttpClient(sdkconfig.Kusto(inst.URL[servetest.Azure], host, []byte(inst.AzureCA))))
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

// k8sClient trusts the CA the clusters of inst advertise, for requests that
// name no cluster. It creates an EKS cluster to read the CA from.
func k8sClient(t *testing.T, inst *servetest.Instance) *http.Client {
	t.Helper()

	cfg, err := eksCluster(t.Context(), inst, "ca-of-"+path.Base(t.Name()))
	if err != nil {
		t.Fatal(err)
	}

	hc, err := k8sHTTPClient(inst.URL[servetest.K8s], cfg.CAData, "")
	if err != nil {
		t.Fatal(err)
	}

	return hc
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
		dbxErr  *apierr.APIError
	)

	switch {
	case errors.As(err, &apiErr) && slices.Contains(awsCodes, apiErr.ErrorCode()),
		errors.As(err, &respErr) && respErr.HTTPStatusCode() == http.StatusNotFound,
		errors.As(err, &ociErr) && ociErr.GetHTTPStatusCode() == http.StatusNotFound,
		errors.As(err, &azErr) && azErr.StatusCode == http.StatusNotFound,
		errors.As(err, &gErr) && gErr.Code == http.StatusNotFound,
		errors.As(err, &gaxErr) && (gaxErr.HTTPCode() == http.StatusNotFound || gaxErr.GRPCStatus().Code() == codes.NotFound),
		status.Code(err) == codes.NotFound,
		errors.Is(err, storage.ErrBucketNotExist), errors.Is(err, storage.ErrObjectNotExist),
		errors.As(err, &dbxErr) && dbxErr.StatusCode == http.StatusNotFound:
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

// awsKey is an AWS access key pair a client signs with.
type awsKey struct{ id, secret string }

// fakeAWSKey is accepted while auth is off. seededAWSKey is the key the
// enforce-auth rows seed through /_cloudemu/seed: under --enforce-auth there is
// no unsigned way to create the first access key.
var (
	fakeAWSKey   = awsKey{id: "test", secret: "test"}
	seededAWSKey = awsKey{id: "AKIASERVETESTSEED001", secret: "servetest-seeded-secret"}
)

// awsConfig is an aws-sdk-go-v2 config for the AWS listener in region.
func awsConfig(inst *servetest.Instance, region string, k awsKey) aws.Config {
	return sdkconfig.AWS(inst.URL[servetest.AWS], region, k.id, k.secret, "")
}

// awsS3With is an S3 client in path style for region and key.
func awsS3With(inst *servetest.Instance, region string, k awsKey) *s3.Client {
	return s3.NewFromConfig(awsConfig(inst, region, k), func(o *s3.Options) { o.UsePathStyle = true })
}

// seedAWSKey registers seededAWSKey for an IAM user through the admin seed.
func seedAWSKey(ctx context.Context, inst *servetest.Instance) error {
	return seedAWSUser(ctx, inst, "servetest-admin", seededAWSKey)
}

// seedAWSUser registers key for a new IAM user through the admin seed.
func seedAWSUser(ctx context.Context, inst *servetest.Instance, name string, key awsKey) error {
	return inst.Admin().Seed(ctx, map[string]any{"iamUsers": []map[string]any{{
		"name":       name,
		"accessKeys": []map[string]string{{"accessKeyId": key.id, "secretAccessKey": key.secret}},
	}}})
}

// httpStatusOf returns the HTTP status of an SDK error, or 0.
func httpStatusOf(err error) int {
	var re *awshttp.ResponseError
	if errors.As(err, &re) {
		return re.HTTPStatusCode()
	}

	var ge *googleapi.Error
	if errors.As(err, &ge) {
		return ge.Code
	}

	var ae *azcore.ResponseError
	if errors.As(err, &ae) {
		return ae.StatusCode
	}

	var de *apierr.APIError
	if errors.As(err, &de) {
		return de.StatusCode
	}

	return 0
}

// apiCodeOf returns the error code an SDK parsed from an error answer, or "".
func apiCodeOf(err error) string {
	var ae smithy.APIError
	if errors.As(err, &ae) {
		return ae.ErrorCode()
	}

	var re *azcore.ResponseError
	if errors.As(err, &re) {
		return re.ErrorCode
	}

	var de *apierr.APIError
	if errors.As(err, &de) {
		return de.ErrorCode
	}

	return ""
}

// wantAPIError checks that err is an SDK error with HTTP status and code.
func wantAPIError(op string, err error, status int, code string) error {
	if err == nil {
		return fmt.Errorf("%w: %s succeeded, want %d %s", errUnexpected, op, status, code)
	}

	if got := httpStatusOf(err); got != status {
		return fmt.Errorf("%w: %s: status %d, want %d: %v", errUnexpected, op, got, status, err)
	}

	if got := apiCodeOf(err); code != "" && got != code {
		return fmt.Errorf("%w: %s: code %q, want %q: %v", errUnexpected, op, got, code, err)
	}

	return nil
}

// errUnexpected marks an answer that does not match a row's expectation.
var errUnexpected = errors.New("unexpected answer")

// rawResponse is a plain HTTP answer, read whole.
type rawResponse struct {
	Status int
	Header http.Header
	Body   []byte
}

// rawCall sends one request the way curl does, over the instance's client
// (no proxy; it trusts the Azure listener's certificate).
func rawCall(ctx context.Context, inst *servetest.Instance, method, url, body string, header map[string]string) (*rawResponse, error) {
	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}

	req, err := http.NewRequestWithContext(ctx, method, url, rdr)
	if err != nil {
		return nil, err
	}

	for k, v := range header {
		req.Header.Set(k, v)
	}

	return rawDo(inst, req)
}

// rawDo sends req over the instance's client and reads the answer whole.
func rawDo(inst *servetest.Instance, req *http.Request) (*rawResponse, error) {
	resp, err := inst.HTTPClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	return &rawResponse{Status: resp.StatusCode, Header: resp.Header, Body: b}, nil
}

// want checks the status of a raw answer.
func (r *rawResponse) want(op string, status ...int) error {
	if slices.Contains(status, r.Status) {
		return nil
	}

	return fmt.Errorf("%w: %s: status %d, want %v: %s", errUnexpected, op, r.Status, status, r.Body)
}

// jsonField decodes the raw answer as JSON and returns the value at the dotted
// path ("error.code"), or nil.
func (r *rawResponse) jsonField(path string) any {
	var v any
	if json.Unmarshal(r.Body, &v) != nil {
		return nil
	}

	for _, key := range strings.Split(path, ".") {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}

		v = m[key]
	}

	return v
}

// Azure identities the rows use.
const (
	azureSub    = "00000000-0000-0000-0000-000000000000"
	azureTenant = "11111111-1111-1111-1111-111111111111"
	azureOID    = "22222222-2222-2222-2222-222222222222"
	armAudience = "https://management.azure.com/"
)

// azureJWT is an Azure AD style access token for aud that expires at exp. The
// emulator checks the claims, not the signature, as its --enforce-auth help
// says.
func azureJWT(aud string, exp time.Time) string {
	enc := base64.RawURLEncoding
	claims, _ := json.Marshal(map[string]any{
		"aud": aud, "exp": exp.Unix(), "nbf": exp.Add(-2 * time.Hour).Unix(),
		"iss": "https://sts.windows.net/" + azureTenant + "/", "tid": azureTenant, "oid": azureOID, "sub": azureOID,
	})

	return enc.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`)) + "." + enc.EncodeToString(claims) + "." +
		enc.EncodeToString([]byte("servetest"))
}

// armHeaders are the headers of an ARM request with a valid bearer token.
func armHeaders() map[string]string {
	return map[string]string{
		"Content-Type":  "application/json",
		"Authorization": "Bearer " + azureJWT(armAudience, time.Now().Add(time.Hour)),
	}
}

// armURL is the ARM URL of path with api-version v.
func armURL(inst *servetest.Instance, path, v string) string {
	return inst.URL[servetest.Azure] + path + "?api-version=" + v
}

// ensureAzureSubscription makes sure subscription id exists, seeding it
// through the admin endpoint when serve was not started with it.
func ensureAzureSubscription(ctx context.Context, inst *servetest.Instance, id string) error {
	return sdkconfig.EnsureAzureSubscription(ctx, inst.URL[servetest.Azure], armClient(inst),
		sdkconfig.AdminTarget{Endpoint: inst.URL[servetest.Azure], Token: inst.AdminToken}, id)
}

// armClient is the instance's client with a valid ARM bearer token on every
// request that carries no Authorization header, as an Azure credential adds
// it. Requests that carry one (the admin seed) keep theirs.
func armClient(inst *servetest.Instance) *http.Client {
	c := *inst.HTTPClient()
	c.Transport = armBearer{base: c.Transport}

	return &c
}

type armBearer struct{ base http.RoundTripper }

func (a armBearer) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Header.Get("Authorization") == "" {
		r = r.Clone(r.Context())
		r.Header.Set("Authorization", "Bearer "+azureJWT(armAudience, time.Now().Add(time.Hour)))
	}

	return a.base.RoundTrip(r)
}

// ociProvider is the oci-go-sdk configuration for the default tenancy.
func ociProvider() (common.ConfigurationProvider, error) { return sdkconfig.OCI() }
