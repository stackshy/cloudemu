//go:build unix

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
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
	"time"

	"cloud.google.com/go/bigtable"
	"cloud.google.com/go/storage"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/data/azcosmos"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/dns/armdns"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/storage/armstorage"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azsecrets"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	ddbtypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ecr"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/aws-sdk-go-v2/service/sns"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/smithy-go"
	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/core"
	"github.com/oracle/oci-go-sdk/v65/objectstorage"
	"google.golang.org/api/bigquery/v2"
	"google.golang.org/api/compute/v1"
	dns "google.golang.org/api/dns/v1"
	"google.golang.org/api/googleapi"
	pubsub "google.golang.org/api/pubsub/v1"
	"google.golang.org/api/secretmanager/v1"
	"google.golang.org/grpc/status"
	corev1 "k8s.io/api/core/v1"
	kerrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/stackshy/cloudemu/v2/config"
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
	Leg    servetest.Leg // CI leg of a row whose name does not start with a cloud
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
		{Label: "x01", Name: "aws/error/ec2-query", Code: "InvalidVpcID.NotFound", Status: http.StatusBadRequest,
			Call: ec2VPCNotFound},
		{Label: "x02", Name: "aws/error/iam-query", Code: "NoSuchEntity", Status: http.StatusNotFound,
			Call: iamUserNotFound},
		{Label: "injected-sns-throttled", Name: "aws/error/sns-throttled", Code: "Throttled", Status: http.StatusTooManyRequests,
			Call: snsInjectedThrottled},
		{Label: "injected-sqs-throttled", Name: "aws/error/sqs-throttled", Code: "RequestThrottled", Status: http.StatusBadRequest,
			Call: sqsInjectedThrottled},
		{Label: "injected-dynamodb-unavailable", Name: "aws/error/dynamodb-unavailable", Code: "ServiceUnavailable",
			Status: http.StatusServiceUnavailable, Call: dynamoDBInjectedUnavailable},
		{Label: "x07", Name: "aws/error/lambda-not-found", Code: "ResourceNotFoundException", Status: http.StatusNotFound, Call: lambdaNotFound},
		{Label: "x08", Name: "aws/error/lambda-conflict", Code: "ResourceConflictException", Status: http.StatusConflict, Call: lambdaConflict},
		{Label: "injected-lambda-throttled", Name: "aws/error/lambda-throttled", Code: "TooManyRequestsException",
			Status: http.StatusTooManyRequests, Call: lambdaInjectedThrottled},
		{Label: "ecr-manifest-unknown", Name: "aws/error/ecr-registry-manifest-unknown", Code: "MANIFEST_UNKNOWN", Status: http.StatusNotFound,
			Call: ecrManifestUnknown},
		{Label: "x05", Name: "aws/error/s3-nosuchkey", Code: "NoSuchKey", Status: http.StatusNotFound, Call: s3NoSuchKey},
		{Label: "x06a", Name: "aws/error/s3-bucket-already-owned", Code: "BucketAlreadyOwnedByYou", Status: http.StatusConflict,
			Call: s3BucketAlreadyOwned},
		{Label: "injected-s3-unavailable", Name: "aws/error/s3-unavailable", Code: "ServiceUnavailable",
			Status: http.StatusServiceUnavailable, Call: s3InjectedUnavailable},
		{Label: "injected-cloudwatch-throttled", Name: "aws/error/cloudwatch-throttled", Code: "ThrottlingException",
			Status: http.StatusBadRequest, Call: cloudWatchInjectedThrottled},
		{Label: "x09a", Name: "azure/error/arm-not-found", Code: "ResourceNotFound", Status: http.StatusNotFound, Call: armNotFound},
		// Real ARM answers StorageAccountInAnotherResourceGroup when the name
		// is taken in the same subscription (StorageAccountAlreadyTaken when
		// another subscription holds it).
		{Label: "x09b", Name: "azure/error/arm-conflict", Code: "StorageAccountInAnotherResourceGroup", Status: http.StatusConflict,
			Call: armConflict},
		{Label: "dns-stale-etag", Name: "azure/error/if-match-412", Code: "PreconditionFailed", Status: http.StatusPreconditionFailed,
			Call: armDNSStaleEtag},
		{Label: "subnet-in-use", Name: "azure/error/subnet-in-use", Code: "InUseSubnetCannotBeDeleted", Status: http.StatusBadRequest,
			Call: armSubnetInUse},
		{Label: "tag-name-in-use", Name: "azure/error/tag-name-in-use", Code: "Conflict", Status: http.StatusConflict,
			Call: armTagNameInUse},
		{Label: "x10", Name: "azure/error/blob-not-found", Code: "BlobNotFound", Status: http.StatusNotFound, Call: blobNotFound},
		{Label: "x11a", Name: "azure/error/keyvault-secret-not-found", Code: "SecretNotFound", Status: http.StatusNotFound,
			Call: keyVaultSecretNotFound},
		{Label: "injected-keyvault-throttled", Name: "azure/error/keyvault-throttled", Code: "Throttled",
			Status: http.StatusTooManyRequests, Call: keyVaultInjectedThrottled},
		{Label: "injected-blob-throttled", Name: "azure/error/blob-throttled", Code: "ServerBusy",
			Status: http.StatusServiceUnavailable, Call: blobInjectedThrottled},
		// azcosmos sets ResponseError.ErrorCode to the HTTP status line; the
		// Cosmos code "NotFound" is in the body the golden holds.
		{Label: "x11b", Name: "azure/error/cosmos-not-found", Code: "404 Not Found", Status: http.StatusNotFound, Call: cosmosNotFound},
		{Label: "x12a", Name: "gcp/error/pubsub-not-found", Code: "NOT_FOUND", Status: http.StatusNotFound, Call: pubsubNotFound},
		{Label: "x12b", Name: "gcp/error/pubsub-already-exists", Code: "ALREADY_EXISTS", Status: http.StatusConflict, Call: pubsubAlreadyExists},
		{Label: "x13a", Name: "gcp/error/gcs-json-not-found", Code: "notFound", Status: http.StatusNotFound,
			Call: gcsObjectNotFound},
		{Label: "x18", Name: "gcp/error/gcs-xml-nosuchbucket", Code: "NoSuchBucket", Status: http.StatusNotFound,
			Call: gcsXMLNoSuchBucket},
		{Label: "injected-gcs-throttled", Name: "gcp/error/gcs-throttled", Code: "rateLimitExceeded", Status: http.StatusTooManyRequests,
			Call: gcsInjectedThrottled},
		{Label: "compute-legacy-shape", Name: "gcp/error/compute-legacy-shape", Code: "notFound", Status: http.StatusNotFound,
			Call: computeInstanceNotFound},
		{Label: "disk-in-use", Name: "gcp/error/disk-in-use", Code: "resourceInUseByAnotherResource", Status: http.StatusBadRequest,
			Call: computeDiskInUse},
		{Label: "bigquery-stale-etag", Name: "gcp/error/bigquery-stale-etag", Code: "conditionNotMet", Status: http.StatusPreconditionFailed,
			Call: bigQueryStaleEtag},
		{Label: "injected-grpc-unauthenticated", Name: "gcp/error/grpc-unauthenticated", Code: "Unauthenticated",
			Opts: []servetest.Option{servetest.WithProviders(servetest.GCP, servetest.GCPGRPC)}, Call: bigtableInjectedUnauthenticated},
		{Label: "x13b", Name: "gcp/error/bigtable-grpc-not-found", Code: "NotFound",
			Opts: []servetest.Option{servetest.WithProviders(servetest.GCP, servetest.GCPGRPC)}, Call: bigtableNotFound},
		{Label: "x20", Name: "oci/error/not-authorized-or-not-found", Code: "NotAuthorizedOrNotFound", Status: http.StatusNotFound,
			Opts: []servetest.Option{servetest.WithProviders(servetest.OCI)}, Call: ociNotFound},
		{Label: "injected-unavailable", Name: "azure/error/injected-unavailable", Code: "ServiceUnavailable",
			Status: http.StatusServiceUnavailable, Call: armInjectedUnavailable},
		{Label: "injected-throttled", Name: "gcp/error/injected-throttled", Code: "rateLimitExceeded",
			Status: http.StatusTooManyRequests, Call: dnsInjectedThrottled},
		{Label: "injected-unauthenticated", Name: "oci/error/injected-unauthenticated", Code: "NotAuthenticated",
			Status: http.StatusUnauthorized,
			Opts:   []servetest.Option{servetest.WithProviders(servetest.OCI)}, Call: ociInjectedUnauthenticated},
		{Label: "x14", Name: "k8s/error/not-found-message", Leg: servetest.LegOther, Code: "NotFound", Status: http.StatusNotFound,
			Opts: []servetest.Option{servetest.WithProviders(servetest.AWS, servetest.K8s)}, Call: k8sConfigMapNotFound},
		{Label: "x15", Name: "aws/error/ocm-not-found", Code: "CLUSTERS-MGMT-404", Status: http.StatusNotFound,
			Call: ocmClusterNotFound},
	}

	serveRows := make([]serveRow, 0, len(rows))

	for _, r := range rows {
		serveRows = append(serveRows, r.serveRow())
	}

	for _, c := range faultCells() {
		serveRows = append(serveRows, c.reached(), c.shape())
	}

	runServeRows(t, serveRows)
}

