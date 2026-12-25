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
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"cloud.google.com/go/storage"
	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/aws-sdk-go-v2/service/sns"
	"google.golang.org/api/iterator"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestServeRouter holds the routing rows: a request reaches the service its
// cloud sends it to, and a request no service claims gets the answer the
// cloud gives for it.
func TestServeRouter(t *testing.T) {
	runServeRows(t, []serveRow{
		{Name: "aws/router/unknown-query-action", Run: awsUnknownQueryAction},
		{Name: "aws/router/unknown-json-target", Run: awsUnknownJSONTarget},
		{Name: "gcp/router/storage-namespace", Run: gcpStorageNamespace},
		{Name: "azure/router/storage-namespace", Run: azureStorageNamespace},
		{Name: "azure/router/unknown-provider", Run: azureUnknownProvider},
		{Name: "k8s/router/unknown-group", Opts: []servetest.Option{servetest.WithProviders(servetest.AWS, servetest.K8s)}, Run: k8sUnknownGroup},
		{Name: "azure/router/blob-path-style", Run: azureBlobPathStyle},
		{Name: "gcp/router/gcs-json-and-xml", Run: gcpGCSJSONAndXML},
		{Name: "gcp/router/firestore-documents", Run: gcpFirestoreDocuments},
		{Name: "aws/router/ocm-unknown", Run: awsOCMUnknown},
		{Name: "k8s/router/unknown-cluster", Opts: []servetest.Option{servetest.WithProviders(servetest.AWS, servetest.K8s)}, Run: k8sUnknownCluster},
		{
			Name: "aws/router/sns-subscribe-confirm",
			Opts: []servetest.Option{servetest.WithProviders(servetest.AWS, servetest.GCP)},
			Run:  awsSNSSubscribeConfirm,
		},
		{Name: "k8s/router/openapi-v2", Opts: []servetest.Option{servetest.WithProviders(servetest.AWS, servetest.K8s)}, Run: k8sOpenAPIV2},
		{Name: "k8s/router/openapi-v3", Opts: []servetest.Option{servetest.WithProviders(servetest.AWS, servetest.K8s)}, Run: k8sOpenAPIV3},
		{
			Name: "k8s/router/openapi-v3-group",
			Opts: []servetest.Option{servetest.WithProviders(servetest.AWS, servetest.K8s)},
			Run:  k8sOpenAPIV3Group,
		},
		{Name: "aws/s3/unknown-subresource", Gap: &servetest.Gap{Issues: []string{"J1"}, Symptom: `bucket gone`}, Run: awsS3UnknownSubresource},
		{
			Name: "aws/s3/unknown-subresource-delete", Gap: &servetest.Gap{Issues: []string{"J1"}, Symptom: `bucket gone`},
			Run: awsS3UnknownSubresourceDelete,
		},
		{
			Name: "aws/s3/unknown-subresource-create", Gap: &servetest.Gap{Issues: []string{"J1"}, Symptom: `bucket created`},
			Run: awsS3UnknownSubresourceCreate,
		},
		{
			Name: "aws/s3/unknown-subresource-get", Gap: &servetest.Gap{Issues: []string{"J1"}, Symptom: `ListBucketResult`},
			Run: awsS3UnknownSubresourceGet,
		},
		{Name: "aws/s3/list-parameters", Run: awsS3ListParameters},
	})
}

// sigV4Header is an Authorization header with a SigV4 credential scope for
// service, as a signed request carries it. Auth is off, so the signature is
// not checked; the scope is what a real request tells the router.
func sigV4Header(service string) string {
	return "AWS4-HMAC-SHA256 Credential=test/20260101/us-east-1/" + service +
		"/aws4_request, SignedHeaders=host;x-amz-date, Signature=0000"
}

// awsUnknownQueryAction is R01: a query action EC2 does not have answers 400
// InvalidAction.
func awsUnknownQueryAction(t *testing.T, inst *servetest.Instance) error {
	resp, err := rawCall(t.Context(), inst, http.MethodPost, inst.URL[servetest.AWS]+"/",
		"Action=FrobnicateThings&Version=2016-11-15", map[string]string{
			"Content-Type": "application/x-www-form-urlencoded", "Authorization": sigV4Header("ec2"),
		})
	if err != nil {
		return err
	}

	if err := resp.want("unknown query action", http.StatusBadRequest); err != nil {
		return err
	}

	return bodyContains(resp, "<Code>InvalidAction</Code>")
}

// awsUnknownJSONTarget is R03: an X-Amz-Target operation DynamoDB does not
// have answers 400 UnknownOperationException.
func awsUnknownJSONTarget(t *testing.T, inst *servetest.Instance) error {
	resp, err := rawCall(t.Context(), inst, http.MethodPost, inst.URL[servetest.AWS]+"/", "{}", map[string]string{
		"Content-Type": "application/x-amz-json-1.0", "X-Amz-Target": "DynamoDB_20120810.FrobnicateThings",
		"Authorization": sigV4Header("dynamodb"),
	})
	if err != nil {
		return err
	}

	if err := resp.want("unknown JSON target", http.StatusBadRequest); err != nil {
		return err
	}

	if typ, _ := resp.jsonField("__type").(string); !strings.HasSuffix(typ, "UnknownOperationException") {
		return fmt.Errorf("%w: __type %q, want UnknownOperationException", errUnexpected, typ)
	}

	return nil
}

