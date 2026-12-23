package opensearch_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/aws/cloudwatch"
	"github.com/stackshy/cloudemu/v2/providers/aws/opensearch"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
	"github.com/stackshy/cloudemu/v2/services/opensearch/searchengine"
)

func wantException(t *testing.T, err error, want string) {
	t.Helper()

	var apiErr *driver.APIError
	if !errors.As(err, &apiErr) || apiErr.Exception != want {
		t.Fatalf("error = %v, want %s", err, want)
	}
}

func createDomain(t *testing.T, m *opensearch.Mock, name string) *driver.DomainStatus {
	t.Helper()

	st, err := m.CreateDomain(context.Background(), driver.CreateDomainInput{DomainName: name})
	if err != nil {
		t.Fatalf("CreateDomain: %v", err)
	}

	return st
}

func settling(t *testing.T) (*opensearch.Mock, *config.FakeClock) {
	t.Helper()

	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))

	return opensearch.New(config.NewOptions(config.WithClock(clock), config.WithAsyncSettle())), clock
}

func TestCreateDomainClusterDefaults(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	if c := createDomain(t, m, "plain").ClusterConfig; c.InstanceType != "m3.medium.search" || c.InstanceCount != 1 {
		t.Fatalf("defaults = %+v", c)
	}

	st, err := m.CreateDomain(ctx, driver.CreateDomainInput{
		DomainName: "partial", ClusterConfig: driver.ClusterConfig{InstanceCount: 3},
	})
	if err != nil || st.ClusterConfig.InstanceType != "m3.medium.search" || st.ClusterConfig.InstanceCount != 3 {
		t.Fatalf("partial config = %+v, %v", st, err)
	}

	cfg, err := m.DescribeDomainConfig(ctx, "plain")
	if err != nil || cfg.ClusterConfig.InstanceCount != 1 {
		t.Fatalf("config = %+v, %v", cfg, err)
	}
}

func TestDomainSettles(t *testing.T) {
	m, clock := settling(t)
	ctx := context.Background()

	st := createDomain(t, m, "slow")
	if !st.Created || !st.Processing || st.DomainProcessingStatus != "Creating" || st.Endpoint != "" {
		t.Fatalf("create = %+v, want Creating with no endpoint", st)
	}

	_, err := m.CreateIndex(ctx, "slow", "i", map[string]json.RawMessage{})
	wantException(t, err, driver.ExDependencyFailure)

	if h, err := m.DescribeDomainHealth(ctx, "slow"); err != nil || string(h["ClusterHealth"]) != `"NotAvailable"` {
		t.Fatalf("health while creating = %s, %v", h, err)
	}

	clock.Advance(time.Minute)

	st, err = m.DescribeDomain(ctx, "slow")
	if err != nil || st.Processing || st.DomainProcessingStatus != "Active" || st.Endpoint == "" {
		t.Fatalf("after the window = %+v, %v, want Active with an endpoint", st, err)
	}

	pkg, err := m.CreatePackage(ctx, driver.CreatePackageInput{PackageName: "p", PackageType: "TXT-DICTIONARY", S3BucketName: "b", S3Key: "k"})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := m.AssociatePackage(ctx, pkg.PackageID, "slow"); err != nil {
		t.Fatal(err)
	}

	del, err := m.DeleteDomain(ctx, "slow")
	if err != nil || !del.Deleted || !del.Processing || del.DomainProcessingStatus != "Deleting" || del.Endpoint == "" {
		t.Fatalf("delete = %+v, %v", del, err)
	}

	clock.Advance(time.Second)

	if st, err = m.DescribeDomain(ctx, "slow"); err != nil || st.DomainProcessingStatus != "Deleting" {
		t.Fatalf("while deleting = %+v, %v", st, err)
	}

	// Deleting again changes nothing, and does not restart the window.
	if _, err := m.DeleteDomain(ctx, "slow"); err != nil {
		t.Fatalf("second delete: %v", err)
	}

	_, err = m.CreateDomain(ctx, driver.CreateDomainInput{DomainName: "slow"})
	wantException(t, err, driver.ExResourceAlreadyExists)
	_, err = m.Cluster(ctx, "slow")
	wantException(t, err, driver.ExDependencyFailure)

	clock.Advance(2500 * time.Millisecond)

	_, err = m.DescribeDomain(ctx, "slow")
	wantException(t, err, driver.ExResourceNotFound)

	if names, _ := m.ListDomainNames(ctx, ""); len(names) != 0 {
		t.Fatalf("deleted domain still listed: %v", names)
	}

	if d, _, _ := m.ListDomainsForPackage(ctx, pkg.PackageID, driver.Page{}); len(d) != 0 {
		t.Fatalf("package association survived the domain: %v", d)
	}

	createDomain(t, m, "slow")
}

