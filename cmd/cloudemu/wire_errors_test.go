//go:build unix

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"cloud.google.com/go/bigtable"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/data/azcosmos"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/storage/armstorage"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azsecrets"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/core"
	"google.golang.org/api/googleapi"
	pubsub "google.golang.org/api/pubsub/v1"
	"google.golang.org/grpc/status"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// updateGoldens rewrites the goldens of the test run: testdata/errors for wire
// error rows without a gap, and testdata/state_golden.json.
var updateGoldens = flag.Bool("update", false, "rewrite the goldens under testdata of the tests run")

// wireErrorRow is one row of TestServeWireErrors: an SDK call that fails, the
// code the SDK parses and the status, and the golden of the normalised
// answer in testdata/errors/<Label>.golden.
type wireErrorRow struct {
	Label  string
	Name   string
	Opts   []servetest.Option
	Gap    *servetest.Gap
	Code   string
	Status int
	Call   func(ctx context.Context, inst *servetest.Instance, c *capture) error
}

// TestServeWireErrors holds the wire error rows: each cloud's SDK reads the
// error code, status and message of a failed call, and the body is the shape
// the cloud's protocol documents. A row whose body differs from the cloud
// carries a gap and a hand-written golden of the documented shape.
func TestServeWireErrors(t *testing.T) {
	rows := []wireErrorRow{
		{Label: "x03", Name: "aws/error/dynamodb-not-found", Code: "ResourceNotFoundException", Status: http.StatusBadRequest, Call: dynamoDBNotFound},
		{Label: "x05", Name: "aws/error/s3-nosuchkey", Code: "NoSuchKey", Status: http.StatusNotFound, Call: s3NoSuchKey},
		{Label: "x06a", Name: "aws/error/s3-bucket-already-owned", Code: "BucketAlreadyOwnedByYou", Status: http.StatusConflict,
			Call: s3BucketAlreadyOwned},
		{Label: "x09a", Name: "azure/error/arm-not-found", Code: "ResourceNotFound", Status: http.StatusNotFound, Call: armNotFound},
		// Real ARM answers StorageAccountInAnotherResourceGroup when the name
		// is taken in the same subscription (StorageAccountAlreadyTaken when
		// another subscription holds it).
		{Label: "x09b", Name: "azure/error/arm-conflict", Code: "StorageAccountInAnotherResourceGroup", Status: http.StatusConflict,
			Call: armConflict},
		{Label: "x10", Name: "azure/error/blob-not-found", Code: "BlobNotFound", Status: http.StatusNotFound, Call: blobNotFound},
		{Label: "x11a", Name: "azure/error/keyvault-secret-not-found", Code: "SecretNotFound", Status: http.StatusNotFound,
			Call: keyVaultSecretNotFound},
		// azcosmos sets ResponseError.ErrorCode to the HTTP status line; the
		// Cosmos code "NotFound" is in the body the golden holds.
		{Label: "x11b", Name: "azure/error/cosmos-not-found", Code: "404 Not Found", Status: http.StatusNotFound, Call: cosmosNotFound},
		{Label: "x12a", Name: "gcp/error/pubsub-not-found", Code: "NOT_FOUND", Status: http.StatusNotFound, Call: pubsubNotFound},
		{Label: "x12b", Name: "gcp/error/pubsub-already-exists", Code: "ALREADY_EXISTS", Status: http.StatusConflict, Call: pubsubAlreadyExists},
		{Label: "x13b", Name: "gcp/error/bigtable-grpc-not-found", Code: "NotFound",
			Opts: []servetest.Option{servetest.WithProviders(servetest.GCP, servetest.GCPGRPC)}, Call: bigtableNotFound},
		{Label: "x20", Name: "oci/error/not-authorized-or-not-found", Code: "NotAuthorizedOrNotFound", Status: http.StatusNotFound,
			Opts: []servetest.Option{servetest.WithProviders(servetest.OCI)}, Call: ociNotFound},
	}

	serveRows := make([]serveRow, 0, len(rows))

	for _, r := range rows {
		serveRows = append(serveRows, serveRow{Name: r.Name, Opts: r.Opts, Gap: r.Gap, Run: func(t *testing.T, inst *servetest.Instance) error {
			return r.check(t, inst)
		}})
	}

	runServeRows(t, serveRows)
}