func (r wireErrorRow) serveRow() serveRow {
	return serveRow{Name: r.Name, Leg: r.Leg, Opts: r.Opts, Gap: r.Gap, Run: func(t *testing.T, inst *servetest.Instance) error {
		return r.check(t, inst)
	}}
}

// faultCell is one codec of x16 (Throttled) or x17 (PermissionDenied): an SDK
// call that succeeds, and fails once Fault is injected into its provider call.
type faultCell struct {
	Set, Codec string // the cell is <Set>/<Codec>, its golden <Set>-<Codec>
	Leg        servetest.Leg
	Clouds     []servetest.Cloud
	Fault      servetest.Fault
	Reached    *servetest.Gap // while the injected error does not reach the client
	Code       string
	Status     int
	Call       faultCall
}

// faultCall prepares a call that succeeds however often it runs.
type faultCall func(ctx context.Context, inst *servetest.Instance, c *capture) (func() error, error)

// reached is the row that needs the injected error to arrive, in any shape.
func (c faultCell) reached() serveRow {
	return serveRow{
		Name: c.Set + "/" + c.Codec + "/reached", Leg: c.Leg, Opts: []servetest.Option{servetest.WithProviders(c.Clouds...)},
		Gap: c.Reached, Run: func(t *testing.T, inst *servetest.Instance) error {
			return injectReaches(t.Context(), inst, c.Fault, c.Call)
		},
	}
}

// shape is the row that compares the answer with the documented one.
func (c faultCell) shape() serveRow {
	return wireErrorRow{
		Label: c.Set + "-" + c.Codec, Name: c.Set + "/" + c.Codec + "/shape", Leg: c.Leg,
		Opts: []servetest.Option{servetest.WithProviders(c.Clouds...)}, Code: c.Code, Status: c.Status,
		Call: func(ctx context.Context, inst *servetest.Instance, cp *capture) error {
			call, err := c.Call(ctx, inst, cp)
			if err != nil {
				return fmt.Errorf("setup: %w", err)
			}

			if err := inst.Admin().Inject(ctx, &c.Fault); err != nil {
				return err
			}

			return call()
		},
	}.serveRow()
}