func TestTickReapsDeletedDomain(t *testing.T) {
	m, clock := settling(t)
	createDomain(t, m, "gone")

	if _, err := m.DeleteDomain(context.Background(), "gone"); err != nil {
		t.Fatal(err)
	}

	if m.Tick(clock.Now()) {
		t.Fatal("Tick removed a domain inside its delete window")
	}

	if !m.Tick(clock.Now().Add(time.Minute)) {
		t.Fatal("Tick did not remove the deleted domain")
	}

	if _, err := m.DescribeDomain(context.Background(), "gone"); err == nil {
		t.Fatal("domain still there after Tick")
	}
}

func TestDomainsAreImmediateByDefault(t *testing.T) {
	m := newMock(t)

	if st := createDomain(t, m, "fast"); st.Processing || st.Endpoint == "" {
		t.Fatalf("create = %+v, want Active", st)
	}

	if _, err := m.DeleteDomain(context.Background(), "fast"); err != nil {
		t.Fatal(err)
	}

	_, err := m.DescribeDomain(context.Background(), "fast")
	wantException(t, err, driver.ExResourceNotFound)
}

func TestIndexOperationsShareTheDataPlane(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()
	createDomain(t, m, "dom")

	schema := map[string]json.RawMessage{"mappings": json.RawMessage(`{"properties":{"a":{"type":"text"}}}`)}

	out, err := m.CreateIndex(ctx, "dom", "books", schema)
	if err != nil || string(out["Status"]) != `"CREATED"` {
		t.Fatalf("CreateIndex = %s, %v", out, err)
	}

	c, err := m.Cluster(ctx, "dom")
	if err != nil || !c.IndexExists("books") {
		t.Fatalf("the data plane does not see the index: %v", err)
	}

	if _, err := c.IndexDocument("books", "1", []byte(`{"a":"x"}`), searchengine.WriteOptions{}); err != nil {
		t.Fatal(err)
	}

	_, err = m.CreateIndex(ctx, "dom", "books", schema)
	wantException(t, err, driver.ExResourceAlreadyExists)
	_, err = m.CreateIndex(ctx, "dom", "Bad*", schema)
	wantException(t, err, driver.ExValidation)
	_, err = m.CreateIndex(ctx, "dom", "x", nil)
	wantException(t, err, driver.ExValidation)

	update := map[string]json.RawMessage{"mappings": json.RawMessage(`{"properties":{"b":{"type":"long"}}}`)}
	if out, err = m.UpdateIndex(ctx, "dom", "books", update); err != nil || string(out["Status"]) != `"UPDATED"` {
		t.Fatalf("UpdateIndex = %s, %v", out, err)
	}

	_, err = m.UpdateIndex(ctx, "dom", "books", map[string]json.RawMessage{"settings": json.RawMessage(`{}`)})
	wantException(t, err, driver.ExValidation)
	_, err = m.UpdateIndex(ctx, "dom", "nope", update)
	wantException(t, err, driver.ExResourceNotFound)

	out, err = m.GetIndex(ctx, "dom", "books")
	if err != nil || !strings.Contains(string(out["IndexSchema"]), `"b":{"type":"long"}`) {
		t.Fatalf("GetIndex = %s, %v", out, err)
	}

	// A wildcard must not reach the engine as a pattern.
	_, err = m.DeleteIndex(ctx, "dom", "*")
	wantException(t, err, driver.ExValidation)

	if out, err = m.DeleteIndex(ctx, "dom", "books"); err != nil || string(out["Status"]) != `"DELETED"` {
		t.Fatalf("DeleteIndex = %s, %v", out, err)
	}

	_, err = m.GetIndex(ctx, "dom", "books")
	wantException(t, err, driver.ExResourceNotFound)
	_, err = m.GetIndex(ctx, "missing", "books")
	wantException(t, err, driver.ExResourceNotFound)
}

func TestDataPlaneVersions(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	if _, err := m.CreateDomain(ctx, driver.CreateDomainInput{DomainName: "old", EngineVersion: "Elasticsearch_6.8"}); err != nil {
		t.Fatal(err)
	}

	var e *searchengine.Error
	if _, err := m.Cluster(ctx, "old"); !errors.As(err, &e) || e.Status != 501 {
		t.Fatalf("Elasticsearch 6 = %v, want 501", err)
	}

	_, err := m.GetIndex(ctx, "old", "i")
	wantException(t, err, driver.ExValidation)
}

