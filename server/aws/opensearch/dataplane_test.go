package opensearch_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsos "github.com/aws/aws-sdk-go-v2/service/opensearch"
	"github.com/aws/aws-sdk-go-v2/service/opensearch/document"
	ostypes "github.com/aws/aws-sdk-go-v2/service/opensearch/types"
	awshttp "github.com/aws/smithy-go/transport/http"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// dataPlane is a full AWS server with one domain, its SDK client and a plain
// HTTP client for the domain endpoint.
type dataPlane struct {
	t        *testing.T
	url      string
	client   *awsos.Client
	endpoint string
}

func newDataPlane(t *testing.T, opts ...config.Option) *dataPlane {
	t.Helper()

	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	opts = append([]config.Option{config.WithClock(clock)}, opts...)

	ts := httptest.NewServer(awsserver.New(awsserver.DriversFrom(cloudemu.NewAWS(opts...))))
	t.Cleanup(ts.Close)

	d := &dataPlane{t: t, url: ts.URL, client: awsos.NewFromConfig(sdkconfig.AWS(ts.URL, "us-east-1", "test", "test", ""))}

	out, err := d.client.CreateDomain(context.Background(), &awsos.CreateDomainInput{DomainName: aws.String("shop")})
	if err != nil {
		t.Fatalf("CreateDomain: %v", err)
	}

	d.endpoint = aws.ToString(out.DomainStatus.Endpoint)

	return d
}

func (d *dataPlane) send(req *http.Request) (int, string, http.Header) {
	d.t.Helper()

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		d.t.Fatal(err)
	}
	defer resp.Body.Close()

	b, _ := io.ReadAll(resp.Body)

	return resp.StatusCode, string(b), resp.Header
}

// do sends a request to the domain by its endpoint host.
func (d *dataPlane) do(method, path, body string) (int, string) {
	d.t.Helper()

	req, err := http.NewRequest(method, d.url+path, strings.NewReader(body))
	if err != nil {
		d.t.Fatal(err)
	}

	req.Host = d.endpoint
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}

	status, out, _ := d.send(req)

	return status, out
}

func (d *dataPlane) want(method, path, body string, status int, contains ...string) string {
	d.t.Helper()

	got, out := d.do(method, path, body)
	if got != status {
		d.t.Fatalf("%s %s = %d %s, want %d", method, path, got, out, status)
	}

	for _, c := range contains {
		if !strings.Contains(out, c) {
			d.t.Fatalf("%s %s = %s, want %q in it", method, path, out, c)
		}
	}

	return out
}

func TestDataPlaneRoundTrip(t *testing.T) {
	d := newDataPlane(t)

	d.want("GET", "/", "", 200, `"distribution":"opensearch"`, `"number":"2.11.0"`, `:shop"`)
	d.want("PUT", "/books", `{"mappings":{"properties":{"title":{"type":"text"},"year":{"type":"integer"}}}}`, 200, `"acknowledged":true`)
	d.want("PUT", "/books", "", 400, "resource_already_exists_exception")
	d.want("HEAD", "/books", "", 200)
	d.want("HEAD", "/nope", "", 404)

	d.want("PUT", "/books/_doc/1?refresh=true", `{"title":"Go in Action","year":2015}`, 201, `"result":"created"`, `"_version":1`)
	d.want("PUT", "/books/_doc/1", `{"title":"Go in Action","year":2016}`, 200, `"result":"updated"`)
	d.want("PUT", "/books/_create/1", `{}`, 409, "version_conflict_engine_exception")
	d.want("PUT", "/books/_doc/a%2Fb", `{"title":"Slash","year":1}`, 201, `"_id":"a/b"`)
	d.want("GET", "/books/_doc/a%2Fb", "", 200, `"found":true`)
	d.want("GET", "/books/_doc/zz", "", 404, `"found":false`)
	d.want("GET", "/books/_doc/1?_source_includes=year", "", 200, `"_source":{"year":2016}`)
	d.want("GET", "/books/_source/1", "", 200, `{"title":"Go in Action","year":2016}`)
	d.want("GET", "/books/_source/zz", "", 404, "resource_not_found_exception")
	d.want("POST", "/books/_update/1", `{"doc":{"year":2017}}`, 200, `"_version":3`)
	d.want("POST", "/_bulk", `{"index":{"_index":"books","_id":"2"}}`+"\n"+`{"title":"Learning Go","year":2021}`+"\n", 200, `"errors":false`)

	d.want("POST", "/books/_search", `{"query":{"match":{"title":"go"}},"sort":[{"year":"desc"}]}`, 200, `"value":2`, `"sort":[2021]`)
	d.want("GET", "/books/_search?size=1&sort=year:asc&filter_path=hits.hits._id", "", 200, `{"hits":{"hits":[{"_id":"a/b"}]}}`)
	d.want("GET", "/books/_count", "", 200, `"count":3`)
	d.want("POST", "/books/_mget", `{"ids":["1","zz"]}`, 200, `"found":true`, `"found":false`)
	d.want("GET", "/_cluster/health", "", 200, `"status":"yellow"`)
	d.want("GET", "/_cluster/health?wait_for_status=green", "", 408, `"timed_out":true`)
	d.want("GET", "/books/_mapping", "", 200, `"year":{"type":"integer"}`)
	d.want("PUT", "/books/_settings", `{"index":{"number_of_replicas":0}}`, 200)
	d.want("GET", "/books/_settings", "", 200, `"number_of_replicas":"0"`)
	d.want("GET", "/_cat/indices?h=health,index,pri,docs.count", "", 200, "green books 5 3\n")
	d.want("GET", "/_cat/indices?v", "", 200, "health status index uuid")
	d.want("GET", "/_cat/indices?format=json", "", 200, `"docs.count":"3"`)
	d.want("GET", "/_cluster/health?pretty", "", 200, "\n  \"status\": \"green\"")
	d.want("POST", "/books/_delete_by_query", `{"query":{"term":{"year":2021}}}`, 200, `"deleted":1`)
	d.want("DELETE", "/books/_doc/1", "", 200, `"result":"deleted"`)
	d.want("DELETE", "/books/_doc/1", "", 404, `"result":"not_found"`)
	d.want("DELETE", "/books", "", 200)
	d.want("GET", "/books/_search", "", 404, "index_not_found_exception")
}