// injectReaches runs the call without the fault, with it and after it is
// removed: only the one with it fails, and with the injected message.
func injectReaches(ctx context.Context, inst *servetest.Instance, f servetest.Fault, prepare faultCall) error {
	call, err := prepare(ctx, inst, newCapture(inst))
	if err != nil {
		return fmt.Errorf("setup: %w", err)
	}

	if err := call(); err != nil {
		return fmt.Errorf("before the rule: %w", err)
	}

	if err := inst.Admin().Inject(ctx, &f); err != nil {
		return err
	}

	if err := call(); err == nil {
		return fmt.Errorf("%w: the call succeeded despite rule %+v", errUnexpected, f)
	} else if !strings.Contains(err.Error(), f.Message) {
		return fmt.Errorf("%w: the call failed without the injected message %q: %w", errUnexpected, f.Message, err)
	}

	if err := inst.Admin().ClearInject(ctx, &f); err != nil {
		return err
	}

	if err := call(); err != nil {
		return fmt.Errorf("after the rule was removed: %w", err)
	}

	return nil
}

// faultCells are the x16 and x17 cells: how each protocol renders a throttled
// and a denied call.
func faultCells() []faultCell {
	onAWS, onAzure := []servetest.Cloud{servetest.AWS}, []servetest.Cloud{servetest.Azure}
	onGCP, onOCI := []servetest.Cloud{servetest.GCP}, []servetest.Cloud{servetest.OCI}
	onK8s := []servetest.Cloud{servetest.AWS, servetest.K8s}

	cells := []faultCell{
		{Codec: "s3", Leg: servetest.LegAWS, Clouds: onAWS, Fault: servetest.Fault{Native: "s3", Operation: "PutObject"}, Call: s3PutObject},
		{Codec: "dynamodb", Leg: servetest.LegAWS, Clouds: onAWS, Fault: servetest.Fault{Native: "dynamodb", Operation: "PutItemConditional"},
			Call: dynamoDBPutItem},
		{Codec: "sns-query", Leg: servetest.LegAWS, Clouds: onAWS, Fault: servetest.Fault{Native: "sns", Operation: "Publish"}, Call: snsPublish},
		{Codec: "lambda-restjson", Leg: servetest.LegAWS, Clouds: onAWS, Fault: servetest.Fault{Native: "lambda", Operation: "ListFunctions"},
			Call: lambdaListFunctions},
		{Codec: "cbor", Leg: servetest.LegAWS, Clouds: onAWS, Fault: servetest.Fault{Native: "cloudwatch", Operation: "PutMetricData"},
			Call: cloudWatchPutMetricData},
		// Resource groups have no driver API a rule can select, so the ARM
		// cell lists virtual networks.
		{Codec: "azure-arm", Leg: servetest.LegAzure, Clouds: onAzure, Fault: servetest.Fault{Native: "vnet", Operation: "DescribeVPCs"},
			Call: armListVNets},
		{Codec: "gcp-oneplatform", Leg: servetest.LegGCP, Clouds: onGCP,
			Fault: servetest.Fault{Cloud: "gcp", Native: "secretmanager", Operation: "ListSecrets"}, Call: gcpListSecrets},
		{Codec: "oci", Leg: servetest.LegOther, Clouds: onOCI, Fault: servetest.Fault{Native: "objectstorage", Operation: "ListBucketsIn"},
			Call: ociListBuckets},
		{Codec: "k8s", Leg: servetest.LegOther, Clouds: onK8s, Fault: servetest.Fault{Cloud: "kubernetes"}, Call: k8sGetConfigMap},
	}

	// The error each codec documents, and what it answers instead. An empty
	// code has no cell.
	answers := map[string]struct{ throttled, denied wireAnswer }{
		"s3": {
			wireAnswer{"SlowDown", http.StatusServiceUnavailable},
			wireAnswer{"AccessDenied", http.StatusForbidden},
		},
		"dynamodb": {
			wireAnswer{"ThrottlingException", http.StatusBadRequest},
			wireAnswer{"AccessDeniedException", http.StatusBadRequest},
		},
		"sns-query": {
			wireAnswer{"Throttled", http.StatusTooManyRequests},
			wireAnswer{"AuthorizationError", http.StatusForbidden},
		},
		"lambda-restjson": {
			throttled: wireAnswer{"TooManyRequestsException", http.StatusTooManyRequests},
		},
		"cbor": {
			throttled: wireAnswer{"ThrottlingException", http.StatusBadRequest},
		},
		"azure-arm": {
			wireAnswer{"TooManyRequests", http.StatusTooManyRequests},
			wireAnswer{"AuthorizationFailed", http.StatusForbidden},
		},
		// The Secret Manager client reads the reason of errors[0]; the google.rpc
		// status is in the golden.
		"gcp-oneplatform": {
			wireAnswer{"rateLimitExceeded", http.StatusTooManyRequests},
			wireAnswer{"forbidden", http.StatusForbidden},
		},
		"oci": {
			wireAnswer{"TooManyRequests", http.StatusTooManyRequests},
			wireAnswer{"NotAuthorizedOrNotFound", http.StatusNotFound},
		},
		"k8s": {
			wireAnswer{"TooManyRequests", http.StatusTooManyRequests},
			wireAnswer{"Forbidden", http.StatusForbidden},
		},
	}

	var out []faultCell

	for _, c := range cells {
		for _, v := range []struct {
			set, code string
			want      wireAnswer
		}{
			{"x16", "Throttled", answers[c.Codec].throttled},
			{"x17", "PermissionDenied", answers[c.Codec].denied},
		} {
			if v.want.code == "" {
				continue
			}

			c.Set, c.Code, c.Status = v.set, v.want.code, v.want.status
			c.Fault.Code, c.Fault.Message = v.code, "injected "+v.set

			out = append(out, c)
		}
	}

	return out
}

