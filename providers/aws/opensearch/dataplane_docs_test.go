package opensearch_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/aws/cloudwatch"
	"github.com/stackshy/cloudemu/v2/providers/aws/opensearch"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

// dataPlaneCalls calls every data-plane operation on a domain.
func dataPlaneCalls(ctx context.Context, os driver.OpenSearch, domain string) map[string]error {
	sel, match := driver.IndexSelector{Names: "i"}, []byte(`{"query":{"match_all":{}}}`)
	doc := &driver.WriteDocumentInput{Index: "i", ID: "1", Body: []byte(`{"a":1}`)}
	errs := map[string]error{}

	_, errs["GetClusterInfo"] = os.GetClusterInfo(ctx, domain)
	_, errs["GetClusterHealth"] = os.GetClusterHealth(ctx, domain, driver.ClusterHealthInput{})
	_, errs["ListIndexStats"] = os.ListIndexStats(ctx, domain, driver.IndexSelector{})
	errs["PutIndex"] = os.PutIndex(ctx, domain, "i", nil)
	_, errs["DescribeIndexes"] = os.DescribeIndexes(ctx, domain, driver.DescribeIndexesInput{IndexSelector: sel})
	_, errs["IndexesExist"] = os.IndexesExist(ctx, domain, "i")
	errs["PutIndexMapping"] = os.PutIndexMapping(ctx, domain, sel, []byte(`{"properties":{"b":{"type":"long"}}}`))
	errs["PutIndexSettings"] = os.PutIndexSettings(ctx, domain, sel, []byte(`{"number_of_replicas":0}`))
	_, errs["RefreshIndexes"] = os.RefreshIndexes(ctx, domain, sel)
	_, errs["IndexDocument"] = os.IndexDocument(ctx, domain, doc)
	_, errs["GetDocument"] = os.GetDocument(ctx, domain, &driver.GetDocumentInput{Index: "i", ID: "1"})
	_, errs["GetDocumentSource"] = os.GetDocumentSource(ctx, domain, &driver.GetDocumentInput{Index: "i", ID: "1"})
	_, errs["MultiGetDocuments"] = os.MultiGetDocuments(ctx, domain, &driver.MultiGetInput{Index: "i", Body: []byte(`{"ids":["1"]}`)})
	_, errs["UpdateDocument"] = os.UpdateDocument(ctx, domain,
		&driver.WriteDocumentInput{Index: "i", ID: "1", Body: []byte(`{"doc":{"b":2}}`)})
	_, errs["BulkDocuments"] = os.BulkDocuments(ctx, domain, "i", []byte(`{"index":{}}`+"\n{}\n"))
	_, errs["SearchDocuments"] = os.SearchDocuments(ctx, domain, driver.SearchInput{IndexSelector: sel, Body: match})
	_, errs["CountDocuments"] = os.CountDocuments(ctx, domain, sel, match)
	_, errs["DeleteDocument"] = os.DeleteDocument(ctx, domain, driver.DeleteDocumentInput{Index: "i", ID: "1"})
	_, errs["DeleteDocumentsByQuery"] = os.DeleteDocumentsByQuery(ctx, domain, driver.DeleteByQueryInput{IndexSelector: sel, Body: match})
	errs["DeleteIndexes"] = os.DeleteIndexes(ctx, domain, sel)

	return errs
}

// A Go caller has nothing that outlives the domain: once it is deleted every
// operation fails, also after a domain of the same name takes its place.
func TestDataPlaneFollowsTheDomain(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()
	createDomain(t, m, "dom")

	for op, err := range dataPlaneCalls(ctx, m, "dom") {
		if err != nil {
			t.Errorf("%s: %v", op, err)
		}
	}

	putDoc(t, m, "dom", "i", "1", `{}`)

	if _, err := m.DeleteDomain(ctx, "dom"); err != nil {
		t.Fatal(err)
	}

	errs := dataPlaneCalls(ctx, m, "dom")
	errs["RefuseRequest"] = m.RefuseRequest(ctx, "dom", driver.Unsupported("this"))

	for op, err := range errs {
		if cerrors.ReasonOf(err) != driver.ExResourceNotFound {
			t.Errorf("%s on a deleted domain = %v, want %s", op, err, driver.ExResourceNotFound)
		}
	}

	createDomain(t, m, "dom")

	if exist, err := m.IndexesExist(ctx, "dom", "i"); err != nil || exist {
		t.Fatalf("the new domain has the index of the old one: %v, %v", exist, err)
	}
}