// gcpStorageNamespace is R05: an unknown first path segment on the GCP
// listener is a GCS XML API object path, as on storage.googleapis.com, so
// GET /frob/v1/x is a 404 for the missing bucket frob.
func gcpStorageNamespace(t *testing.T, inst *servetest.Instance) error {
	resp, err := rawCall(t.Context(), inst, http.MethodGet, inst.URL[servetest.GCP]+"/frob/v1/x", "", nil)
	if err != nil {
		return err
	}

	if err := resp.want("GET /frob/v1/x", http.StatusNotFound); err != nil {
		return err
	}

	return bodyContains(resp, "frob")
}

// azureStorageNamespace is R06: an unknown first path segment on the Azure
// listener is a blob container, so GET /frob/x is 404 ContainerNotFound XML.
func azureStorageNamespace(t *testing.T, inst *servetest.Instance) error {
	resp, err := rawCall(t.Context(), inst, http.MethodGet, inst.URL[servetest.Azure]+"/frob/x", "", nil)
	if err != nil {
		return err
	}

	if err := resp.want("GET /frob/x", http.StatusNotFound); err != nil {
		return err
	}

	if got := resp.Header.Get("x-ms-error-code"); got != "ContainerNotFound" {
		return fmt.Errorf("%w: x-ms-error-code %q, want ContainerNotFound", errUnexpected, got)
	}

	return bodyContains(resp, "<Code>ContainerNotFound</Code>")
}

// azureUnknownProvider is R07: an ARM request for a resource provider serve
// does not implement answers 501 NotImplemented in the ARM error envelope.
func azureUnknownProvider(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	if err := ensureAzureSubscription(ctx, inst, azureSub); err != nil {
		return err
	}

	rg := "/subscriptions/" + azureSub + "/resourceGroups/rg-r07"

	resp, err := rawCall(ctx, inst, http.MethodPut, armURL(inst, rg, "2021-04-01"), `{"location":"eastus"}`, armHeaders())
	if err != nil {
		return err
	}

	if err := resp.want("create resource group", http.StatusOK, http.StatusCreated); err != nil {
		return err
	}

	resp, err = rawCall(ctx, inst, http.MethodPut, armURL(inst, rg+"/providers/Microsoft.Frob/things/x", "2023-01-01"),
		`{"location":"eastus"}`, armHeaders())
	if err != nil {
		return err
	}

	if err := resp.want("PUT Microsoft.Frob/things", http.StatusNotImplemented); err != nil {
		return err
	}

	if code := resp.jsonField("error.code"); code != "NotImplemented" {
		return fmt.Errorf("%w: error.code %v, want NotImplemented", errUnexpected, code)
	}

	return nil
}

// k8sUnknownGroup is R09: a request for an API group the cluster does not
// serve answers a 404 Status.
func k8sUnknownGroup(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	cluster, err := seededEKSCluster(ctx, inst, "r09")
	if err != nil {
		return err
	}

	hc, err := k8sHTTPClient(cluster.endpoint, cluster.ca, "")
	if err != nil {
		return err
	}

	resp, err := k8sCall(ctx, hc, http.MethodGet, cluster.endpoint+"/apis/frob.example.com/v1/namespaces/default/things", "")
	if err != nil {
		return err
	}

	return wantK8sStatus(resp, http.StatusNotFound)
}

// k8sUnknownCluster is R14: a request under /k8s/ for a cluster that does not
// exist answers a 404 Status.
func k8sUnknownCluster(t *testing.T, inst *servetest.Instance) error {
	resp, err := k8sCall(t.Context(), k8sClient(t, inst), http.MethodGet, inst.URL[servetest.K8s]+"/k8s/no-such-cluster/api/v1/namespaces", "")
	if err != nil {
		return err
	}

	return wantK8sStatus(resp, http.StatusNotFound)
}

// wantK8sStatus checks a Kubernetes Status answer with code.
func wantK8sStatus(resp *rawResponse, code int) error {
	if err := resp.want("kubernetes request", code); err != nil {
		return err
	}

	if kind := resp.jsonField("kind"); kind != "Status" {
		return fmt.Errorf("%w: kind %v, want Status: %s", errUnexpected, kind, resp.Body)
	}

	if got, _ := resp.jsonField("code").(float64); int(got) != code {
		return fmt.Errorf("%w: Status code %v, want %d", errUnexpected, got, code)
	}

	return nil
}