// wireAnswer is the code the SDK parses and the HTTP status of an answer.
type wireAnswer struct {
	code   string
	status int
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
// the gRPC code name, the OCI service code, the Kubernetes Status reason or the
// OCM code.
func wireCodeOf(err error) string {
	var (
		api  smithy.APIError
		az   *azcore.ResponseError
		gapi *googleapi.Error
		oci  common.ServiceError
		k8s  kerrors.APIStatus
		ocm  *ocmError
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
	case errors.As(err, &k8s):
		return string(k8s.Status().Reason)
	case errors.As(err, &ocm):
		return ocm.Code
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

	for _, path := range []string{"error.message", "message", "Message", "reason"} {
		if m, ok := resp.jsonField(path).(string); ok {
			return m
		}
	}

	return ""
}

// goldenOf renders the normalised answer through servetest.RenderError. A
// gRPC error with no HTTP response renders its code and message.
func goldenOf(resp *rawResponse, callErr error) (string, error) {
	if resp == nil {
		s, _ := status.FromError(callErr)

		return fmt.Sprintf("grpc-code: %s\nmessage: %s\n", s.Code(), servetest.NormaliseErrorText(s.Message())), nil
	}

	return servetest.RenderError(resp.Status, resp.Header, resp.Body)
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

func s3InjectedUnavailable(ctx context.Context, inst *servetest.Instance, c *capture) error {
	s3c := s3.NewFromConfig(awsCaptured(inst, awsRegion, c), func(o *s3.Options) { o.UsePathStyle = true })

	if err := inst.Admin().Inject(ctx, &servetest.Fault{Native: "s3", Code: "Unavailable", Message: "injected outage"}); err != nil {
		return err
	}

	_, err := s3c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String("fault-bucket"), Key: aws.String("k")})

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

// armDNSStaleEtag replaces a record set with an etag that is no longer its own.
func armDNSStaleEtag(ctx context.Context, inst *servetest.Instance, c *capture) error {
	const rg, zone = "rg-stale-etag", "stale.example.com"

	if err := createAzureGroup(ctx, inst, c, rg); err != nil {
		return err
	}

	factory, err := armdns.NewClientFactory(azureSub, sdkconfig.AzureCredential(),
		sdkconfig.AzureClientOptions(inst.URL[servetest.Azure], c.client()))
	if err != nil {
		return err
	}

	if _, err := factory.NewZonesClient().CreateOrUpdate(ctx, rg, zone, armdns.Zone{Location: to.Ptr("global")}, nil); err != nil {
		return fmt.Errorf("setup: %w", err)
	}

	set := armdns.RecordSet{Properties: &armdns.RecordSetProperties{
		TTL: to.Ptr[int64](60), ARecords: []*armdns.ARecord{{IPv4Address: to.Ptr("10.0.0.1")}},
	}}

	records := factory.NewRecordSetsClient()
	if _, err := records.CreateOrUpdate(ctx, rg, zone, "www", armdns.RecordTypeA, set, nil); err != nil {
		return fmt.Errorf("setup: %w", err)
	}

	_, err = records.CreateOrUpdate(ctx, rg, zone, "www", armdns.RecordTypeA, set,
		&armdns.RecordSetsClientCreateOrUpdateOptions{IfMatch: to.Ptr("stale")})

	return err
}

// The network attachNIC creates: a subnet with an interface in it.
const (
	conflictRG     = "conflict-rg"
	conflictVNet   = "conflict-vnet"
	conflictSubnet = "conflict-subnet"
)

// attachNIC creates conflictSubnet and an interface that uses it.
func attachNIC(ctx context.Context, inst *servetest.Instance, c *capture) error {
	if err := createAzureGroup(ctx, inst, c, conflictRG); err != nil {
		return err
	}

	opts := sdkconfig.AzureClientOptions(inst.URL[servetest.Azure], c.client())

	vnets, err := armnetwork.NewVirtualNetworksClient(azureSub, sdkconfig.AzureCredential(), opts)
	if err != nil {
		return err
	}

	nics, err := armnetwork.NewInterfacesClient(azureSub, sdkconfig.AzureCredential(), opts)
	if err != nil {
		return err
	}

	vnet, err := vnets.BeginCreateOrUpdate(ctx, conflictRG, conflictVNet, armnetwork.VirtualNetwork{
		Location: to.Ptr("eastus"),
		Properties: &armnetwork.VirtualNetworkPropertiesFormat{
			AddressSpace: &armnetwork.AddressSpace{AddressPrefixes: []*string{to.Ptr("10.82.0.0/16")}},
			Subnets: []*armnetwork.Subnet{{
				Name: to.Ptr(conflictSubnet), Properties: &armnetwork.SubnetPropertiesFormat{AddressPrefix: to.Ptr("10.82.1.0/24")},
			}},
		},
	}, nil)
	if err := pollSetup(ctx, vnet, err); err != nil {
		return err
	}

	subnetID := "/subscriptions/" + azureSub + "/resourceGroups/" + conflictRG + "/providers/Microsoft.Network/virtualNetworks/" +
		conflictVNet + "/subnets/" + conflictSubnet

	nic, err := nics.BeginCreateOrUpdate(ctx, conflictRG, "conflict-nic", armnetwork.Interface{
		Location: to.Ptr("eastus"),
		Properties: &armnetwork.InterfacePropertiesFormat{IPConfigurations: []*armnetwork.InterfaceIPConfiguration{{
			Name:       to.Ptr("ipconfig1"),
			Properties: &armnetwork.InterfaceIPConfigurationPropertiesFormat{Subnet: &armnetwork.Subnet{ID: to.Ptr(subnetID)}},
		}}},
	}, nil)

	return pollSetup(ctx, nic, err)
}

// pollSetup waits for an operation a row needs before its failing call.
func pollSetup[T any](ctx context.Context, poller *runtime.Poller[T], err error) error {
	if err == nil {
		_, err = poller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: time.Millisecond})
	}

	if err != nil {
		return fmt.Errorf("setup: %w", err)
	}

	return nil
}

func armSubnetInUse(ctx context.Context, inst *servetest.Instance, c *capture) error {
	if err := attachNIC(ctx, inst, c); err != nil {
		return err
	}

	subnets, err := armnetwork.NewSubnetsClient(azureSub, sdkconfig.AzureCredential(),
		sdkconfig.AzureClientOptions(inst.URL[servetest.Azure], c.client()))
	if err != nil {
		return err
	}

	_, err = subnets.BeginDelete(ctx, conflictRG, conflictVNet, conflictSubnet, nil)

	return err
}

