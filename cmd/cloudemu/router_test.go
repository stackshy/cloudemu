//go:build unix

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"cloud.google.com/go/firestore"
	"cloud.google.com/go/storage"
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

// bodyContains fails unless the response body contains s.
func bodyContains(resp *rawResponse, s string) error {
	if !bytes.Contains(resp.Body, []byte(s)) {
		return fmt.Errorf("%w: body does not contain %q: %s", errUnexpected, s, resp.Body)
	}

	return nil
}