// azureBlobPathStyle is R10: azblob in path style (the account in the path
// of the listener URL) creates, lists, reads and deletes a blob.
func azureBlobPathStyle(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	c, err := azBlobClient(inst)
	if err != nil {
		return fmt.Errorf("azblob client: %w", err)
	}

	if _, err := c.CreateContainer(ctx, "r10", nil); err != nil {
		return fmt.Errorf("CreateContainer: %w", err)
	}

	if _, err := c.UploadBuffer(ctx, "r10", "dir/blob.txt", []byte("r10 body"), nil); err != nil {
		return fmt.Errorf("UploadBuffer: %w", err)
	}

	var names []string

	for pager := c.NewListBlobsFlatPager("r10", nil); pager.More(); {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return fmt.Errorf("ListBlobs: %w", err)
		}

		for _, b := range page.Segment.BlobItems {
			names = append(names, *b.Name)
		}
	}

	if !slices.Equal(names, []string{"dir/blob.txt"}) {
		return fmt.Errorf("%w: ListBlobs = %v", errUnexpected, names)
	}

	dl, err := c.DownloadStream(ctx, "r10", "dir/blob.txt", nil)
	if err != nil {
		return fmt.Errorf("DownloadStream: %w", err)
	}

	got, err := io.ReadAll(dl.Body)
	_ = dl.Body.Close()

	if err != nil || string(got) != "r10 body" {
		return fmt.Errorf("%w: download = %q, %v", errUnexpected, got, err)
	}

	if _, err := c.DeleteBlob(ctx, "r10", "dir/blob.txt", nil); err != nil {
		return fmt.Errorf("DeleteBlob: %w", err)
	}

	if _, err := c.DeleteContainer(ctx, "r10", nil); err != nil {
		return fmt.Errorf("DeleteContainer: %w", err)
	}

	_, err = c.DownloadStream(ctx, "r10", "dir/blob.txt", nil)

	return wantAPIError("download from the deleted container", err, http.StatusNotFound, "")
}

// gcpGCSJSONAndXML is R11: the storage client writes through the JSON API
// and reads back through both the XML API (its default) and the JSON API.
func gcpGCSJSONAndXML(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	c := gcpStorage(t, inst)
	bkt := c.Bucket("r11-bucket")

	if err := bkt.Create(ctx, defaultProject, nil); err != nil {
		return fmt.Errorf("create bucket: %w", err)
	}

	w := bkt.Object("dir/obj.txt").NewWriter(ctx)
	if _, err := io.Copy(w, bytes.NewReader([]byte("r11 body"))); err != nil {
		return fmt.Errorf("write: %w", err)
	}

	if err := w.Close(); err != nil {
		return fmt.Errorf("close writer: %w", err)
	}

	for _, jsonReads := range []bool{false, true} {
		got, err := readObject(ctx, inst, jsonReads, "r11-bucket", "dir/obj.txt")
		if err != nil || got != "r11 body" {
			return fmt.Errorf("%w: read (JSON reads %v) = %q, %v", errUnexpected, jsonReads, got, err)
		}
	}

	it := bkt.Objects(ctx, nil)

	var names []string

	for {
		a, err := it.Next()
		if errors.Is(err, iterator.Done) {
			break
		}

		if err != nil {
			return fmt.Errorf("list objects: %w", err)
		}

		names = append(names, a.Name)
	}

	if !slices.Equal(names, []string{"dir/obj.txt"}) {
		return fmt.Errorf("%w: list objects = %v", errUnexpected, names)
	}

	if err := bkt.Object("dir/obj.txt").Delete(ctx); err != nil {
		return fmt.Errorf("delete object: %w", err)
	}

	if _, err := bkt.Object("dir/obj.txt").Attrs(ctx); !errors.Is(err, storage.ErrObjectNotExist) {
		return fmt.Errorf("%w: attrs after delete: %v, want ErrObjectNotExist", errUnexpected, err)
	}

	return bkt.Delete(ctx)
}

// readObject reads an object through the XML API, the storage client's
// default, or with jsonReads through the JSON API.
func readObject(ctx context.Context, inst *servetest.Instance, jsonReads bool, bucket, name string) (string, error) {
	opts := sdkconfig.GCP(inst.URL[servetest.GCP]+"/storage/v1/", nil, "")
	if jsonReads {
		opts = append(opts, storage.WithJSONReads())
	}

	c, err := storage.NewClient(ctx, opts...)
	if err != nil {
		return "", err
	}
	defer c.Close()

	r, err := c.Bucket(bucket).Object(name).NewReader(ctx)
	if err != nil {
		return "", err
	}
	defer r.Close()

	b, err := io.ReadAll(r)

	return string(b), err
}