// armTagNameInUse deletes a predefined tag name that still has a value.
func armTagNameInUse(ctx context.Context, inst *servetest.Instance, c *capture) error {
	if err := ensureAzureSubscription(ctx, inst, azureSub); err != nil {
		return err
	}

	tags := azureCaptured(inst, c).NewTagsClient()

	if _, err := tags.CreateOrUpdate(ctx, "conflict-tag", nil); err != nil {
		return fmt.Errorf("setup: %w", err)
	}

	if _, err := tags.CreateOrUpdateValue(ctx, "conflict-tag", "used", nil); err != nil {
		return fmt.Errorf("setup: %w", err)
	}

	_, err := tags.Delete(ctx, "conflict-tag", nil)

	return err
}

// createAzureGroup creates the resource group a row works in.
func createAzureGroup(ctx context.Context, inst *servetest.Instance, c *capture, name string) error {
	if err := ensureAzureSubscription(ctx, inst, azureSub); err != nil {
		return err
	}

	_, err := azureCaptured(inst, c).NewResourceGroupsClient().CreateOrUpdate(ctx, name,
		armresources.ResourceGroup{Location: to.Ptr("eastus")}, nil)
	if err != nil {
		return fmt.Errorf("setup: %w", err)
	}

	return nil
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

func keyVaultInjectedThrottled(ctx context.Context, inst *servetest.Instance, c *capture) error {
	if err := inst.Admin().Inject(ctx, &servetest.Fault{Native: "keyvault", Code: "Throttled", Message: "injected throttle"}); err != nil {
		return err
	}

	return keyVaultSecretNotFound(ctx, inst, c)
}

func blobInjectedThrottled(ctx context.Context, inst *servetest.Instance, c *capture) error {
	err := inst.Admin().Inject(ctx, &servetest.Fault{Native: "blobstorage", Operation: "GetObject", Code: "Throttled", Message: "injected throttle"})
	if err != nil {
		return err
	}

	return blobNotFound(ctx, inst, c)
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

// gcsCaptured is the Cloud Storage client over c. It does not retry.
func gcsCaptured(ctx context.Context, inst *servetest.Instance, c *capture) (*storage.Client, error) {
	client, err := storage.NewClient(ctx, sdkconfig.GCP(inst.URL[servetest.GCP]+"/storage/v1/", c.client(), "")...)
	if err != nil {
		return nil, err
	}

	client.SetRetry(storage.WithPolicy(storage.RetryNever))

	return client, nil
}

func gcsObjectNotFound(ctx context.Context, inst *servetest.Instance, c *capture) error {
	client, err := gcsCaptured(ctx, inst, c)
	if err != nil {
		return err
	}
	defer client.Close()

	if err := client.Bucket("x13a-bucket").Create(ctx, defaultProject, nil); err != nil {
		return fmt.Errorf("setup: %w", err)
	}

	_, err = client.Bucket("x13a-bucket").Object("missing").Attrs(ctx)

	return err
}

func gcsInjectedThrottled(ctx context.Context, inst *servetest.Instance, c *capture) error {
	client, err := gcsCaptured(ctx, inst, c)
	if err != nil {
		return err
	}
	defer client.Close()

	if err := inst.Admin().Inject(ctx, &servetest.Fault{Native: "gcs", Code: "Throttled", Message: "injected throttle"}); err != nil {
		return err
	}

	_, err = client.Bucket("throttled").Attrs(ctx)

	return err
}

// gcsXMLNoSuchBucket reads an object of a missing bucket through the XML API.
func gcsXMLNoSuchBucket(ctx context.Context, inst *servetest.Instance, c *capture) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, inst.URL[servetest.GCP]+"/missing-bucket/obj", http.NoBody)
	if err != nil {
		return err
	}

	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/xml") {
		return fmt.Errorf("%w: the XML API answers %s", errUnexpected, ct)
	}

	var body struct{ Code, Message string }
	if err := xml.NewDecoder(resp.Body).Decode(&body); err != nil {
		return err
	}

	return &smithy.GenericAPIError{Code: body.Code, Message: body.Message}
}

func computeInstanceNotFound(ctx context.Context, inst *servetest.Instance, c *capture) error {
	svc, err := compute.NewService(ctx, sdkconfig.GCP(inst.URL[servetest.GCP]+"/compute/v1/", c.client(), "")...)
	if err != nil {
		return err
	}

	_, err = svc.Instances.Get(defaultProject, "us-central1-a", "missing").Context(ctx).Do()

	return err
}

// conflictDisk is the disk attachDisk leaves attached to an instance.
const (
	conflictDisk = "conflict-disk"
	conflictZone = "us-central1-a"
)

// attachDisk creates conflictDisk and an instance that uses it.
func attachDisk(ctx context.Context, inst *servetest.Instance, hc *http.Client) error {
	svc, err := compute.NewService(ctx, sdkconfig.GCP(inst.URL[servetest.GCP]+"/compute/v1/", hc, "")...)
	if err != nil {
		return err
	}

	disk := &compute.Disk{Name: conflictDisk, SizeGb: 10}
	if _, err := svc.Disks.Insert(defaultProject, conflictZone, disk).Context(ctx).Do(); err != nil {
		return fmt.Errorf("setup: %w", err)
	}

	vm := &compute.Instance{
		Name: "conflict-vm", MachineType: "zones/" + conflictZone + "/machineTypes/e2-micro",
		Disks: []*compute.AttachedDisk{
			{Source: "projects/" + defaultProject + "/zones/" + conflictZone + "/disks/" + conflictDisk, Boot: true},
		},
		NetworkInterfaces: []*compute.NetworkInterface{{Network: "global/networks/default"}},
	}
	if _, err := svc.Instances.Insert(defaultProject, conflictZone, vm).Context(ctx).Do(); err != nil {
		return fmt.Errorf("setup: %w", err)
	}

	return nil
}