// An API, parameter or query the emulator does not implement is refused.
func TestDataPlaneRefusesUnsupported(t *testing.T) {
	d := newDataPlane(t)
	d.want("PUT", "/i/_doc/1", `{"a":1}`, 201)

	const unsupported = "unsupported_operation_exception"

	d.want("POST", "/i/_search", `{"aggs":{"x":{"terms":{"field":"a"}}}}`, 501, unsupported)
	d.want("POST", "/i/_search", `{"query":{"regexp":{"a":"x"}}}`, 501, unsupported)
	d.want("GET", "/i/_search?q=a:1", "", 501, unsupported)
	d.want("GET", "/i/_search?scroll=1m", "", 501, unsupported)
	d.want("PUT", "/i/_doc/1?pipeline=p", `{}`, 501, unsupported)
	d.want("POST", "/_msearch", `{}`, 501, unsupported)
	d.want("GET", "/_cat/nodes", "", 501, unsupported)
	d.want("PUT", "/i/mytype/1", `{}`, 501, unsupported)
	d.want("POST", "/i/_search", `{"query":{"bogus":{}}}`, 400, "parsing_exception")
	d.want("PATCH", "/i", `{}`, 405, "Incorrect HTTP method")
}

func TestDataPlaneBodies(t *testing.T) {
	d := newDataPlane(t)

	req := func(ctype, encoding string, body []byte) (int, string) {
		r, _ := http.NewRequest(http.MethodPut, d.url+"/_opensearch/us-east-1/shop/i/_doc/1", bytes.NewReader(body))
		r.Header.Set("Content-Type", ctype)

		if encoding != "" {
			r.Header.Set("Content-Encoding", encoding)
		}

		status, out, _ := d.send(r)

		return status, out
	}

	var zipped bytes.Buffer

	zw := gzip.NewWriter(&zipped)
	_, _ = zw.Write([]byte(`{"a":1}`))
	_ = zw.Close()

	if status, out := req("application/json", "gzip", zipped.Bytes()); status != 201 {
		t.Errorf("gzip body = %d %s", status, out)
	}

	d.want("GET", "/i/_source/1", "", 200, `{"a":1}`)

	if status, out := req("application/json", "gzip", []byte("junk")); status != 400 || !strings.Contains(out, "failed to read the request body") {
		t.Errorf("bad gzip = %d %s", status, out)
	}

	// The form type curl sends by default must reach this handler, not a
	// query-protocol one.
	if status, out := req("application/x-www-form-urlencoded", "", []byte(`{}`)); status != 406 || !strings.Contains(out, "is not supported") {
		t.Errorf("form body = %d %s", status, out)
	}
}