// check runs the row's call and compares what the SDK parsed and what the
// listener sent with the row.
func (r wireErrorRow) check(t *testing.T, inst *servetest.Instance) error {
	c := newCapture(inst)

	err := r.Call(t.Context(), inst, c)
	if err == nil {
		return fmt.Errorf("%w: the call succeeded", errUnexpected)
	}

	if code := wireCodeOf(err); code != r.Code {
		return fmt.Errorf("%w: SDK code %q, want %q: %v", errUnexpected, code, r.Code, err)
	}

	resp := c.lastResponse()

	if r.Status != 0 && (resp == nil || resp.Status != r.Status) {
		return fmt.Errorf("%w: status %v, want %d", errUnexpected, statusOf(resp), r.Status)
	}

	msg := wireMessageOf(err, resp)
	if p := internalPrefix.FindString(msg); p != "" {
		return fmt.Errorf("%w: message %q carries the internal prefix %q", errUnexpected, msg, p)
	}

	got, err := goldenOf(resp, err)
	if err != nil {
		return err
	}

	return compareGolden(r.Label, r.Gap, got)
}

func statusOf(resp *rawResponse) any {
	if resp == nil {
		return "no HTTP response"
	}

	return resp.Status
}

// internalPrefix matches an emulator error prefix leaking into a message: a
// cerrors code ("NotFound: ...") or a component name ("k8s api: ", "ocm: ").
var internalPrefix = regexp.MustCompile(`(^|: )(` + codeNamePattern() + `|Code\(\d+\)|k8s api|ocm): `)

// codeNamePattern lists every cerrors code name, so a new code is caught too.
func codeNamePattern() string {
	names := []string{cerrors.OK.String()}
	for _, c := range cerrors.Codes() {
		names = append(names, c.String())
	}

	return strings.Join(names, "|")
}

// capture is a transport that keeps the last response it saw, body included,
// so a row can compare the bytes behind the SDK's error. It serves as an
// aws.HTTPClient, an azcore transporter and an OCI dispatcher through Do.
type capture struct {
	base http.RoundTripper
	mu   sync.Mutex
	last *rawResponse
}

func newCapture(inst *servetest.Instance) *capture {
	base := inst.HTTPClient().Transport
	if base == nil {
		base = http.DefaultTransport
	}

	return &capture{base: base}
}

func (c *capture) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := c.base.RoundTrip(r)
	if err != nil {
		return nil, err
	}

	b, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	if err != nil {
		return nil, err
	}

	resp.Body = io.NopCloser(bytes.NewReader(b))

	c.mu.Lock()
	c.last = &rawResponse{Status: resp.StatusCode, Header: resp.Header.Clone(), Body: b}
	c.mu.Unlock()

	return resp, nil
}

func (c *capture) Do(r *http.Request) (*http.Response, error) { return c.client().Do(r) }

func (c *capture) client() *http.Client { return &http.Client{Transport: c} }

func (c *capture) lastResponse() *rawResponse {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.last
}

// wireCodeOf is the error code the SDK parsed: the AWS error code, the Azure
// error code, the google.rpc status name (or the GCS reason) of a REST error,
// the gRPC code name, or the OCI service code.
func wireCodeOf(err error) string {
	var (
		api  smithy.APIError
		az   *azcore.ResponseError
		gapi *googleapi.Error
		oci  common.ServiceError
	)

	switch {
	case errors.As(err, &api):
		return api.ErrorCode()
	case errors.As(err, &az):
		return az.ErrorCode
	case errors.As(err, &gapi):
		var body struct {
			Error struct {
				Status string `json:"status"`
			} `json:"error"`
		}

		if json.Unmarshal([]byte(gapi.Body), &body) == nil && body.Error.Status != "" && len(gapi.Errors) == 0 {
			return body.Error.Status
		}

		if len(gapi.Errors) > 0 {
			return gapi.Errors[0].Reason
		}

		return body.Error.Status
	case errors.As(err, &oci):
		return oci.GetCode()
	}

	if s, ok := status.FromError(err); ok {
		return s.Code().String()
	}

	return ""
}

// wireMessageOf is the error message the SDK parsed, or the body's message
// where the SDK keeps none.
func wireMessageOf(err error, resp *rawResponse) string {
	var (
		api  smithy.APIError
		gapi *googleapi.Error
		oci  common.ServiceError
	)

	switch {
	case errors.As(err, &api):
		return api.ErrorMessage()
	case errors.As(err, &gapi):
		return gapi.Message
	case errors.As(err, &oci):
		return oci.GetMessage()
	}

	if s, ok := status.FromError(err); ok && resp == nil {
		return s.Message()
	}

	if resp == nil {
		return ""
	}

	if m := regexp.MustCompile(`<Message>([^<]*)</Message>`).FindSubmatch(resp.Body); m != nil {
		return string(m[1])
	}

	for _, path := range []string{"error.message", "message", "Message"} {
		if m, ok := resp.jsonField(path).(string); ok {
			return m
		}
	}

	return ""
}