func computeDiskInUse(ctx context.Context, inst *servetest.Instance, c *capture) error {
	if err := attachDisk(ctx, inst, c.client()); err != nil {
		return err
	}

	svc, err := compute.NewService(ctx, sdkconfig.GCP(inst.URL[servetest.GCP]+"/compute/v1/", c.client(), "")...)
	if err != nil {
		return err
	}

	_, err = svc.Disks.Delete(defaultProject, conflictZone, conflictDisk).Context(ctx).Do()

	return err
}

func bigQueryStaleEtag(ctx context.Context, inst *servetest.Instance, c *capture) error {
	svc, err := bigquery.NewService(ctx, sdkconfig.GCP(inst.URL[servetest.GCP]+"/bigquery/v2/", c.client(), "")...)
	if err != nil {
		return err
	}

	ds := &bigquery.Dataset{DatasetReference: &bigquery.DatasetReference{DatasetId: "stale_etag"}}
	if _, err := svc.Datasets.Insert(defaultProject, ds).Context(ctx).Do(); err != nil {
		return fmt.Errorf("setup: %w", err)
	}

	_, err = svc.Datasets.Patch(defaultProject, "stale_etag", &bigquery.Dataset{Etag: "stale", Description: "d"}).Context(ctx).Do()

	return err
}

func bigtableInjectedUnauthenticated(ctx context.Context, inst *servetest.Instance, _ *capture) error {
	ac, err := bigtable.NewAdminClient(ctx, defaultProject, "inst", sdkconfig.GCPGRPC(inst.URL[servetest.GCPGRPC], "")...)
	if err != nil {
		return err
	}
	defer ac.Close()

	fault := servetest.Fault{Native: "bigtable", Code: "Unauthenticated", Message: "injected credentials error"}
	if err := inst.Admin().Inject(ctx, &fault); err != nil {
		return err
	}

	_, err = ac.TableInfo(ctx, "t")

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

// armInjectedUnavailable gets an existing virtual network while the VNet
// service is down.
func armInjectedUnavailable(ctx context.Context, inst *servetest.Instance, c *capture) error {
	const rg, name = "rg-injected", "vnet-injected"

	if err := ensureAzureSubscription(ctx, inst, azureSub); err != nil {
		return err
	}

	if _, err := azureCaptured(inst, c).NewResourceGroupsClient().CreateOrUpdate(ctx, rg,
		armresources.ResourceGroup{Location: to.Ptr("eastus")}, nil); err != nil {
		return fmt.Errorf("setup: %w", err)
	}

	vnets, err := armnetwork.NewVirtualNetworksClient(azureSub, sdkconfig.AzureCredential(),
		sdkconfig.AzureClientOptions(inst.URL[servetest.Azure], c.client()))
	if err != nil {
		return err
	}

	poller, err := vnets.BeginCreateOrUpdate(ctx, rg, name, armnetwork.VirtualNetwork{
		Location: to.Ptr("eastus"),
		Properties: &armnetwork.VirtualNetworkPropertiesFormat{
			AddressSpace: &armnetwork.AddressSpace{AddressPrefixes: []*string{to.Ptr("10.0.0.0/16")}},
		},
	}, nil)
	if err != nil {
		return fmt.Errorf("setup: %w", err)
	}

	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		return fmt.Errorf("setup: %w", err)
	}

	if err := inst.Admin().Inject(ctx, &servetest.Fault{Native: "vnet", Code: "Unavailable", Message: "injected outage"}); err != nil {
		return err
	}

	_, err = vnets.Get(ctx, rg, name, nil)

	return err
}

func dnsInjectedThrottled(ctx context.Context, inst *servetest.Instance, c *capture) error {
	svc, err := dns.NewService(ctx, sdkconfig.GCP(inst.URL[servetest.GCP], c.client(), "")...)
	if err != nil {
		return err
	}

	if err := inst.Admin().Inject(ctx, &servetest.Fault{Native: "clouddns", Code: "Throttled", Message: "injected throttle"}); err != nil {
		return err
	}

	_, err = svc.ManagedZones.List(defaultProject).Context(ctx).Do()

	return err
}

func ociInjectedUnauthenticated(ctx context.Context, inst *servetest.Instance, c *capture) error {
	_, vn, err := ociClients(inst)
	if err != nil {
		return err
	}

	vn.HTTPClient = c

	f := &servetest.Fault{Native: "vcn", Code: "Unauthenticated", Message: "injected credential failure"}
	if err := inst.Admin().Inject(ctx, f); err != nil {
		return err
	}

	_, err = vn.GetVcn(ctx, core.GetVcnRequest{VcnId: common.String("ocid1.vcn.oc1.iad.aaaaaaaainjected")})

	return err
}

func s3PutObject(ctx context.Context, inst *servetest.Instance, c *capture) (func() error, error) {
	s3c := s3.NewFromConfig(awsCaptured(inst, awsRegion, c), func(o *s3.Options) { o.UsePathStyle = true })
	bucket := aws.String("fault-bucket")

	_, err := s3c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: bucket})

	return func() error {
		_, err := s3c.PutObject(ctx, &s3.PutObjectInput{Bucket: bucket, Key: aws.String("k"), Body: strings.NewReader("body")})

		return err
	}, err
}