// Every Go call is one request in the metrics, by the class of its answer.
func TestGoCallsCountAsRequests(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(clock), config.WithAccountID("123456789012"))
	m, cw := opensearch.New(opts), cloudwatch.New(opts)
	ctx := context.Background()

	m.SetMonitoring(cw)
	createDomain(t, m, "dom")

	calls := dataPlaneCalls(ctx, m, "dom")

	// Answers that are no success: three 4xx without an error, one with, two 5xx.
	_, _ = m.IndexesExist(ctx, "dom", "nope")
	putDoc(t, m, "dom", "i", "1", `{}`)
	_, _ = m.GetClusterHealth(ctx, "dom", driver.ClusterHealthInput{WaitForStatus: driver.HealthGreen})
	_, _ = m.DeleteDocument(ctx, "dom", driver.DeleteDocumentInput{Index: "i", ID: "nope"})
	_, _ = m.GetDocumentSource(ctx, "dom", &driver.GetDocumentInput{Index: "i", ID: "nope"})
	_ = m.RefuseRequest(ctx, "dom", driver.Unsupported("this"))
	_, _ = m.SearchDocuments(ctx, "dom", driver.SearchInput{Body: []byte(`{"aggs":{}}`)})

	// These reach no cluster.
	_, _ = m.GetClusterInfo(ctx, "nosuch")
	_, _ = m.FindDomain(ctx, driver.DomainEndpoint{Region: "us-east-1", Name: "dom"})

	ok := float64(len(calls) + 1)
	for metric, want := range map[string]float64{"OpenSearchRequests": ok + 6, "2xx": ok, "4xx": 4, "5xx": 2} {
		if got, _ := sum(t, cw, metric, clock.Now()); got != want {
			t.Errorf("%s = %v, want %v", metric, got, want)
		}
	}
}

func wantSearchError(t *testing.T, err error, code cerrors.Code, typ string) {
	t.Helper()

	if _, ok := cerrors.DetailOf[driver.SearchFailure](err); !ok || cerrors.GetCode(err) != code || cerrors.ReasonOf(err) != typ {
		t.Fatalf("error = %v (%s), want %s %s", err, cerrors.ReasonOf(err), code, typ)
	}
}

func TestMultiGet(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()
	createDomain(t, m, "dom")
	putDoc(t, m, "dom", "i", "1", `{"a":1,"b":2}`)

	get := func(body string) ([]driver.MultiGetItem, error) {
		return m.MultiGetDocuments(ctx, "dom", &driver.MultiGetInput{
			Index: "i", Body: []byte(body), Source: driver.SourceFilter{Includes: []string{"a"}},
		})
	}

	items, err := get(`{"docs":[{"_id":"1"},{"_id":1,"_source":["b"]},{"_id":"zz"},{"_index":"nope","_id":"1"}]}`)
	if err != nil || len(items) != 4 {
		t.Fatalf("mget = %+v, %v", items, err)
	}

	if a, b := string(items[0].Result.Source), string(items[1].Result.Source); a != `{"a":1}` || b != `{"b":2}` {
		t.Errorf("sources = %s and %s", a, b)
	}

	if items[2].Err != nil || items[2].Result.Found {
		t.Errorf("a missing document = %+v", items[2])
	}

	wantSearchError(t, items[3].Err, cerrors.NotFound, "index_not_found_exception")

	const invalid = "action_request_validation_exception"

	for body, typ := range map[string]string{
		`{"docs":[]}`: invalid, `{"docs":[{"_index":"i"}]}`: invalid, ``: "parsing_exception", `[1]`: "parsing_exception",
	} {
		_, err := get(body)
		wantSearchError(t, err, cerrors.InvalidArgument, typ)
	}

	_, err = get(`{"docs":[],"stored_fields":[]}`)
	wantSearchError(t, err, cerrors.Unimplemented, driver.TypeUnsupported)
}