// goldenOf renders the normalised answer: the status line and the compared
// headers, then the body (JSON as sorted JSON, other bodies as text). A
// gRPC error with no HTTP response renders its code and message.
func goldenOf(resp *rawResponse, callErr error) (string, error) {
	var b strings.Builder

	if resp == nil {
		s, _ := status.FromError(callErr)
		fmt.Fprintf(&b, "grpc-code: %s\nmessage: %s\n", s.Code(), normaliseText(s.Message()))

		return b.String(), nil
	}

	fmt.Fprintf(&b, "status: %d\n", resp.Status)

	for _, h := range []string{"Content-Type", "X-Amzn-Errortype", "X-Ms-Error-Code", "Www-Authenticate"} {
		if v := resp.Header.Get(h); v != "" {
			fmt.Fprintf(&b, "%s: %s\n", h, normaliseText(v))
		}
	}

	b.WriteString("\n")

	body, err := normaliseBody(resp.Header.Get("Content-Type"), resp.Body)
	if err != nil {
		return "", err
	}

	b.WriteString(body)
	b.WriteString("\n")

	return b.String(), nil
}

var (
	reHost    = regexp.MustCompile(`(127\.0\.0\.1|localhost):\d+`)
	reUUID    = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)
	reRFC3339 = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})`)
	reRFC1123 = regexp.MustCompile(`(Mon|Tue|Wed|Thu|Fri|Sat|Sun), \d{2} (Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec) ` +
		`\d{4} \d{2}:\d{2}:\d{2} (GMT|UTC|[+-]\d{4})`)
	reXMLReqID = regexp.MustCompile(`<(RequestId|RequestID|requestId)>[^<]*</(RequestId|RequestID|requestId)>`)
)

// requestIDKeys are the JSON fields that carry a request id, lower case.
var requestIDKeys = map[string]bool{"requestid": true, "request_id": true, "opc-request-id": true}

func normaliseText(s string) string {
	s = reXMLReqID.ReplaceAllString(s, "<$1>{reqid}</$2>")
	s = reUUID.ReplaceAllString(s, "{uuid}")
	s = reRFC3339.ReplaceAllString(s, "{time}")
	s = reRFC1123.ReplaceAllString(s, "{time}")

	return reHost.ReplaceAllString(s, "{host}")
}

func normaliseBody(contentType string, body []byte) (string, error) {
	var v any

	switch {
	case strings.Contains(contentType, "json") && len(bytes.TrimSpace(body)) > 0:
		if err := json.Unmarshal(body, &v); err != nil {
			return "", fmt.Errorf("decode JSON body: %w: %s", err, body)
		}
	default:
		return normaliseText(strings.TrimSpace(string(body))), nil
	}

	out, err := json.MarshalIndent(normaliseJSON(v), "", "  ")

	return string(out), err
}

func normaliseJSON(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			if requestIDKeys[strings.ToLower(k)] {
				x[k] = "{reqid}"
				continue
			}

			x[k] = normaliseJSON(e)
		}

		return x
	case []any:
		for i, e := range x {
			x[i] = normaliseJSON(e)
		}

		return x
	case string:
		return normaliseText(x)
	}

	return v
}

// compareGolden compares got with testdata/errors/<label>.golden. With
// -update it rewrites the golden of a row without a gap; a gap row's golden
// is the documented shape, written by hand, and never rewritten.
func compareGolden(label string, gap *servetest.Gap, got string) error {
	path := filepath.Join("testdata", "errors", label+".golden")

	if *updateGoldens && gap == nil {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}

		return os.WriteFile(path, []byte(got), 0o600)
	}

	want, err := os.ReadFile(path)
	if err != nil {
		return err
	}

	// A hand-written golden names its documentation URL on the first line.
	wantText := string(want)
	if strings.HasPrefix(wantText, "# ") {
		wantText = wantText[strings.Index(wantText, "\n")+1:]
	}

	if wantText != got {
		return fmt.Errorf("%w: golden diff for %s:\n--- want\n%s\n--- got\n%s", errUnexpected, path, wantText, got)
	}

	return nil
}

// awsCaptured is the AWS config for the fake key with c as the HTTP client
// and retries off.
func awsCaptured(inst *servetest.Instance, region string, c *capture) aws.Config {
	cfg := awsConfig(inst, region, fakeAWSKey)
	cfg.HTTPClient = c
	cfg.Retryer = func() aws.Retryer { return aws.NopRetryer{} }

	return cfg
}

func dynamoDBNotFound(ctx context.Context, inst *servetest.Instance, c *capture) error {
	_, err := dynamodb.NewFromConfig(awsCaptured(inst, "us-east-1", c)).DescribeTable(ctx,
		&dynamodb.DescribeTableInput{TableName: aws.String("x03-missing")})

	return err
}

func s3NoSuchKey(ctx context.Context, inst *servetest.Instance, c *capture) error {
	s3c := s3.NewFromConfig(awsCaptured(inst, "us-east-1", c), func(o *s3.Options) { o.UsePathStyle = true })

	if _, err := s3c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String("x05-bucket")}); err != nil {
		return fmt.Errorf("setup: %w", err)
	}

	_, err := s3c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String("x05-bucket"), Key: aws.String("missing")})

	return err
}

// s3BucketAlreadyOwned creates a bucket twice outside us-east-1, where S3
// answers 409 (us-east-1 answers 200 for legacy compatibility).
func s3BucketAlreadyOwned(ctx context.Context, inst *servetest.Instance, c *capture) error {
	s3c := s3.NewFromConfig(awsCaptured(inst, "eu-west-1", c), func(o *s3.Options) { o.UsePathStyle = true })
	in := &s3.CreateBucketInput{Bucket: aws.String("x06a-bucket"), CreateBucketConfiguration: &s3types.CreateBucketConfiguration{
		LocationConstraint: s3types.BucketLocationConstraintEuWest1,
	}}

	if _, err := s3c.CreateBucket(ctx, in); err != nil {
		return fmt.Errorf("setup: %w", err)
	}

	_, err := s3c.CreateBucket(ctx, in)

	return err
}

// azureCaptured are ARM client options over c.
func azureCaptured(inst *servetest.Instance, c *capture) *armresources.ClientFactory {
	f, _ := armresources.NewClientFactory(azureSub, sdkconfig.AzureCredential(), sdkconfig.AzureClientOptions(inst.URL[servetest.Azure], c.client()))

	return f
}

func armNotFound(ctx context.Context, inst *servetest.Instance, c *capture) error {
	if err := ensureAzureSubscription(ctx, inst, azureSub); err != nil {
		return err
	}

	if _, err := azureCaptured(inst, c).NewResourceGroupsClient().CreateOrUpdate(ctx, "rg-x09a",
		armresources.ResourceGroup{Location: to.Ptr("eastus")}, nil); err != nil {
		return fmt.Errorf("setup: %w", err)
	}

	vnets, err := armnetwork.NewVirtualNetworksClient(azureSub, sdkconfig.AzureCredential(),
		sdkconfig.AzureClientOptions(inst.URL[servetest.Azure], c.client()))
	if err != nil {
		return err
	}

	_, err = vnets.Get(ctx, "rg-x09a", "x09a-missing", nil)

	return err
}

// armConflict creates a storage account whose name another resource group
// already holds: names are global, so ARM answers 409.
func armConflict(ctx context.Context, inst *servetest.Instance, c *capture) error {
	if err := ensureAzureSubscription(ctx, inst, azureSub); err != nil {
		return err
	}

	opts := sdkconfig.AzureClientOptions(inst.URL[servetest.Azure], c.client())
	groups := azureCaptured(inst, c).NewResourceGroupsClient()

	accounts, err := armstorage.NewAccountsClient(azureSub, sdkconfig.AzureCredential(), opts)
	if err != nil {
		return err
	}

	create := func(rg string) error {
		poller, err := accounts.BeginCreate(ctx, rg, "x09bshared", armstorage.AccountCreateParameters{
			Location: to.Ptr("eastus"), Kind: to.Ptr(armstorage.KindStorageV2),
			SKU: &armstorage.SKU{Name: to.Ptr(armstorage.SKUNameStandardLRS)},
		}, nil)
		if err != nil {
			return err
		}

		_, err = poller.PollUntilDone(ctx, nil)

		return err
	}

	for _, rg := range []string{"rg-x09b-1", "rg-x09b-2"} {
		if _, err := groups.CreateOrUpdate(ctx, rg, armresources.ResourceGroup{Location: to.Ptr("eastus")}, nil); err != nil {
			return fmt.Errorf("setup %s: %w", rg, err)
		}
	}

	if err := create("rg-x09b-1"); err != nil {
		return fmt.Errorf("setup account: %w", err)
	}

	return create("rg-x09b-2")
}

func blobNotFound(ctx context.Context, inst *servetest.Instance, c *capture) error {
	opts := sdkconfig.AzureClientOptions(inst.URL[servetest.Azure], c.client())

	bc, err := azblob.NewClientWithNoCredential(inst.URL[servetest.Azure]+"/", &azblob.ClientOptions{ClientOptions: opts.ClientOptions})
	if err != nil {
		return err
	}

	if _, err := bc.CreateContainer(ctx, "x10", nil); err != nil {
		return fmt.Errorf("setup: %w", err)
	}

	_, err = bc.DownloadStream(ctx, "x10", "missing.txt", nil)

	return err
}

func keyVaultSecretNotFound(ctx context.Context, inst *servetest.Instance, c *capture) error {
	sc, err := azsecrets.NewClient(inst.URL[servetest.Azure]+"/x11a-vault", sdkconfig.AzureCredential(), &azsecrets.ClientOptions{
		ClientOptions:                        azcore.ClientOptions{Transport: c.client(), Retry: policy.RetryOptions{MaxRetries: -1}},
		DisableChallengeResourceVerification: true,
	})
	if err != nil {
		return err
	}

	_, err = sc.GetSecret(ctx, "missing", "", nil)

	return err
}

func cosmosNotFound(ctx context.Context, inst *servetest.Instance, c *capture) error {
	cred, err := azcosmos.NewKeyCredential("C2y6yDjf5/R+ob0N8A7Cgv30VRDJIWEHLM+4QDU5DE2nQ9nDuVTqobD4b8mGGyPMbIZnqyMsEcaGQy67XIw/Jw==")
	if err != nil {
		return err
	}

	cc, err := azcosmos.NewClientWithKey(inst.URL[servetest.Azure], cred, &azcosmos.ClientOptions{
		ClientOptions: azcore.ClientOptions{Transport: c.client(), Retry: policy.RetryOptions{MaxRetries: -1}},
	})
	if err != nil {
		return err
	}

	if _, err := cc.CreateDatabase(ctx, azcosmos.DatabaseProperties{ID: "x11b"}, nil); err != nil {
		return fmt.Errorf("setup database: %w", err)
	}

	db, err := cc.NewDatabase("x11b")
	if err != nil {
		return err
	}

	if _, err := db.CreateContainer(ctx, azcosmos.ContainerProperties{
		ID: "items", PartitionKeyDefinition: azcosmos.PartitionKeyDefinition{Paths: []string{"/pk"}},
	}, nil); err != nil {
		return fmt.Errorf("setup container: %w", err)
	}

	items, err := db.NewContainer("items")
	if err != nil {
		return err
	}

	_, err = items.ReadItem(ctx, azcosmos.NewPartitionKeyString("p"), "missing", nil)

	return err
}

func pubsubService(ctx context.Context, inst *servetest.Instance, c *capture) (*pubsub.Service, error) {
	return pubsub.NewService(ctx, sdkconfig.GCP(inst.URL[servetest.GCP], c.client(), "")...)
}

func pubsubNotFound(ctx context.Context, inst *servetest.Instance, c *capture) error {
	ps, err := pubsubService(ctx, inst, c)
	if err != nil {
		return err
	}

	_, err = ps.Projects.Topics.Get("projects/" + defaultProject + "/topics/x12a-missing").Context(ctx).Do()

	return err
}

func pubsubAlreadyExists(ctx context.Context, inst *servetest.Instance, c *capture) error {
	ps, err := pubsubService(ctx, inst, c)
	if err != nil {
		return err
	}

	topic := "projects/" + defaultProject + "/topics/x12b"
	if _, err := ps.Projects.Topics.Create(topic, &pubsub.Topic{}).Context(ctx).Do(); err != nil {
		return fmt.Errorf("setup: %w", err)
	}

	_, err = ps.Projects.Topics.Create(topic, &pubsub.Topic{}).Context(ctx).Do()

	return err
}

func bigtableNotFound(ctx context.Context, inst *servetest.Instance, _ *capture) error {
	addr := inst.URL[servetest.GCPGRPC]
	if err := createBigtableInstance(ctx, addr, "", "x13b"); err != nil {
		return fmt.Errorf("setup: %w", err)
	}

	ac, err := bigtable.NewAdminClient(ctx, defaultProject, "x13b", sdkconfig.GCPGRPC(addr, "")...)
	if err != nil {
		return err
	}
	defer ac.Close()

	_, err = ac.TableInfo(ctx, "missing")

	return err
}

func ociNotFound(ctx context.Context, inst *servetest.Instance, c *capture) error {
	_, vn, err := ociClients(inst)
	if err != nil {
		return err
	}

	vn.HTTPClient = c

	_, err = vn.GetVcn(ctx, core.GetVcnRequest{VcnId: common.String("ocid1.vcn.oc1.iad.aaaaaaaamissingx20")})

	return err
}