func dynamoDBPutItem(ctx context.Context, inst *servetest.Instance, c *capture) (func() error, error) {
	ddb := dynamodb.NewFromConfig(awsCaptured(inst, awsRegion, c))
	table := aws.String("fault-table")

	_, err := ddb.CreateTable(ctx, &dynamodb.CreateTableInput{
		TableName: table, BillingMode: ddbtypes.BillingModePayPerRequest,
		AttributeDefinitions: []ddbtypes.AttributeDefinition{{AttributeName: aws.String("pk"), AttributeType: ddbtypes.ScalarAttributeTypeS}},
		KeySchema:            []ddbtypes.KeySchemaElement{{AttributeName: aws.String("pk"), KeyType: ddbtypes.KeyTypeHash}},
	})

	return func() error {
		_, err := ddb.PutItem(ctx, &dynamodb.PutItemInput{
			TableName: table, Item: map[string]ddbtypes.AttributeValue{"pk": &ddbtypes.AttributeValueMemberS{Value: "a"}},
		})

		return err
	}, err
}

func ec2VPCNotFound(ctx context.Context, inst *servetest.Instance, c *capture) error {
	_, err := ec2.NewFromConfig(awsCaptured(inst, awsRegion, c)).DescribeVpcs(ctx, &ec2.DescribeVpcsInput{VpcIds: []string{"vpc-nope"}})

	return err
}

func iamUserNotFound(ctx context.Context, inst *servetest.Instance, c *capture) error {
	_, err := iam.NewFromConfig(awsCaptured(inst, awsRegion, c)).GetUser(ctx, &iam.GetUserInput{UserName: aws.String("nope")})

	return err
}

func snsInjectedThrottled(ctx context.Context, inst *servetest.Instance, c *capture) error {
	call, err := snsPublish(ctx, inst, c)
	if err != nil {
		return fmt.Errorf("setup: %w", err)
	}

	if err := inst.Admin().Inject(ctx, &servetest.Fault{Native: "sns", Code: "Throttled", Message: "injected throttle"}); err != nil {
		return err
	}

	return call()
}

func sqsInjectedThrottled(ctx context.Context, inst *servetest.Instance, c *capture) error {
	client := sqs.NewFromConfig(awsCaptured(inst, awsRegion, c))

	queue, err := client.CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: aws.String("throttled")})
	if err != nil {
		return fmt.Errorf("setup: %w", err)
	}

	if err := inst.Admin().Inject(ctx, &servetest.Fault{Native: "sqs", Code: "Throttled", Message: "injected throttle"}); err != nil {
		return err
	}

	_, err = client.SendMessage(ctx, &sqs.SendMessageInput{QueueUrl: queue.QueueUrl, MessageBody: aws.String("m")})

	return err
}

func dynamoDBInjectedUnavailable(ctx context.Context, inst *servetest.Instance, c *capture) error {
	err := inst.Admin().Inject(ctx, &servetest.Fault{Native: "dynamodb", Code: "Unavailable", Message: "injected outage"})
	if err != nil {
		return err
	}

	_, err = dynamodb.NewFromConfig(awsCaptured(inst, awsRegion, c)).GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String("t"), Key: map[string]ddbtypes.AttributeValue{"pk": &ddbtypes.AttributeValueMemberS{Value: "a"}},
	})

	return err
}

func snsPublish(ctx context.Context, inst *servetest.Instance, c *capture) (func() error, error) {
	client := sns.NewFromConfig(awsCaptured(inst, awsRegion, c))

	topic, err := client.CreateTopic(ctx, &sns.CreateTopicInput{Name: aws.String("fault-topic")})
	if err != nil {
		return nil, err
	}

	return func() error {
		_, err := client.Publish(ctx, &sns.PublishInput{TopicArn: topic.TopicArn, Message: aws.String("hello")})

		return err
	}, nil
}

func lambdaNotFound(ctx context.Context, inst *servetest.Instance, c *capture) error {
	_, err := lambda.NewFromConfig(awsCaptured(inst, awsRegion, c)).GetFunction(ctx, &lambda.GetFunctionInput{FunctionName: aws.String("x07-missing")})

	return err
}

func lambdaConflict(ctx context.Context, inst *servetest.Instance, c *capture) error {
	client := lambda.NewFromConfig(awsCaptured(inst, awsRegion, c))

	if err := lambdaCreate(ctx, client, "x08"); err != nil {
		return fmt.Errorf("setup: %w", err)
	}

	return lambdaCreate(ctx, client, "x08")
}

func lambdaCreate(ctx context.Context, client *lambda.Client, name string) error {
	_, err := client.CreateFunction(ctx, &lambda.CreateFunctionInput{
		FunctionName: aws.String(name), Runtime: lambdatypes.RuntimePython312, Handler: aws.String("index.handler"),
		Role: aws.String("arn:aws:iam::000000000000:role/" + name), Code: &lambdatypes.FunctionCode{ZipFile: []byte("code")},
	})

	return err
}

func lambdaInjectedThrottled(ctx context.Context, inst *servetest.Instance, c *capture) error {
	client := lambda.NewFromConfig(awsCaptured(inst, awsRegion, c))

	if err := lambdaCreate(ctx, client, "throttled"); err != nil {
		return fmt.Errorf("setup: %w", err)
	}

	if err := inst.Admin().Inject(ctx, &servetest.Fault{Native: "lambda", Operation: "Invoke", Code: "Throttled", Message: "injected throttle"}); err != nil {
		return err
	}

	_, err := client.Invoke(ctx, &lambda.InvokeInput{FunctionName: aws.String("throttled")})

	return err
}