func TestWaitForStatus(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()
	createDomain(t, m, "dom")

	if err := m.PutIndex(ctx, "dom", "i", nil); err != nil { // one node, so its replicas are unassigned
		t.Fatal(err)
	}

	for want, timesOut := range map[string]bool{"": false, driver.HealthRed: false, driver.HealthYellow: false, driver.HealthGreen: true} {
		h, err := m.GetClusterHealth(ctx, "dom", driver.ClusterHealthInput{WaitForStatus: want})
		if err != nil || h.Status != driver.HealthYellow || h.TimedOut != timesOut {
			t.Errorf("wait for %q = %+v, %v; want timed out %v", want, h, err, timesOut)
		}
	}

	_, err := m.GetClusterHealth(ctx, "dom", driver.ClusterHealthInput{WaitForStatus: "blue"})
	wantSearchError(t, err, cerrors.Unimplemented, driver.TypeUnsupported)
}

func TestSourceOfMissingDocument(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()
	createDomain(t, m, "dom")
	putDoc(t, m, "dom", "i", "1", `{"a":"<a&b>"}`)

	src, err := m.GetDocumentSource(ctx, "dom", &driver.GetDocumentInput{Index: "i", ID: "1"})
	if err != nil || string(src) != `{"a":"<a&b>"}` || !json.Valid(src) {
		t.Fatalf("source = %s, %v", src, err)
	}

	_, err = m.GetDocumentSource(ctx, "dom", &driver.GetDocumentInput{Index: "i", ID: "zz"})
	wantSearchError(t, err, cerrors.NotFound, driver.TypeResourceNotFound)
	_, err = m.GetDocumentSource(ctx, "dom", &driver.GetDocumentInput{Index: "i", ID: "1", Source: driver.SourceFilter{Disabled: true}})
	wantSearchError(t, err, cerrors.NotFound, driver.TypeResourceNotFound)
	_, err = m.GetDocumentSource(ctx, "dom", &driver.GetDocumentInput{Index: "nope", ID: "1"})
	wantSearchError(t, err, cerrors.NotFound, "index_not_found_exception")
}

func TestRefuseRequest(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()
	createDomain(t, m, "dom")

	refusal := driver.Unsupported("this")
	if err := m.RefuseRequest(ctx, "dom", refusal); err != error(refusal) {
		t.Fatalf("RefuseRequest = %v, want the refusal", err)
	}

	wantException(t, m.RefuseRequest(ctx, "dom", nil), driver.ExValidation)
}

func TestFindDomain(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()
	st := createDomain(t, m, "my-dom")

	for _, ep := range []driver.DomainEndpoint{{Region: "us-east-1", Name: "my-dom"}, {Region: "us-east-1", Host: st.Endpoint}} {
		if name, err := m.FindDomain(ctx, ep); err != nil || name != "my-dom" {
			t.Errorf("FindDomain(%+v) = %q, %v", ep, name, err)
		}
	}

	for _, ep := range []driver.DomainEndpoint{
		{}, {Region: "us-east-1"}, {Region: "eu-west-1", Name: "my-dom"}, {Region: "us-east-1", Host: "search-my-dom-0.us-east-1.es.amazonaws.com"},
	} {
		_, err := m.FindDomain(ctx, ep)
		wantException(t, err, driver.ExResourceNotFound)
	}
}

// A nil input names nothing, so the cluster refuses it.
func TestNilDocumentInput(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()
	createDomain(t, m, "dom")

	errs := map[string]error{}
	_, errs["IndexDocument"] = m.IndexDocument(ctx, "dom", nil)
	_, errs["UpdateDocument"] = m.UpdateDocument(ctx, "dom", nil)
	_, errs["GetDocument"] = m.GetDocument(ctx, "dom", nil)
	_, errs["GetDocumentSource"] = m.GetDocumentSource(ctx, "dom", nil)
	_, errs["MultiGetDocuments"] = m.MultiGetDocuments(ctx, "dom", nil)

	for op, err := range errs {
		if err == nil {
			t.Errorf("%s took a nil input", op)
		}
	}
}