func TestDataPlaneAddressing(t *testing.T) {
	d := newDataPlane(t)

	get := func(host, path string) (int, string) {
		r, _ := http.NewRequest(http.MethodGet, d.url+path, nil)
		if host != "" {
			r.Host = host
		}

		status, out, _ := d.send(r)

		return status, out
	}

	for _, ok := range []struct{ host, path string }{
		{d.endpoint, "/"}, {d.endpoint + ":443", "/"}, {"", "/_opensearch/us-east-1/shop"}, {"", "/_opensearch/us-east-1/shop/"},
	} {
		if status, out := get(ok.host, ok.path); status != 200 ||
			!strings.Contains(out, `"cluster_name":"123456789012:shop"`) || !strings.Contains(out, `"distribution":"opensearch"`) {
			t.Errorf("%+v = %d %s", ok, status, out)
		}
	}

	for _, bad := range []struct{ host, path string }{
		{"search-shop-ffffffff.us-east-1.es.amazonaws.com", "/"},
		{strings.Replace(d.endpoint, "us-east-1", "eu-west-1", 1), "/"},
		{"", "/_opensearch/us-east-1/other/"}, {"", "/_opensearch/eu-west-1/shop/"},
	} {
		if status, out := get(bad.host, bad.path); status != 404 || !strings.Contains(out, "Message") {
			t.Errorf("%+v = %d %s, want 404", bad, status, out)
		}
	}
}

func TestDataPlaneWhileCreating(t *testing.T) {
	d := newDataPlane(t, config.WithAsyncSettle())
	if d.endpoint != "" {
		t.Fatalf("endpoint = %q while creating", d.endpoint)
	}

	r, _ := http.NewRequest(http.MethodGet, d.url+"/_opensearch/us-east-1/shop/", nil)
	if status, out, _ := d.send(r); status != 503 || !strings.Contains(out, "Creating") {
		t.Fatalf("request while creating = %d %s, want 503", status, out)
	}
}

func statusCode(err error) int {
	var re *awshttp.ResponseError
	if errors.As(err, &re) {
		return re.HTTPStatusCode()
	}

	return 0
}

func TestSDKIndexOperations(t *testing.T) {
	d := newDataPlane(t)
	ctx := context.Background()
	shop, name := aws.String("shop"), aws.String("books")

	schema := document.NewLazyDocument(map[string]any{
		"mappings": map[string]any{"properties": map[string]any{"title": map[string]any{"type": "text"}}},
	})

	created, err := d.client.CreateIndex(ctx, &awsos.CreateIndexInput{DomainName: shop, IndexName: name, IndexSchema: schema})
	if err != nil || created.Status != ostypes.IndexStatusCreated {
		t.Fatalf("CreateIndex = %+v, %v", created, err)
	}

	d.want("GET", "/books/_mapping", "", 200, `"title":{"type":"text"}`)

	_, err = d.client.CreateIndex(ctx, &awsos.CreateIndexInput{DomainName: shop, IndexName: name, IndexSchema: schema})

	var exists *ostypes.ResourceAlreadyExistsException
	if !errors.As(err, &exists) {
		t.Fatalf("duplicate CreateIndex = %v", err)
	}

	updated, err := d.client.UpdateIndex(ctx, &awsos.UpdateIndexInput{DomainName: shop, IndexName: name,
		IndexSchema: document.NewLazyDocument(map[string]any{
			"mappings": map[string]any{"properties": map[string]any{"year": map[string]any{"type": "integer"}}},
		})})
	if err != nil || updated.Status != ostypes.IndexStatusUpdated {
		t.Fatalf("UpdateIndex = %+v, %v", updated, err)
	}

	got, err := d.client.GetIndex(ctx, &awsos.GetIndexInput{DomainName: shop, IndexName: name})
	if err != nil {
		t.Fatalf("GetIndex: %v", err)
	}

	raw, err := got.IndexSchema.MarshalSmithyDocument()

	var parsed struct {
		Mappings struct{ Properties map[string]any }
	}
	if err != nil || json.Unmarshal(raw, &parsed) != nil || len(parsed.Mappings.Properties) != 2 {
		t.Fatalf("IndexSchema = %s, %v", raw, err)
	}

	deleted, err := d.client.DeleteIndex(ctx, &awsos.DeleteIndexInput{DomainName: shop, IndexName: name})
	if err != nil || deleted.Status != ostypes.IndexStatusDeleted {
		t.Fatalf("DeleteIndex = %+v, %v", deleted, err)
	}

	_, err = d.client.GetIndex(ctx, &awsos.GetIndexInput{DomainName: shop, IndexName: name})

	var missing *ostypes.ResourceNotFoundException
	if !errors.As(err, &missing) || statusCode(err) != 409 {
		t.Fatalf("GetIndex after delete = %v, want 409", err)
	}

	_, err = d.client.DescribeDomain(ctx, &awsos.DescribeDomainInput{DomainName: aws.String("nosuch")})
	if !errors.As(err, &missing) || statusCode(err) != 409 {
		t.Fatalf("DescribeDomain of a missing domain = %v, want 409", err)
	}
}