// gcpFirestoreDocuments is R12: the Firestore client (REST transport) sets,
// reads, queries and deletes documents.
func gcpFirestoreDocuments(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	c, err := firestore.NewRESTClient(ctx, defaultProject, gcpOpts(inst, "")...)
	if err != nil {
		return err
	}
	defer c.Close()

	col := c.Collection("r12")

	for id, n := range map[string]int64{"a": 1, "b": 2} {
		if _, err := col.Doc(id).Set(ctx, map[string]any{"n": n}); err != nil {
			return fmt.Errorf("set %s: %w", id, err)
		}
	}

	snap, err := col.Doc("a").Get(ctx)
	if err != nil {
		return fmt.Errorf("get a: %w", err)
	}

	if n, _ := snap.DataAt("n"); n != int64(1) {
		return fmt.Errorf("%w: a.n = %v, want 1", errUnexpected, n)
	}

	docs, err := col.Where("n", ">", 1).Documents(ctx).GetAll()
	if err != nil {
		return fmt.Errorf("query: %w", err)
	}

	if len(docs) != 1 || docs[0].Ref.ID != "b" {
		return fmt.Errorf("%w: query n > 1 returned %d documents", errUnexpected, len(docs))
	}

	if _, err := col.Doc("a").Delete(ctx); err != nil {
		return fmt.Errorf("delete a: %w", err)
	}

	if _, err := col.Doc("a").Get(ctx); status.Code(err) != codes.NotFound {
		return fmt.Errorf("%w: get after delete: %v, want NotFound", errUnexpected, err)
	}

	return nil
}

// awsOCMUnknown is R13: an OCM path serve does not implement answers the OCM
// JSON error with 404.
func awsOCMUnknown(t *testing.T, inst *servetest.Instance) error {
	resp, err := rawCall(t.Context(), inst, http.MethodGet, inst.URL[servetest.AWS]+"/api/clusters_mgmt/v1/frob", "", nil)
	if err != nil {
		return err
	}

	if err := resp.want("GET /api/clusters_mgmt/v1/frob", http.StatusNotFound); err != nil {
		return err
	}

	if kind := resp.jsonField("kind"); kind != "Error" {
		return fmt.Errorf("%w: kind %v, want Error", errUnexpected, kind)
	}

	if code, _ := resp.jsonField("code").(string); code != "CLUSTERS-MGMT-404" {
		return fmt.Errorf("%w: code %q, want CLUSTERS-MGMT-404", errUnexpected, code)
	}

	return nil
}

// snsSink is the GCS bucket the sns-subscribe-confirm row's subscriber writes
// to.
const snsSink = "ws3-sns-sink"

// awsSNSSubscribeConfirm is a WS3 row: an http subscriber confirms through the
// SubscribeURL SNS sends it, an unsigned GET with no Version. The subscriber
// is a GCS object the confirmation POST uploads through the media upload
// endpoint of the same serve process: serve reaches it from the binary and
// from the container alike, where a listener in the test process is not
// reachable from the container.
func awsSNSSubscribeConfirm(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	resp, err := rawCall(ctx, inst, http.MethodPost, inst.URL[servetest.GCP]+"/storage/v1/b?project="+defaultProject,
		`{"name":"`+snsSink+`"}`, map[string]string{"Content-Type": "application/json"})
	if err != nil {
		return err
	}

	if err := resp.want("create the sink bucket", http.StatusOK); err != nil {
		return err
	}

	c := sns.NewFromConfig(awsConfig(inst, "us-east-1", fakeAWSKey))

	topic, err := c.CreateTopic(ctx, &sns.CreateTopicInput{Name: aws.String("ws3-confirm")})
	if err != nil {
		return fmt.Errorf("CreateTopic: %w", err)
	}

	endpoint := inst.URL[servetest.GCP] + "/upload/storage/v1/b/" + snsSink + "/o?uploadType=media&name=confirm"
	if _, err := c.Subscribe(ctx, &sns.SubscribeInput{
		TopicArn: topic.TopicArn, Protocol: aws.String("http"), Endpoint: aws.String(endpoint),
	}); err != nil {
		return fmt.Errorf("Subscribe: %w", err)
	}

	var msg struct{ Type, SubscribeURL string }

	body, err := awaitSinkObject(ctx, inst, "confirm")
	if err != nil {
		return err
	}

	if err := json.Unmarshal(body, &msg); err != nil || msg.Type != "SubscriptionConfirmation" {
		return fmt.Errorf("%w: subscriber got %s (%v)", errUnexpected, body, err)
	}

	if u, err := url.Parse(msg.SubscribeURL); err != nil || u.Query().Has("Version") {
		return fmt.Errorf("%w: SubscribeURL %q, want one with no Version (%v)", errUnexpected, msg.SubscribeURL, err)
	}

	resp, err = rawCall(ctx, inst, http.MethodGet, msg.SubscribeURL, "", nil)
	if err != nil {
		return err
	}

	if err := resp.want("GET SubscribeURL", http.StatusOK); err != nil {
		return err
	}

	if err := bodyContains(resp, "<ConfirmSubscriptionResult>"); err != nil {
		return err
	}

	subs, err := c.ListSubscriptionsByTopic(ctx, &sns.ListSubscriptionsByTopicInput{TopicArn: topic.TopicArn})
	if err != nil {
		return fmt.Errorf("ListSubscriptionsByTopic: %w", err)
	}

	if len(subs.Subscriptions) != 1 || !strings.HasPrefix(aws.ToString(subs.Subscriptions[0].SubscriptionArn), "arn:aws:sns:") {
		return fmt.Errorf("%w: subscriptions after confirming = %+v", errUnexpected, subs.Subscriptions)
	}

	return nil
}