func sum(t *testing.T, cw *cloudwatch.Mock, metric string, at time.Time) (float64, bool) {
	t.Helper()

	res, err := cw.GetMetricData(context.Background(), mondriver.GetMetricInput{
		Namespace: "AWS/ES", MetricName: metric, Stat: "Sum", Period: 60,
		Dimensions: map[string]string{"DomainName": "dom", "ClientId": "123456789012"},
		StartTime:  at.Add(-time.Hour), EndTime: at.Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("GetMetricData(%s): %v", metric, err)
	}

	total := 0.0
	for _, v := range res.Values {
		total += v
	}

	return total, len(res.Values) > 0
}

func TestMetrics(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(clock), config.WithAccountID("123456789012"))
	m, cw := opensearch.New(opts), cloudwatch.New(opts)
	ctx := context.Background()

	createDomain(t, m, "dom")

	if m.Tick(clock.Now()) {
		t.Fatal("Tick published without a backend")
	}

	m.SetMonitoring(cw)

	c, err := m.Cluster(ctx, "dom")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := c.IndexDocument("i", "1", []byte(`{}`), searchengine.WriteOptions{}); err != nil {
		t.Fatal(err)
	}

	if !m.Tick(clock.Now()) || m.Tick(clock.Now().Add(10*time.Second)) {
		t.Fatal("cluster metrics are due once a minute")
	}

	m.RecordRequest(ctx, "dom", 201)
	m.RecordRequest(ctx, "dom", 404)

	// One data node cannot hold the replicas of the 5 default shards.
	for metric, want := range map[string]float64{
		"ClusterStatus.green": 0, "ClusterStatus.yellow": 1, "ClusterStatus.red": 0, "Shards.active": 5,
		"Shards.unassigned": 5, "Nodes": 1, "SearchableDocuments": 1, "ClusterIndexWritesBlocked": 0,
		"OpenSearchRequests": 2, "2xx": 1, "4xx": 1,
	} {
		if got, found := sum(t, cw, metric, clock.Now()); !found || got != want {
			t.Errorf("%s = %v (found %v), want %v", metric, got, found, want)
		}
	}

	if _, found := sum(t, cw, "5xx", clock.Now()); found {
		t.Error("5xx published with no such response")
	}

	h, err := m.DescribeDomainHealth(ctx, "dom")
	if err != nil || string(h["ClusterHealth"]) != `"Yellow"` || string(h["TotalShards"]) != `"10"` ||
		string(h["TotalUnAssignedShards"]) != `"5"` || string(h["MasterEligibleNodeCount"]) != `"1"` {
		t.Errorf("DescribeDomainHealth = %s, %v", h, err)
	}
}

func TestSnapshotKeepsIndexesAndWindows(t *testing.T) {
	src, clock := settling(t)
	ctx := context.Background()

	createDomain(t, src, "dom")
	clock.Advance(time.Minute)
	createDomain(t, src, "young")

	c, err := src.Cluster(ctx, "dom")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := c.IndexDocument("i", "1", []byte(`{"t":"hello"}`), searchengine.WriteOptions{}); err != nil {
		t.Fatal(err)
	}

	raw, err := src.Snapshot(ctx, false)
	if err != nil {
		t.Fatal(err)
	}

	dst := opensearch.New(config.NewOptions(config.WithClock(clock)))
	if err := dst.Restore(ctx, raw); err != nil {
		t.Fatal(err)
	}

	if c, err = dst.Cluster(ctx, "dom"); err != nil {
		t.Fatal(err)
	}

	if n, _, err := c.Count("i", []byte(`{"query":{"match":{"t":"hello"}}}`), searchengine.ResolveOptions{}); err != nil || n != 1 {
		t.Fatalf("documents after restore = %d, %v", n, err)
	}

	if st, err := dst.DescribeDomain(ctx, "young"); err != nil || st.DomainProcessingStatus != "Creating" {
		t.Fatalf("restored young domain = %+v, %v", st, err)
	}
}

func TestRestoreSnapshotWithoutCluster(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	old := `{"domains":{"dom":{"status":{"DomainName":"dom","EngineVersion":"OpenSearch_2.11","DomainProcessingStatus":"Active"},"config":{}}}}`
	if err := m.Restore(ctx, json.RawMessage(old)); err != nil {
		t.Fatal(err)
	}

	if _, err := m.CreateIndex(ctx, "dom", "i", map[string]json.RawMessage{}); err != nil {
		t.Fatalf("CreateIndex after restoring an old snapshot: %v", err)
	}
}

func TestDomainRaces(t *testing.T) {
	m := newMock(t)
	m.SetMonitoring(cloudwatch.New(config.NewOptions()))

	ctx := context.Background()

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 50 {
				_, _ = m.CreateDomain(ctx, driver.CreateDomainInput{DomainName: "race", Tags: map[string]string{"a": "b"}})
				_, _ = m.CreateIndex(ctx, "race", "i", map[string]json.RawMessage{})
				_ = m.AddTags(ctx, "arn:aws:es:us-east-1:123456789012:domain/race", map[string]string{"c": "d"})
				_, _ = m.Snapshot(ctx, false)
				m.Tick(time.Now())
				_, _ = m.DeleteDomain(ctx, "race")
			}
		})
	}

	wg.Wait()
}