func TestSDKSettleAndDefaults(t *testing.T) {
	d := newDataPlane(t, config.WithAsyncSettle())
	ctx := context.Background()
	shop := aws.String("shop")

	desc, err := d.client.DescribeDomain(ctx, &awsos.DescribeDomainInput{DomainName: shop})
	if err != nil {
		t.Fatal(err)
	}

	st := desc.DomainStatus
	if st.DomainProcessingStatus != ostypes.DomainProcessingStatusTypeCreating || !aws.ToBool(st.Processing) || st.Endpoint != nil {
		t.Fatalf("while creating = %+v", st)
	}

	if st.ClusterConfig.InstanceType != ostypes.OpenSearchPartitionInstanceTypeM3MediumSearch || aws.ToInt32(st.ClusterConfig.InstanceCount) != 1 {
		t.Fatalf("cluster defaults = %+v", st.ClusterConfig)
	}

	_, err = d.client.GetIndex(ctx, &awsos.GetIndexInput{DomainName: shop, IndexName: aws.String("i")})

	var dep *ostypes.DependencyFailureException
	if !errors.As(err, &dep) || statusCode(err) != 424 {
		t.Fatalf("GetIndex while creating = %v, want 424", err)
	}

	del, err := d.client.DeleteDomain(ctx, &awsos.DeleteDomainInput{DomainName: shop})
	if err != nil || del.DomainStatus.DomainProcessingStatus != ostypes.DomainProcessingStatusTypeDeleting {
		t.Fatalf("DeleteDomain = %+v, %v", del, err)
	}

	if desc, err = d.client.DescribeDomain(ctx, &awsos.DescribeDomainInput{DomainName: shop}); err != nil || !aws.ToBool(desc.DomainStatus.Deleted) {
		t.Fatalf("while deleting = %+v, %v", desc, err)
	}

	var invalid *ostypes.ValidationException

	_, err = d.client.UpdateDomainConfig(ctx, &awsos.UpdateDomainConfigInput{
		DomainName: shop, ClusterConfig: &ostypes.ClusterConfig{InstanceCount: aws.Int32(3)},
	})
	if !errors.As(err, &invalid) {
		t.Fatalf("UpdateDomainConfig while deleting = %v", err)
	}

	_, err = d.client.UpgradeDomain(ctx, &awsos.UpgradeDomainInput{DomainName: shop, TargetVersion: aws.String("OpenSearch_3.1")})
	if !errors.As(err, &invalid) {
		t.Fatalf("UpgradeDomain while deleting = %v", err)
	}
}

func TestSDKTagLimitStatus(t *testing.T) {
	d := newDataPlane(t)
	tags := make([]ostypes.Tag, 0, 51)

	for i := range 51 {
		tags = append(tags, ostypes.Tag{Key: aws.String("k" + strings.Repeat("x", i)), Value: aws.String("v")})
	}

	_, err := d.client.CreateDomain(context.Background(), &awsos.CreateDomainInput{DomainName: aws.String("tagged"), TagList: tags})

	var limit *ostypes.LimitExceededException
	if !errors.As(err, &limit) || statusCode(err) != 409 {
		t.Fatalf("51 tags = %v, want LimitExceededException with 409", err)
	}
}

// The review case: a document nested 20 levels and many "**" in one request.
func TestDataPlaneFilterPathWildcards(t *testing.T) {
	d := newDataPlane(t)
	d.want("PUT", "/deep/_doc/1", strings.Repeat(`{"o":`, 19)+"1"+strings.Repeat("}", 19), 201)

	many := strings.Repeat("**.", 40)
	d.want("POST", "/deep/_search?filter_path=hits.hits._source."+many+"zzz", "", 200, "{}")
	d.want("POST", "/deep/_search?filter_path=-hits.hits._source."+many+"zzz", "", 200, `"_source":{"o":{"o":`)
	d.want("POST", "/deep/_search?filter_path=hits.**._id,**.max_score", "", 200, `{"hits":{"hits":[{"_id":"1"}],"max_score":1}}`)
}