// ecrManifestUnknown reads a missing manifest the way docker does: over the
// registry host, with the Basic credential GetAuthorizationToken issues.
func ecrManifestUnknown(ctx context.Context, inst *servetest.Instance, c *capture) error {
	client := ecr.NewFromConfig(awsCaptured(inst, awsRegion, c))

	if _, err := client.CreateRepository(ctx, &ecr.CreateRepositoryInput{RepositoryName: aws.String("app")}); err != nil {
		return fmt.Errorf("setup: %w", err)
	}

	token, err := client.GetAuthorizationToken(ctx, &ecr.GetAuthorizationTokenInput{})
	if err != nil {
		return fmt.Errorf("setup: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, inst.URL[servetest.AWS]+"/v2/app/manifests/nope", http.NoBody)
	if err != nil {
		return err
	}

	req.Host = "000000000000.dkr.ecr." + awsRegion + ".amazonaws.com"
	req.Header.Set("Authorization", "Basic "+aws.ToString(token.AuthorizationData[0].AuthorizationToken))

	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	var body struct {
		Errors []struct{ Code, Message string } `json:"errors"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return err
	}

	if len(body.Errors) != 1 {
		return fmt.Errorf("%w: %d registry errors, want 1", errUnexpected, len(body.Errors))
	}

	return &smithy.GenericAPIError{Code: body.Errors[0].Code, Message: body.Errors[0].Message}
}

func lambdaListFunctions(ctx context.Context, inst *servetest.Instance, c *capture) (func() error, error) {
	client := lambda.NewFromConfig(awsCaptured(inst, awsRegion, c))

	return func() error {
		_, err := client.ListFunctions(ctx, &lambda.ListFunctionsInput{})

		return err
	}, nil
}

func cloudWatchPutMetricData(ctx context.Context, inst *servetest.Instance, c *capture) (func() error, error) {
	client := cloudwatch.NewFromConfig(awsCaptured(inst, awsRegion, c))

	return func() error {
		_, err := client.PutMetricData(ctx, &cloudwatch.PutMetricDataInput{
			Namespace:  aws.String("Fault"),
			MetricData: []cwtypes.MetricDatum{{MetricName: aws.String("m"), Value: aws.Float64(1)}},
		})

		return err
	}, nil
}

func cloudWatchInjectedThrottled(ctx context.Context, inst *servetest.Instance, c *capture) error {
	call, err := cloudWatchPutMetricData(ctx, inst, c)
	if err != nil {
		return fmt.Errorf("setup: %w", err)
	}

	if err := inst.Admin().Inject(ctx, &servetest.Fault{Native: "cloudwatch", Code: "Throttled", Message: "injected throttle"}); err != nil {
		return err
	}

	return call()
}

func armListVNets(ctx context.Context, inst *servetest.Instance, c *capture) (func() error, error) {
	if err := ensureAzureSubscription(ctx, inst, azureSub); err != nil {
		return nil, err
	}

	vnets, err := armnetwork.NewVirtualNetworksClient(azureSub, sdkconfig.AzureCredential(),
		sdkconfig.AzureClientOptions(inst.URL[servetest.Azure], c.client()))

	return func() error {
		_, err := vnets.NewListAllPager(nil).NextPage(ctx)

		return err
	}, err
}

func gcpListInstances(ctx context.Context, inst *servetest.Instance, c *capture) (func() error, error) {
	svc, err := compute.NewService(ctx, sdkconfig.GCP(inst.URL[servetest.GCP]+"/compute/v1/", c.client(), "")...)

	return func() error {
		_, err := svc.Instances.List(defaultProject, "us-central1-a").Context(ctx).Do()

		return err
	}, err
}

func gcpListSecrets(ctx context.Context, inst *servetest.Instance, c *capture) (func() error, error) {
	svc, err := secretmanager.NewService(ctx, sdkconfig.GCP(inst.URL[servetest.GCP], c.client(), "")...)

	return func() error {
		_, err := svc.Projects.Secrets.List("projects/" + defaultProject).Context(ctx).Do()

		return err
	}, err
}

func ociListBuckets(ctx context.Context, inst *servetest.Instance, c *capture) (func() error, error) {
	client, err := ociObjectStorage(inst)
	if err != nil {
		return nil, err
	}

	client.HTTPClient = c

	ns, err := client.GetNamespace(ctx, objectstorage.GetNamespaceRequest{RequestMetadata: ociNoRetry()})

	return func() error {
		_, err := client.ListBuckets(ctx, objectstorage.ListBucketsRequest{
			NamespaceName: ns.Value, CompartmentId: common.String(config.DefaultTenancyOCID), RequestMetadata: ociNoRetry(),
		})

		return err
	}, err
}

func k8sGetConfigMap(ctx context.Context, inst *servetest.Instance, c *capture) (func() error, error) {
	cs, err := k8sCaptured(ctx, inst, "fault-eks", c)
	if err != nil {
		return nil, err
	}

	configMaps := cs.CoreV1().ConfigMaps("default")
	_, err = configMaps.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "fault-config"}}, metav1.CreateOptions{})

	return func() error {
		_, err := configMaps.Get(ctx, "fault-config", metav1.GetOptions{})

		return err
	}, err
}

func k8sConfigMapNotFound(ctx context.Context, inst *servetest.Instance, c *capture) error {
	cs, err := k8sCaptured(ctx, inst, "x14-eks", c)
	if err != nil {
		return fmt.Errorf("setup: %w", err)
	}

	_, err = cs.CoreV1().ConfigMaps("default").Get(ctx, "x", metav1.GetOptions{})

	return err
}

// k8sCaptured is client-go for a new EKS cluster, with c on the wire.
func k8sCaptured(ctx context.Context, inst *servetest.Instance, cluster string, c *capture) (*kubernetes.Clientset, error) {
	cfg, err := eksCluster(ctx, inst, cluster)
	if err != nil {
		return nil, err
	}

	cfg.Wrap(func(rt http.RoundTripper) http.RoundTripper {
		c.base = rt

		return c
	})

	return kubernetes.NewForConfig(cfg)
}

// ocmError is the error body of the OCM API. ocm-sdk-go is not in go.mod, so
// the OCM row speaks plain HTTP.
type ocmError struct {
	Code   string `json:"code"`
	Reason string `json:"reason"`
}

func (e *ocmError) Error() string { return e.Code + ": " + e.Reason }

func ocmClusterNotFound(ctx context.Context, inst *servetest.Instance, c *capture) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, inst.URL[servetest.AWS]+ocmClustersPath+"/nope", http.NoBody)
	if err != nil {
		return err
	}

	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	answer := new(ocmError)
	if err := json.NewDecoder(resp.Body).Decode(answer); err != nil {
		return err
	}

	return answer
}