// awaitSinkObject reads object name from the SNS sink bucket, waiting for the
// delivery to write it.
func awaitSinkObject(ctx context.Context, inst *servetest.Instance, name string) ([]byte, error) {
	const wait, tick = 10 * time.Second, 100 * time.Millisecond

	u := inst.URL[servetest.GCP] + "/storage/v1/b/" + snsSink + "/o/" + name + "?alt=media"

	for deadline := time.Now().Add(wait); ; {
		resp, err := rawCall(ctx, inst, http.MethodGet, u, "", nil)
		if err != nil {
			return nil, err
		}

		if resp.Status == http.StatusOK {
			return resp.Body, nil
		}

		if time.Now().After(deadline) {
			return nil, fmt.Errorf("%w: no delivery to the subscriber in %s: %d %s", errUnexpected, wait, resp.Status, resp.Body)
		}

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(tick):
		}
	}
}

// k8sOpenAPIV2 is a WS3 row: GET /openapi/v2 on the Kubernetes listener
// answers a Swagger 2.0 document, as helm and older kubectl fetch it.
func k8sOpenAPIV2(t *testing.T, inst *servetest.Instance) error {
	resp, err := k8sCall(t.Context(), k8sClient(t, inst), http.MethodGet, inst.URL[servetest.K8s]+"/openapi/v2", "")
	if err != nil {
		return err
	}

	if err := resp.want("GET /openapi/v2", http.StatusOK); err != nil {
		return err
	}

	if v := resp.jsonField("swagger"); v != "2.0" {
		return fmt.Errorf("%w: swagger %v, want 2.0", errUnexpected, v)
	}

	return nil
}

// k8sOpenAPIV3 is a WS3 row: GET /openapi/v3 lists a document per served
// group-version, apps/v1 among them, as kubectl's validation reads it.
func k8sOpenAPIV3(t *testing.T, inst *servetest.Instance) error {
	resp, err := k8sCall(t.Context(), k8sClient(t, inst), http.MethodGet, inst.URL[servetest.K8s]+"/openapi/v3", "")
	if err != nil {
		return err
	}

	if err := resp.want("GET /openapi/v3", http.StatusOK); err != nil {
		return err
	}

	ref, _ := resp.jsonField("paths.apis/apps/v1.serverRelativeURL").(string)
	if !strings.HasPrefix(ref, "/openapi/v3/apis/apps/v1") {
		return fmt.Errorf("%w: apps/v1 serverRelativeURL %q: %s", errUnexpected, ref, resp.Body)
	}

	return nil
}

// k8sOpenAPIV3Group is a WS3 row: the apps/v1 document the discovery links to
// is OpenAPI 3.0 and has a Deployment schema.
func k8sOpenAPIV3Group(t *testing.T, inst *servetest.Instance) error {
	resp, err := k8sCall(t.Context(), k8sClient(t, inst), http.MethodGet,
		inst.URL[servetest.K8s]+"/openapi/v3/apis/apps/v1?hash=cloudemu", "")
	if err != nil {
		return err
	}

	if err := resp.want("GET /openapi/v3/apis/apps/v1", http.StatusOK); err != nil {
		return err
	}

	var doc struct {
		OpenAPI    string `json:"openapi"`
		Components struct {
			Schemas map[string]any `json:"schemas"`
		} `json:"components"`
	}

	if err := json.Unmarshal(resp.Body, &doc); err != nil {
		return fmt.Errorf("%w: apps/v1 document: %v", errUnexpected, err)
	}

	if !strings.HasPrefix(doc.OpenAPI, "3.0") || doc.Components.Schemas["io.k8s.api.apps.v1.Deployment"] == nil {
		return fmt.Errorf("%w: apps/v1 document openapi %q without a Deployment schema", errUnexpected, doc.OpenAPI)
	}

	return nil
}

// bodyContains fails unless the response body contains s.
func bodyContains(resp *rawResponse, s string) error {
	if !bytes.Contains(resp.Body, []byte(s)) {
		return fmt.Errorf("%w: body does not contain %q: %s", errUnexpected, s, resp.Body)
	}

	return nil
}

// s3Call is one bucket sub-resource request a row sends. Its own answer does
// not matter to the row; what it does to the bucket does.
type s3Call struct {
	name string
	send func(ctx context.Context, bucket string) error
}

// sent passes an error answer from the server, which these rows expect for a
// sub-resource serve does not implement, and returns any other error: a
// request that never reached the server proves nothing.
func sent(name string, err error) error {
	if err == nil || httpStatusOf(err) != 0 {
		return nil
	}

	return fmt.Errorf("%s: %w", name, err)
}

// emptySHA256 is the SHA-256 of an empty payload, the X-Amz-Content-Sha256 of
// a request without a body.
const emptySHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

// s3SignedCall sends one bodyless S3 request in path style, SigV4-signed for
// the fake key, the way a client that builds its own requests does.
func s3SignedCall(ctx context.Context, inst *servetest.Instance, method, bucket, rawQuery string) (*rawResponse, error) {
	u := inst.URL[servetest.AWS] + "/" + bucket
	if rawQuery != "" {
		u += "?" + rawQuery
	}

	req, err := http.NewRequestWithContext(ctx, method, u, nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("X-Amz-Content-Sha256", emptySHA256)

	creds := aws.Credentials{AccessKeyID: fakeAWSKey.id, SecretAccessKey: fakeAWSKey.secret}
	if err := v4.NewSigner().SignHTTP(ctx, creds, req, emptySHA256, "s3", "us-east-1", time.Now()); err != nil {
		return nil, err
	}

	header := map[string]string{}
	for k := range req.Header {
		header[k] = req.Header.Get(k)
	}

	return rawCall(ctx, inst, method, u, "", header)
}

// s3Raw is a signed bodyless request for a bucket sub-resource.
func s3Raw(inst *servetest.Instance, method, rawQuery string) s3Call {
	return s3Call{name: method + " ?" + rawQuery, send: func(ctx context.Context, bucket string) error {
		_, err := s3SignedCall(ctx, inst, method, bucket, rawQuery)
		return err
	}}
}

// s3BucketExists reports whether HeadBucket finds bucket.
func s3BucketExists(ctx context.Context, c *s3.Client, bucket string) (bool, error) {
	_, err := c.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(bucket)})

	switch {
	case err == nil:
		return true, nil
	case httpStatusOf(err) == http.StatusNotFound:
		return false, nil
	default:
		return false, fmt.Errorf("HeadBucket %s: %w", bucket, err)
	}
}

// wantBucketsSurvive sends each call to its own new empty bucket, which must
// still exist afterwards.
func wantBucketsSurvive(ctx context.Context, c *s3.Client, prefix string, calls []s3Call) error {
	var errs []error

	for i, call := range calls {
		bucket := fmt.Sprintf("%s-%d", prefix, i)
		if _, err := c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)}); err != nil {
			return fmt.Errorf("create %s: %w", bucket, err)
		}

		if err := sent(call.name, call.send(ctx, bucket)); err != nil {
			return err
		}

		ok, err := s3BucketExists(ctx, c, bucket)

		switch {
		case err != nil:
			errs = append(errs, err)
		case !ok:
			errs = append(errs, fmt.Errorf("%w: bucket gone after %s on an empty bucket", errUnexpected, call.name))
		}
	}

	return errors.Join(errs...)
}

// wantNoBucketsCreated sends each call to its own missing bucket, which must
// still be missing afterwards.
func wantNoBucketsCreated(ctx context.Context, c *s3.Client, prefix string, calls []s3Call) error {
	var errs []error

	for i, call := range calls {
		bucket := fmt.Sprintf("%s-%d", prefix, i)
		if err := sent(call.name, call.send(ctx, bucket)); err != nil {
			return err
		}

		ok, err := s3BucketExists(ctx, c, bucket)

		switch {
		case err != nil:
			errs = append(errs, err)
		case ok:
			errs = append(errs, fmt.Errorf("%w: bucket created by %s on a missing bucket", errUnexpected, call.name))
		}
	}

	return errors.Join(errs...)
}

// awsS3UnknownSubresource is R15: a bucket sub-resource serve does not
// implement never deletes the bucket or creates a missing one.
func awsS3UnknownSubresource(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	c := awsS3(inst)

	err := wantBucketsSurvive(ctx, c, "r15", []s3Call{
		{name: "DeleteBucketAnalyticsConfiguration", send: func(ctx context.Context, bucket string) error {
			_, err := c.DeleteBucketAnalyticsConfiguration(ctx, &s3.DeleteBucketAnalyticsConfigurationInput{
				Bucket: aws.String(bucket), Id: aws.String("x"),
			})

			return err
		}},
		{name: "DeleteBucketInventoryConfiguration", send: func(ctx context.Context, bucket string) error {
			_, err := c.DeleteBucketInventoryConfiguration(ctx, &s3.DeleteBucketInventoryConfigurationInput{
				Bucket: aws.String(bucket), Id: aws.String("x"),
			})

			return err
		}},
	})

	return errors.Join(err, wantNoBucketsCreated(ctx, c, "r15-missing", []s3Call{s3Raw(inst, http.MethodPut, "metrics&id=x")}))
}

// awsS3UnknownSubresourceDelete: more DELETEs of sub-resources serve does not
// implement leave the empty bucket in place.
func awsS3UnknownSubresourceDelete(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	c := awsS3(inst)

	return wantBucketsSurvive(ctx, c, "r15d", []s3Call{
		{name: "DeleteBucketMetricsConfiguration", send: func(ctx context.Context, bucket string) error {
			_, err := c.DeleteBucketMetricsConfiguration(ctx, &s3.DeleteBucketMetricsConfigurationInput{
				Bucket: aws.String(bucket), Id: aws.String("x"),
			})

			return err
		}},
		{name: "DeleteBucketIntelligentTieringConfiguration", send: func(ctx context.Context, bucket string) error {
			_, err := c.DeleteBucketIntelligentTieringConfiguration(ctx, &s3.DeleteBucketIntelligentTieringConfigurationInput{
				Bucket: aws.String(bucket), Id: aws.String("x"),
			})

			return err
		}},
		s3Raw(inst, http.MethodDelete, "metadataConfiguration"),
		s3Raw(inst, http.MethodDelete, "abac"),
	})
}

// awsS3UnknownSubresourceCreate: PUTs of sub-resources serve does not
// implement never create the missing bucket they name.
func awsS3UnknownSubresourceCreate(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	c := awsS3(inst)

	return wantNoBucketsCreated(ctx, c, "r15c", []s3Call{
		{name: "PutBucketMetricsConfiguration", send: func(ctx context.Context, bucket string) error {
			_, err := c.PutBucketMetricsConfiguration(ctx, &s3.PutBucketMetricsConfigurationInput{
				Bucket: aws.String(bucket), Id: aws.String("x"), MetricsConfiguration: &s3types.MetricsConfiguration{Id: aws.String("x")},
			})

			return err
		}},
		{name: "PutBucketAnalyticsConfiguration", send: func(ctx context.Context, bucket string) error {
			_, err := c.PutBucketAnalyticsConfiguration(ctx, &s3.PutBucketAnalyticsConfigurationInput{
				Bucket: aws.String(bucket), Id: aws.String("x"), AnalyticsConfiguration: &s3types.AnalyticsConfiguration{
					Id: aws.String("x"), StorageClassAnalysis: &s3types.StorageClassAnalysis{},
				},
			})

			return err
		}},
		s3Raw(inst, http.MethodPut, "metadataTable"),
	})
}

// awsS3UnknownSubresourceGet: GETs of sub-resources serve does not implement
// never answer with the bucket's object listing.
func awsS3UnknownSubresourceGet(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	cp := newCapture(inst)
	c := s3.NewFromConfig(awsCaptured(inst, "us-east-1", cp), func(o *s3.Options) { o.UsePathStyle = true })

	const bucket = "r15g"

	if _, err := c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)}); err != nil {
		return fmt.Errorf("create %s: %w", bucket, err)
	}

	var errs []error

	notListing := func(name string, body []byte) {
		if bytes.Contains(body, []byte("<ListBucketResult")) {
			errs = append(errs, fmt.Errorf("%w: %s answered a ListBucketResult", errUnexpected, name))
		}
	}

	_, err := c.GetBucketMetricsConfiguration(ctx, &s3.GetBucketMetricsConfigurationInput{Bucket: aws.String(bucket), Id: aws.String("x")})
	if err := sent("GetBucketMetricsConfiguration", err); err != nil {
		return err
	}

	notListing("GetBucketMetricsConfiguration", cp.lastResponse().Body)

	_, err = c.GetBucketInventoryConfiguration(ctx, &s3.GetBucketInventoryConfigurationInput{Bucket: aws.String(bucket), Id: aws.String("x")})
	if err := sent("GetBucketInventoryConfiguration", err); err != nil {
		return err
	}

	notListing("GetBucketInventoryConfiguration", cp.lastResponse().Body)

	resp, err := s3SignedCall(ctx, inst, http.MethodGet, bucket, "abac")
	if err != nil {
		return err
	}

	notListing("GET ?abac", resp.Body)

	return errors.Join(errs...)
}

// awsS3ListParameters pins the bucket requests that keep reaching bucket CRUD:
// ListObjectsV2 and ListObjects with every list parameter, a presigned
// ListObjectsV2 URL, HeadBucket, CreateBucket and DeleteBucket.
func awsS3ListParameters(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	c := awsS3(inst)

	const bucket = "r15-list"

	keys := []string{"a/1", "a/2", "b/1", "c/1"}

	if _, err := c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)}); err != nil {
		return fmt.Errorf("CreateBucket: %w", err)
	}

	for _, k := range keys {
		if _, err := c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String(k), Body: strings.NewReader(k)}); err != nil {
			return fmt.Errorf("PutObject %s: %w", k, err)
		}
	}

	if err := s3ListV2Pages(ctx, c, bucket); err != nil {
		return err
	}

	if err := s3ListDelimited(ctx, c, bucket); err != nil {
		return err
	}

	v1, err := c.ListObjects(ctx, &s3.ListObjectsInput{
		Bucket: aws.String(bucket), Marker: aws.String("a/2"), Prefix: aws.String(""), MaxKeys: aws.Int32(10),
		EncodingType: s3types.EncodingTypeUrl,
	})
	if err != nil {
		return fmt.Errorf("ListObjects with marker: %w", err)
	}

	if got := listKeys(v1.Contents); !slices.Equal(got, []string{"b/1", "c/1"}) {
		return fmt.Errorf("%w: ListObjects after marker a/2 = %v", errUnexpected, got)
	}

	if err := s3PresignedList(ctx, inst, bucket); err != nil {
		return err
	}

	return s3EmptyAndDelete(ctx, c, bucket, keys)
}

// s3ListV2Pages lists in two pages with start-after, max-keys,
// continuation-token, fetch-owner and encoding-type.
func s3ListV2Pages(ctx context.Context, c *s3.Client, bucket string) error {
	in := &s3.ListObjectsV2Input{
		Bucket: aws.String(bucket), StartAfter: aws.String("a/1"), MaxKeys: aws.Int32(2), FetchOwner: aws.Bool(true),
		EncodingType: s3types.EncodingTypeUrl,
	}

	p1, err := c.ListObjectsV2(ctx, in)
	if err != nil {
		return fmt.Errorf("ListObjectsV2 page 1: %w", err)
	}

	if got := listKeys(p1.Contents); !slices.Equal(got, []string{"a/2", "b/1"}) || !aws.ToBool(p1.IsTruncated) {
		return fmt.Errorf("%w: ListObjectsV2 page 1 = %v, truncated %v", errUnexpected, got, aws.ToBool(p1.IsTruncated))
	}

	if p1.Contents[0].Owner == nil {
		return fmt.Errorf("%w: ListObjectsV2 with fetch-owner has no Owner", errUnexpected)
	}

	in.ContinuationToken = p1.NextContinuationToken

	p2, err := c.ListObjectsV2(ctx, in)
	if err != nil {
		return fmt.Errorf("ListObjectsV2 page 2: %w", err)
	}

	if got := listKeys(p2.Contents); !slices.Equal(got, []string{"c/1"}) || aws.ToBool(p2.IsTruncated) {
		return fmt.Errorf("%w: ListObjectsV2 page 2 = %v, truncated %v", errUnexpected, got, aws.ToBool(p2.IsTruncated))
	}

	return nil
}

// s3ListDelimited lists with prefix and delimiter.
func s3ListDelimited(ctx context.Context, c *s3.Client, bucket string) error {
	out, err := c.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String(bucket), Delimiter: aws.String("/")})
	if err != nil {
		return fmt.Errorf("ListObjectsV2 with delimiter: %w", err)
	}

	var prefixes []string
	for _, p := range out.CommonPrefixes {
		prefixes = append(prefixes, aws.ToString(p.Prefix))
	}

	if !slices.Equal(prefixes, []string{"a/", "b/", "c/"}) || len(out.Contents) != 0 {
		return fmt.Errorf("%w: ListObjectsV2 delimiter / = prefixes %v, %d keys", errUnexpected, prefixes, len(out.Contents))
	}

	out, err = c.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String(bucket), Prefix: aws.String("a/"), Delimiter: aws.String("/")})
	if err != nil {
		return fmt.Errorf("ListObjectsV2 with prefix: %w", err)
	}

	if got := listKeys(out.Contents); !slices.Equal(got, []string{"a/1", "a/2"}) {
		return fmt.Errorf("%w: ListObjectsV2 prefix a/ = %v", errUnexpected, got)
	}

	return nil
}

// s3PresignedList reads a presigned ListObjectsV2 URL, which carries SigV4 in
// its X-Amz-* query keys, with a plain GET.
func s3PresignedList(ctx context.Context, inst *servetest.Instance, bucket string) error {
	u := inst.URL[servetest.AWS] + "/" + bucket + "?list-type=2&prefix=b%2F"

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}

	creds := aws.Credentials{AccessKeyID: fakeAWSKey.id, SecretAccessKey: fakeAWSKey.secret}

	signed, _, err := v4.NewSigner().PresignHTTP(ctx, creds, req, "UNSIGNED-PAYLOAD", "s3", "us-east-1", time.Now())
	if err != nil {
		return err
	}

	if !strings.Contains(signed, "X-Amz-Signature=") {
		return fmt.Errorf("%w: presigned URL has no X-Amz-Signature: %s", errUnexpected, signed)
	}

	resp, err := rawCall(ctx, inst, http.MethodGet, signed, "", nil)
	if err != nil {
		return err
	}

	if err := resp.want("presigned ListObjectsV2", http.StatusOK); err != nil {
		return err
	}

	return bodyContains(resp, "<Key>b/1</Key>")
}

// s3EmptyAndDelete deletes the keys and the bucket, which HeadBucket then no
// longer finds.
func s3EmptyAndDelete(ctx context.Context, c *s3.Client, bucket string, keys []string) error {
	ok, err := s3BucketExists(ctx, c, bucket)
	if err != nil || !ok {
		return fmt.Errorf("%w: HeadBucket before delete = %v, %v", errUnexpected, ok, err)
	}

	for _, k := range keys {
		if _, err := c.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(bucket), Key: aws.String(k)}); err != nil {
			return fmt.Errorf("DeleteObject %s: %w", k, err)
		}
	}

	if _, err := c.DeleteBucket(ctx, &s3.DeleteBucketInput{Bucket: aws.String(bucket)}); err != nil {
		return fmt.Errorf("DeleteBucket: %w", err)
	}

	if ok, err := s3BucketExists(ctx, c, bucket); err != nil || ok {
		return fmt.Errorf("%w: HeadBucket after DeleteBucket = %v, %v", errUnexpected, ok, err)
	}

	return nil
}

// listKeys returns the keys of a listing.
func listKeys(objs []s3types.Object) []string {
	keys := make([]string, 0, len(objs))
	for _, o := range objs {
		keys = append(keys, aws.ToString(o.Key))
	}

	return keys
}
