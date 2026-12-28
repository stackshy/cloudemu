package persist_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	adminpb "cloud.google.com/go/bigtable/admin/apiv2/adminpb"
	"cloud.google.com/go/longrunning/autogen/longrunningpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	"github.com/stackshy/cloudemu/v2/providers/aws"
	"github.com/stackshy/cloudemu/v2/providers/azure"
	"github.com/stackshy/cloudemu/v2/providers/gcp"
	"github.com/stackshy/cloudemu/v2/providers/oci"
	ocicompute "github.com/stackshy/cloudemu/v2/providers/oci/compute"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	cgrpc "github.com/stackshy/cloudemu/v2/server/grpc"
	"github.com/stackshy/cloudemu/v2/server/grpc/bigtableadmin"
	btdriver "github.com/stackshy/cloudemu/v2/services/bigtable/driver"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	crdriver "github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
	dsdriver "github.com/stackshy/cloudemu/v2/services/datastream/driver"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	insightsdriver "github.com/stackshy/cloudemu/v2/services/insights/driver"
	aidriver "github.com/stackshy/cloudemu/v2/services/insightscomponents/driver"
	kmsdriver "github.com/stackshy/cloudemu/v2/services/kms/driver"
	kustodriver "github.com/stackshy/cloudemu/v2/services/kusto/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	spdriver "github.com/stackshy/cloudemu/v2/services/spanner/driver"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
	tsdriver "github.com/stackshy/cloudemu/v2/services/tablestorage/driver"
)

// wireCall is one request against an in-process wire server.
type wireCall struct {
	method, path, body string
}

func doWire(t *testing.T, h http.Handler, c wireCall) (int, string) {
	t.Helper()

	var body io.Reader
	if c.body != "" {
		body = strings.NewReader(c.body)
	}

	req := httptest.NewRequestWithContext(context.Background(), c.method, c.path, body)
	req.Header.Set("Content-Type", "application/json")

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	return rec.Code, rec.Body.String()
}

// roundTrip writes services to a bundle and restores that into
// dst, the way serve --persist does across a restart.
func roundTrip(t *testing.T, cloud string, src, dst persist.Services) {
	t.Helper()

	roundTripWith(t, cloud, src, dst, persist.Options{})
}

// roundTripWith is roundTrip with explicit export options.
func roundTripWith(t *testing.T, cloud string, src, dst persist.Services, opts persist.Options) {
	t.Helper()

	ctx := context.Background()

	snap, err := persisttest.Export(ctx, map[string]persist.Services{cloud: src}, opts)
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	if err := persisttest.Restore(ctx, snap, map[string]persist.Services{cloud: dst}); err != nil {
		t.Fatalf("restore: %v", err)
	}
}

// assertSameReads issues each GET against both servers and requires identical
// 200 bodies.
func assertSameReads(t *testing.T, before, after http.Handler, paths []string) {
	t.Helper()

	for _, p := range paths {
		wantCode, want := doWire(t, before, wireCall{method: http.MethodGet, path: p})
		if wantCode != http.StatusOK {
			t.Fatalf("GET %s before restore = %d %s", p, wantCode, want)
		}

		gotCode, got := doWire(t, after, wireCall{method: http.MethodGet, path: p})
		if gotCode != wantCode || got != want {
			t.Errorf("GET %s after restore = %d %s, want %d %s", p, gotCode, got, wantCode, want)
		}
	}
}

func mustWire(t *testing.T, h http.Handler, calls []wireCall) {
	t.Helper()

	for _, c := range calls {
		if code, body := doWire(t, h, c); code >= http.StatusBadRequest {
			t.Fatalf("%s %s = %d %s", c.method, c.path, code, body)
		}
	}
}

// TestPubSubHandlerStateSurvivesRestore covers GPS-N1: a restart used to drop
// the subscriptions, their config and the Pub/Sub snapshots, and Terraform
// recreated the subscriptions. The provider holds them, so a restored one has
// them without a server. Both orders of restore and server are covered too:
// restore into a running server (serve --persist) and a server attached after
// the restore.
func TestPubSubHandlerStateSurvivesRestore(t *testing.T) {
	const base = "/v1/projects/p1/"

	src := cloudemu.NewGCP(config.WithGCPProjects("p1"))
	srcSrv := gcpserver.NewFromProvider(src)

	mustWire(t, srcSrv, []wireCall{
		{http.MethodPut, base + "topics/t1-id", `{"labels":{"env":"dev"}}`},
		{http.MethodPatch, base + "topics/t1-id", `{"topic":{"labels":{"env":"prod"}},"updateMask":"labels"}`},
		{http.MethodPut, base + "subscriptions/s1-id", `{"topic":"projects/p1/topics/t1-id","ackDeadlineSeconds":42,` +
			`"labels":{"team":"a"},"filter":"attributes.k = \"v\"",` +
			`"pushConfig":{"pushEndpoint":"https://example.com/push"}}`},
		{http.MethodPut, base + "subscriptions/s2-id", `{"topic":"projects/p1/topics/t1-id"}`},
		{http.MethodPut, base + "snapshots/snap1", `{"subscription":"projects/p1/subscriptions/s2-id","labels":{"x":"y"}}`},
		{http.MethodPost, base + "topics/t1-id:publish", `{"messages":[{"data":"aGk=","attributes":{"k":"v"}}]}`},
	})

	t.Run("provider without a server", func(t *testing.T) {
		dst := cloudemu.NewGCP()
		roundTrip(t, "gcp", snapServices(t, src), snapServices(t, dst))

		want, got := pubSubState(t, src), pubSubState(t, dst)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("state after restore = %+v, want %+v", got, want)
		}

		msgs, err := dst.PubSub.Pull(scope.WithProject(context.Background(), "p1"), "s2-id", 5)
		if err != nil || len(msgs) != 1 || msgs[0].Message.Data != "hi" {
			t.Fatalf("pull after restore = %+v, %v, want the published message", msgs, err)
		}
	})

	reads := []string{
		base + "topics/t1-id", base + "subscriptions/s1-id", base + "subscriptions/s2-id",
		base + "subscriptions", base + "snapshots/snap1",
	}

	t.Run("server before restore", func(t *testing.T) {
		dst := cloudemu.NewGCP(config.WithGCPProjects("p1"))
		dstSrv := gcpserver.NewFromProvider(dst)
		roundTrip(t, "gcp", snapServices(t, src), snapServices(t, dst))
		assertSameReads(t, srcSrv, dstSrv, reads)

		// The published message survives too, so s2 still pulls it.
		code, body := doWire(t, dstSrv, wireCall{http.MethodPost, base + "subscriptions/s2-id:pull", `{"maxMessages":5}`})
		if code != http.StatusOK || !strings.Contains(body, `"data":"aGk="`) {
			t.Fatalf("pull after restore = %d %s, want the published message", code, body)
		}
	})

	t.Run("server after restore", func(t *testing.T) {
		dst := cloudemu.NewGCP(config.WithGCPProjects("p1"))
		roundTrip(t, "gcp", snapServices(t, src), snapServices(t, dst))
		assertSameReads(t, srcSrv, gcpserver.NewFromProvider(dst), reads)
	})
}

// pubSubState reads the topics, subscriptions and snapshots of project p1 from
// the provider.
func pubSubState(t *testing.T, p *gcp.Provider) []any {
	t.Helper()

	ctx := scope.WithProject(context.Background(), "p1")

	topics, err := p.PubSub.ListTopics(ctx)
	if err != nil {
		t.Fatal(err)
	}

	subs, err := p.PubSub.ListSubscriptions(ctx)
	if err != nil {
		t.Fatal(err)
	}

	snaps, err := p.PubSub.ListSnapshots(ctx)
	if err != nil {
		t.Fatal(err)
	}

	if len(topics) != 1 || len(subs) != 2 || len(snaps) != 1 {
		t.Fatalf("read %d topics, %d subscriptions and %d snapshots, want 1, 2 and 1", len(topics), len(subs), len(snaps))
	}

	return []any{topics, subs, snaps}
}

// TestAzureHandlerStateSurvivesRestore covers AZOBS-N5 and the tags/locks
// handler maps: Application Insights components (with billing features),
// management locks and tags-at-scope used to live only in the wire handlers.
// The restored provider has them before any server is built on it.
// Resource groups are not persisted yet, so the test recreates the group on the
// restored server before reading.
func TestAzureHandlerStateSurvivesRestore(t *testing.T) {
	const (
		subID  = "00000000-0000-0000-0000-0000000000ab"
		sub    = "/subscriptions/" + subID
		rg     = sub + "/resourceGroups/rg1"
		comp   = rg + "/providers/Microsoft.Insights/components/ai1"
		lock   = rg + "/providers/Microsoft.Authorization/locks/lk1"
		tagsAt = sub + "/providers/Microsoft.Resources/tags/default"
		// Newer than any known version: every resource type takes it.
		apiVer = "?api-version=2099-01-01"
	)

	putRG := wireCall{http.MethodPut, rg + apiVer, `{"location":"eastus"}`}

	src := cloudemu.NewAzure(config.WithAzureSubscriptions("00000000-0000-0000-0000-0000000000ab"))
	srcSrv := azureserver.NewFromProvider(src)

	mustWire(t, srcSrv, []wireCall{
		putRG,
		{http.MethodPut, comp + apiVer, `{"location":"eastus","kind":"web","tags":{"a":"b"},` +
			`"properties":{"Application_Type":"web","RetentionInDays":30}}`},
		{http.MethodPut, comp + "/currentbillingfeatures" + apiVer,
			`{"CurrentBillingFeatures":["Basic"],"DataVolumeCap":{"Cap":5}}`},
		{http.MethodPut, lock + apiVer, `{"properties":{"level":"CanNotDelete","notes":"keep"}}`},
		{http.MethodPut, tagsAt + apiVer, `{"properties":{"tags":{"cost":"42"}}}`},
	})

	dst := cloudemu.NewAzure()
	roundTrip(t, "azure", snapServices(t, src), snapServices(t, dst))

	ref := aidriver.ComponentRef{Subscription: subID, ResourceGroup: "rg1", Name: "ai1"}

	assertProviderReads(t, src, dst, map[string]providerRead{
		"component": func(ctx context.Context, p *azure.Provider) (any, error) { return p.AppInsights.GetComponent(ctx, ref) },
		"billing features": func(ctx context.Context, p *azure.Provider) (any, error) {
			return p.AppInsights.GetBillingFeatures(ctx, ref)
		},
		"lock": func(ctx context.Context, p *azure.Provider) (any, error) {
			return p.ManagementLocks.GetLock(ctx, rg, "lk1")
		},
	})

	dstSrv := azureserver.NewFromProvider(dst)
	mustWire(t, dstSrv, []wireCall{putRG})

	assertSameReads(t, srcSrv, dstSrv, []string{
		comp + apiVer, comp + "/currentbillingfeatures" + apiVer, rg + "/providers/Microsoft.Insights/components" + apiVer,
		lock + apiVer, tagsAt + apiVer,
	})

	// The restored lock still protects its group.
	if code, body := doWire(t, dstSrv, wireCall{method: http.MethodDelete, path: rg + apiVer}); code != http.StatusConflict {
		t.Fatalf("DELETE locked group after restore = %d %s, want 409 ScopeLocked", code, body)
	}
}

// TestAzureDeploymentSurvivesRestore covers the ARM deployments store: a
// deployment's outputs, operations and template used to live nowhere durable.
func TestAzureDeploymentSurvivesRestore(t *testing.T) {
	const (
		rg     = "/subscriptions/00000000-0000-0000-0000-0000000000ac/resourceGroups/rg1"
		dep    = rg + "/providers/Microsoft.Resources/deployments/d1"
		apiVer = "?api-version=2021-04-01"
		body   = `{"properties":{"mode":"Incremental","template":{"$schema":"s","contentVersion":"1.0.0.0",` +
			`"resources":[],"outputs":{"greeting":{"type":"string","value":"hello"}}}}}`
	)

	putRG := wireCall{http.MethodPut, rg + apiVer, `{"location":"eastus"}`}

	src := cloudemu.NewAzure(config.WithAzureSubscriptions("00000000-0000-0000-0000-0000000000ac"))
	srcSrv := azureserver.NewFromProvider(src)

	mustWire(t, srcSrv, []wireCall{putRG, {http.MethodPut, dep + apiVer, body}})

	dst := cloudemu.NewAzure()
	dstSrv := azureserver.NewFromProvider(dst)
	roundTrip(t, "azure", snapServices(t, src), snapServices(t, dst))
	mustWire(t, dstSrv, []wireCall{putRG})

	code, got := doWire(t, dstSrv, wireCall{method: http.MethodGet, path: dep + apiVer})
	if code != http.StatusOK || !strings.Contains(got, `"greeting"`) || !strings.Contains(got, `"hello"`) {
		t.Fatalf("GET deployment after restore = %d %s, want its outputs", code, got)
	}

	if code, got = doWire(t, dstSrv, wireCall{method: http.MethodPost, path: dep + "/exportTemplate" + apiVer}); code != http.StatusOK ||
		!strings.Contains(got, `"contentVersion"`) {
		t.Fatalf("exportTemplate after restore = %d %s", code, got)
	}
}

// TestAzureDeploymentSnapshotHoldsNoSecureParameter checks that a securestring
// parameter's value is not written to a snapshot.
func TestAzureDeploymentSnapshotHoldsNoSecureParameter(t *testing.T) {
	const (
		rg     = "/subscriptions/00000000-0000-0000-0000-0000000000ad/resourceGroups/rg1"
		dep    = rg + "/providers/Microsoft.Resources/deployments/d1"
		apiVer = "?api-version=2021-04-01"
		secret = "s3cr3t-value-xyz"
		body   = `{"properties":{"mode":"Incremental","parameters":{"pw":{"value":"` + secret + `"}},` +
			`"template":{"$schema":"s","contentVersion":"1.0.0.0","parameters":{"pw":{"type":"securestring"}},"resources":[]}}}`
	)

	src := cloudemu.NewAzure(config.WithAzureSubscriptions("00000000-0000-0000-0000-0000000000ad"))
	srcSrv := azureserver.NewFromProvider(src)

	mustWire(t, srcSrv, []wireCall{
		{http.MethodPut, rg + apiVer, `{"location":"eastus"}`},
		{http.MethodPut, dep + apiVer, body},
	})

	snap, err := persisttest.Export(context.Background(), map[string]persist.Services{"azure": snapServices(t, src)}, persist.Options{})
	if err != nil {
		t.Fatal(err)
	}

	if bytes.Contains(snap, []byte(secret)) {
		t.Fatalf("snapshot contains the securestring parameter value")
	}

	if code, got := doWire(t, srcSrv, wireCall{method: http.MethodGet, path: dep + apiVer}); code != http.StatusOK || strings.Contains(got, secret) {
		t.Fatalf("GET deployment = %d %s, want no secret", code, got)
	}
}

// TestAzureDriverlessHandlerStateSurvivesRestore covers the state that wire
// handlers used to keep with no driver behind them: Kusto clusters and
// databases, diagnostic settings, Event Grid system topics, domains and
// scope-bound event subscriptions, and Azure Monitor action groups. It is read
// from the restored provider and over the wire, from a server that existed
// before the restore and from one built afterwards.
func TestAzureDriverlessHandlerStateSurvivesRestore(t *testing.T) {
	const (
		subID = "00000000-0000-0000-0000-0000000000ae"
		sub   = "/subscriptions/" + subID
		rg    = sub + "/resourceGroups/rg1"
		// Newer than any known version: every resource type takes it.
		apiVer = "?api-version=2099-01-01"
		prov   = rg + "/providers/"
		diag   = prov + "Microsoft.Storage/storageAccounts/sa1/providers/microsoft.insights/diagnosticSettings/ds1"
	)

	reads := []string{
		prov + "Microsoft.Kusto/clusters/kc1" + apiVer,
		prov + "Microsoft.Kusto/clusters/kc1/databases/db1" + apiVer,
		diag + apiVer,
		prov + "Microsoft.EventGrid/systemTopics/st1" + apiVer,
		prov + "Microsoft.EventGrid/domains/dom1" + apiVer,
		prov + "Microsoft.Insights/actionGroups/ag1" + apiVer,
		sub + "/providers/Microsoft.EventGrid/eventSubscriptions/scoped1" + apiVer,
	}

	putRG := wireCall{http.MethodPut, rg + apiVer, `{"location":"eastus"}`}

	src := cloudemu.NewAzure(config.WithAzureSubscriptions("00000000-0000-0000-0000-0000000000ae"))
	srcSrv := azureserver.NewFromProvider(src)

	mustWire(t, srcSrv, []wireCall{
		putRG,
		{http.MethodPut, prov + "Microsoft.Kusto/clusters/kc1" + apiVer,
			`{"location":"eastus","sku":{"name":"Dev(No SLA)_Standard_E2a_v4","tier":"Basic","capacity":1},"tags":{"a":"b"}}`},
		{http.MethodPut, prov + "Microsoft.Kusto/clusters/kc1/databases/db1" + apiVer,
			`{"location":"eastus","kind":"ReadWrite","properties":{"softDeletePeriod":"P7D"}}`},
		{http.MethodPut, prov + "Microsoft.Storage/storageAccounts/sa1" + apiVer,
			`{"location":"eastus","kind":"StorageV2","sku":{"name":"Standard_LRS"}}`},
		{http.MethodPut, diag + apiVer, `{"properties":{"marketplacePartnerId":"` + rg + `/providers/Microsoft.Datadog/monitors/dd1",` +
			`"metrics":[{"category":"Transaction","enabled":true}]}}`},
		{http.MethodPut, prov + "Microsoft.EventGrid/systemTopics/st1" + apiVer,
			`{"location":"global","properties":{"source":"` + rg + `","topicType":"Microsoft.Resources.ResourceGroups"}}`},
		{http.MethodPut, prov + "Microsoft.EventGrid/domains/dom1" + apiVer, `{"location":"eastus"}`},
		{http.MethodPut, prov + "Microsoft.Insights/actionGroups/ag1" + apiVer,
			`{"location":"global","properties":{"groupShortName":"ag","enabled":true}}`},
		{http.MethodPut, sub + "/providers/Microsoft.EventGrid/eventSubscriptions/scoped1" + apiVer,
			`{"properties":{"destination":{"endpointType":"WebHook","properties":{"endpointUrl":"https://example.com/h"}}}}`},
	})

	for _, p := range reads {
		if code, body := doWire(t, srcSrv, wireCall{method: http.MethodGet, path: p}); code != http.StatusOK {
			t.Fatalf("GET %s before restore = %d %s", p, code, body)
		}
	}

	t.Run("provider", func(t *testing.T) {
		dst := cloudemu.NewAzure()
		roundTrip(t, "azure", snapServices(t, src), snapServices(t, dst))
		assertProviderReads(t, src, dst, driverlessReads(subID, "rg1"))
	})

	t.Run("server before restore", func(t *testing.T) {
		dst := cloudemu.NewAzure()
		dstSrv := azureserver.NewFromProvider(dst)
		roundTrip(t, "azure", snapServices(t, src), snapServices(t, dst))
		mustWire(t, dstSrv, []wireCall{putRG})
		assertSameReads(t, srcSrv, dstSrv, reads)
	})

	t.Run("server after restore", func(t *testing.T) {
		dst := cloudemu.NewAzure()
		roundTrip(t, "azure", snapServices(t, src), snapServices(t, dst))

		dstSrv := azureserver.NewFromProvider(dst)
		mustWire(t, dstSrv, []wireCall{putRG})
		assertSameReads(t, srcSrv, dstSrv, reads)
	})
}

// providerRead reads one resource straight from a provider.
type providerRead func(ctx context.Context, p *azure.Provider) (any, error)

// assertProviderReads checks that dst answers every read as src does, without a
// server in between. The answers are compared as JSON: a number in an untyped
// property map is an int before a restore and a float64 after it.
func assertProviderReads(t *testing.T, src, dst *azure.Provider, reads map[string]providerRead) {
	t.Helper()

	for name, read := range reads {
		want, err := read(t.Context(), src)
		if err != nil {
			t.Fatalf("%s before restore: %v", name, err)
		}

		got, err := read(t.Context(), dst)
		if err != nil {
			t.Errorf("%s after restore: %v", name, err)
			continue
		}

		if g, w := asJSON(t, got), asJSON(t, want); g != w {
			t.Errorf("%s after restore = %s, want %s", name, g, w)
		}
	}
}

func asJSON(t *testing.T, v any) string {
	t.Helper()

	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}

	return string(raw)
}

// driverlessReads reads the resources TestAzureDriverlessHandlerStateSurvivesRestore
// creates in the group rg of the subscription sub.
func driverlessReads(sub, rg string) map[string]providerRead {
	var (
		cluster = kustodriver.ClusterRef{Subscription: sub, ResourceGroup: rg, Name: "kc1"}
		account = "/subscriptions/" + sub + "/resourceGroups/" + rg + "/providers/Microsoft.Storage/storageAccounts/sa1"
		group   = insightsdriver.ResourceRef{Subscription: sub, ResourceGroup: rg, Type: "actionGroups", Name: "ag1"}
	)

	return map[string]providerRead{
		"cluster": func(ctx context.Context, p *azure.Provider) (any, error) { return p.Kusto.GetCluster(ctx, cluster) },
		"database": func(ctx context.Context, p *azure.Provider) (any, error) {
			return p.Kusto.GetDatabase(ctx, cluster, "db1")
		},
		"diagnostic setting": func(ctx context.Context, p *azure.Provider) (any, error) {
			return p.Insights.GetDiagnosticSetting(ctx, account, "ds1")
		},
		"action group": func(ctx context.Context, p *azure.Provider) (any, error) { return p.Insights.GetResource(ctx, group) },
		"system topic": func(ctx context.Context, p *azure.Provider) (any, error) {
			return p.EventGrid.GetSystemTopic(ctx, ebdriver.EventGridRef{Subscription: sub, ResourceGroup: rg, Name: "st1"})
		},
		"domain": func(ctx context.Context, p *azure.Provider) (any, error) {
			return p.EventGrid.GetDomain(ctx, ebdriver.EventGridRef{Subscription: sub, ResourceGroup: rg, Name: "dom1"})
		},
		"scoped subscription": func(ctx context.Context, p *azure.Provider) (any, error) {
			return p.EventGrid.GetScopedSubscription(ctx, "/subscriptions/"+sub, "scoped1")
		},
	}
}

// TestAzureOperationPollSurvivesRestore: an operation issued before a snapshot
// still polls after the restore, from its record in the provider.
func TestAzureOperationPollSurvivesRestore(t *testing.T) {
	const (
		rg     = "/subscriptions/00000000-0000-0000-0000-0000000000af/resourceGroups/rg1"
		apiVer = "?api-version=2021-04-01"
	)

	src := cloudemu.NewAzure(config.WithAzureSubscriptions("00000000-0000-0000-0000-0000000000af"))
	srcSrv := azureserver.NewFromProvider(src)
	mustWire(t, srcSrv, []wireCall{{http.MethodPut, rg + apiVer, `{"location":"eastus"}`}})

	req := httptest.NewRequestWithContext(context.Background(), http.MethodDelete, rg+apiVer, nil)
	rec := httptest.NewRecorder()
	srcSrv.ServeHTTP(rec, req)

	loc := rec.Header().Get("Location")
	if rec.Code != http.StatusAccepted || loc == "" {
		t.Fatalf("DELETE = %d, Location %q", rec.Code, loc)
	}

	poll, err := url.Parse(loc)
	if err != nil {
		t.Fatal(err)
	}

	path := poll.RequestURI()

	for _, order := range []string{"server before restore", "server after restore"} {
		dst := cloudemu.NewAzure()

		var dstSrv http.Handler
		if order == "server before restore" {
			dstSrv = azureserver.NewFromProvider(dst)
		}

		roundTrip(t, "azure", snapServices(t, src), snapServices(t, dst))

		if dstSrv == nil {
			dstSrv = azureserver.NewFromProvider(dst)
		}

		if op, err := dst.Operations.GetOperation(t.Context(), poll.Path); err != nil || op.Err != nil {
			t.Errorf("%s: record %s = %+v, %v", order, poll.Path, op, err)
		}

		if code, body := doWire(t, dstSrv, wireCall{method: http.MethodGet, path: path}); code != http.StatusOK {
			t.Errorf("%s: poll %s = %d %s, want 200", order, path, code, body)
		}

		bogus := strings.Replace(path, "/operationresults/", "/operationresults/never-", 1)
		if code, _ := doWire(t, dstSrv, wireCall{method: http.MethodGet, path: bogus}); code != http.StatusNotFound {
			t.Errorf("%s: unknown poll = %d, want 404", order, code)
		}
	}
}

// TestServiceBusSurvivesRestore checks namespaces and their entities come back
// with the messages in their stores.
func TestServiceBusSurvivesRestore(t *testing.T) {
	const (
		rg = "/subscriptions/00000000-0000-0000-0000-0000000000ab/resourceGroups/rg1"
		ns = rg + "/providers/Microsoft.ServiceBus/namespaces/sbpersist"
		// Newer than any known version: every resource type takes it.
		apiVer = "?api-version=2099-01-01"
	)

	src := cloudemu.NewAzure(config.WithAzureSubscriptions("00000000-0000-0000-0000-0000000000ab"))
	srcSrv := azureserver.NewFromProvider(src)

	mustWire(t, srcSrv, []wireCall{
		{http.MethodPut, rg + apiVer, `{"location":"eastus"}`},
		{http.MethodPut, ns + apiVer, `{"location":"eastus","sku":{"name":"Standard"}}`},
		{http.MethodPut, ns + "/queues/q" + apiVer, `{"properties":{"maxDeliveryCount":4}}`},
		{http.MethodPut, ns + "/topics/t" + apiVer, `{}`},
		{http.MethodPut, ns + "/topics/t/subscriptions/s" + apiVer, `{}`},
		{http.MethodPost, "/sbpersist/q/messages", "kept"},
	})

	dst := cloudemu.NewAzure()
	dstSrv := azureserver.NewFromProvider(dst)
	roundTrip(t, "azure", snapServices(t, src), snapServices(t, dst))

	assertSameReads(t, srcSrv, dstSrv, []string{
		ns + apiVer, ns + "/queues/q" + apiVer, ns + "/topics/t/subscriptions/s" + apiVer,
	})

	code, body := doWire(t, dstSrv, wireCall{http.MethodDelete, "/sbpersist/q/messages/head", ""})
	if code != http.StatusOK || body != "kept" {
		t.Fatalf("receive after restore = %d %q, want the sent message", code, body)
	}
}

// TestAzureEventHubSynapseSurviveRestore covers A2: Event Hubs namespaces
// and Synapse workspaces, with their children and generated keys, are saved
// with the provider's snapshot, so a restore or a restart keeps them.
func TestAzureEventHubSynapseSurviveRestore(t *testing.T) {
	const (
		sub    = "/subscriptions/00000000-0000-0000-0000-0000000000ae"
		rg     = sub + "/resourceGroups/rg1"
		ns     = rg + "/providers/Microsoft.EventHub/namespaces/rtns"
		ws     = rg + "/providers/Microsoft.Synapse/workspaces/rtws"
		ehAPI  = "?api-version=2021-11-01"
		synAPI = "?api-version=2021-06-01"
	)

	putRG := wireCall{http.MethodPut, rg + "?api-version=2021-04-01", `{"location":"eastus"}`}

	src := cloudemu.NewAzure(config.WithAzureSubscriptions("00000000-0000-0000-0000-0000000000ae"))
	srcSrv := azureserver.NewFromProvider(src)

	mustWire(t, srcSrv, []wireCall{
		putRG,
		{http.MethodPut, ns + ehAPI, `{"location":"eastus","sku":{"name":"Standard","tier":"Standard","capacity":2}}`},
		{http.MethodPut, ns + "/eventhubs/hub" + ehAPI, `{"properties":{"partitionCount":3}}`},
		{http.MethodPut, ns + "/eventhubs/hub/consumergroups/cg" + ehAPI, `{"properties":{"userMetadata":"a"}}`},
		{http.MethodPut, ns + "/authorizationRules/send" + ehAPI, `{"properties":{"rights":["Send"]}}`},
		{http.MethodPut, ws + synAPI, `{"location":"eastus","properties":{"sqlAdministratorLogin":"admin"}}`},
		{http.MethodPut, ws + "/sqlPools/dw" + synAPI, `{"location":"eastus","sku":{"name":"DW100c"}}`},
		{http.MethodPost, ws + "/sqlPools/dw/pause" + synAPI, ``},
		{http.MethodPut, ws + "/bigDataPools/spark" + synAPI, `{"location":"eastus","properties":{"nodeCount":3}}`},
		{http.MethodPut, ws + "/integrationRuntimes/ir" + synAPI, `{"properties":{"type":"Managed"}}`},
		{http.MethodPut, ws + "/firewallRules/fw" + synAPI, `{"properties":{"startIpAddress":"10.0.0.1","endIpAddress":"10.0.0.2"}}`},
	})

	dst := cloudemu.NewAzure()
	dstSrv := azureserver.NewFromProvider(dst)
	roundTrip(t, "azure", snapServices(t, src), snapServices(t, dst))
	mustWire(t, dstSrv, []wireCall{putRG})

	assertSameReads(t, srcSrv, dstSrv, []string{
		ns + ehAPI, ns + "/eventhubs/hub" + ehAPI, ns + "/eventhubs/hub/consumergroups/cg" + ehAPI,
		ns + "/authorizationRules/send" + ehAPI,
		ws + synAPI, ws + "/sqlPools/dw" + synAPI, ws + "/bigDataPools/spark" + synAPI, ws + "/integrationRuntimes/ir" + synAPI,
		ws + "/firewallRules/fw" + synAPI,
	})

	keys := wireCall{method: http.MethodPost, path: ns + "/authorizationRules/send/listKeys" + ehAPI}

	wantCode, want := doWire(t, srcSrv, keys)
	if gotCode, got := doWire(t, dstSrv, keys); wantCode != http.StatusOK || gotCode != wantCode || got != want {
		t.Fatalf("listKeys after restore = %d %s, want %d %s", gotCode, got, wantCode, want)
	}
}

// TestAzureDatabricksDataPlaneSurvivesRestore covers A2: the Databricks
// workspace data plane (secrets, tokens, git credentials, repos, DBFS,
// workspace files, SQL warehouses, pipelines, serving endpoints, Unity
// Catalog and SCIM) is saved with the provider's snapshot.
func TestAzureDatabricksDataPlaneSurvivesRestore(t *testing.T) {
	const (
		api  = "/api/2.0/"
		uc   = "/api/2.1/unity-catalog/"
		scim = api + "preview/scim/v2/"
	)

	src := cloudemu.NewAzure()
	srcSrv := azureserver.NewFromProvider(src)

	mustWire(t, srcSrv, []wireCall{
		{http.MethodPost, api + "secrets/scopes/create", `{"scope":"s"}`},
		{http.MethodPost, api + "secrets/put", `{"scope":"s","key":"k","string_value":"v"}`},
		{http.MethodPost, api + "token/create", `{"comment":"c"}`},
		{http.MethodPost, api + "git-credentials", `{"git_provider":"gitHub","git_username":"octocat"}`},
		{http.MethodPost, api + "repos", `{"url":"https://github.com/example/demo.git","provider":"gitHub","path":"/Repos/a/demo"}`},
		{http.MethodPost, api + "dbfs/mkdirs", `{"path":"/d"}`},
		{http.MethodPost, api + "dbfs/put", `{"path":"/d/f","contents":"Ym9keQ==","overwrite":true}`},
		{http.MethodPost, api + "workspace/mkdirs", `{"path":"/Users/a"}`},
		{http.MethodPost, api + "sql/warehouses", `{"name":"wh","cluster_size":"Small"}`},
		{http.MethodPost, api + "pipelines", `{"name":"p"}`},
		{http.MethodPost, api + "serving-endpoints", `{"name":"ep","config":{"served_entities":[{"name":"m","entity_name":"x","entity_version":"1"}]}}`},
		{http.MethodPost, uc + "catalogs", `{"name":"c"}`},
		{http.MethodPost, uc + "metastores", `{"name":"m","region":"eastus"}`},
		{http.MethodPost, scim + "Users", `{"userName":"alice@example.com"}`},
	})

	dst := cloudemu.NewAzure()
	dstSrv := azureserver.NewFromProvider(dst)
	// With file bytes, as serve --persist saves by default; a metadata-only save
	// keeps the DBFS paths and drops their bytes.
	roundTripWith(t, "azure", snapServices(t, src), snapServices(t, dst), persist.Options{IncludeBodies: true})

	assertSameReads(t, srcSrv, dstSrv, []string{
		api + "secrets/list?scope=s", api + "secrets/get?scope=s&key=k", api + "token/list", api + "git-credentials/1",
		api + "repos/1", api + "dbfs/get-status?path=/d/f", api + "dbfs/read?path=/d/f", api + "workspace/get-status?path=/Users/a",
		api + "sql/warehouses/1", api + "pipelines", api + "serving-endpoints/ep", uc + "catalogs/c",
		uc + "metastores", scim + "Users/1",
	})
}

// TestLibraryStateRoundTrip is the typed-library leg of the state round trip.
// Each row writes through the typed API of a fresh cloudemu.New<Cloud>()
// factory, carries the state through persist (export with object bodies, as
// serve --persist does by default, then JSON, then restore into a second fresh
// factory) and reads it back there. The same read runs on the source first, so
// a failure after the round trip is the round trip's. Rows use the names of the
// serve rows in cmd/cloudemu; a row that fails today carries its open issue in
// a servetest.Gap.
func TestLibraryStateRoundTrip(t *testing.T) {
	for _, row := range libraryRows() {
		t.Run(row.name, func(t *testing.T) { row.run(t, row) })
	}
}

// libraryRow is one TestLibraryStateRoundTrip row.
type libraryRow struct {
	name string
	gap  *servetest.Gap // the read on the restored factory
	run  func(t *testing.T, row libraryRow)
}

func libraryRows() []libraryRow {
	return []libraryRow{
		{
			name: "azure/tablestorage/table+entity",
			run:  azureLeg(tableEntityWrite),
		},
		{
			name: "azure/monitor/activity-log",
			run:  azureLeg(activityLogWrite),
		},
		{
			name: "oci/compute/iscsi-attachment",
			run:  ociLeg(iscsiWrite),
		},
		{
			name: "aws/dynamodb/transact-token",
			run:  awsLeg(transactTokenWrite),
		},
		{
			name: "aws/s3/multipart-upload",
			run:  awsLeg(multipartWrite(func(p *aws.Provider) storagedriver.Bucket { return p.S3 })),
		},
		{
			name: "azure/blob/staged-blocks",
			run:  azureLeg(stagedBlocksWrite),
		},
		{
			name: "gcp/gcs/xml-multipart",
			run:  gcpLeg(multipartWrite(func(p *gcp.Provider) storagedriver.Bucket { return p.GCS })),
		},
		{
			name: "oci/objectstorage/multipart",
			run:  ociLeg(multipartWrite(func(p *oci.Provider) storagedriver.Bucket { return p.ObjectStorage })),
		},
		{
			name: "aws/ecr/layer-upload",
			run:  awsLeg(ecrLayerWrite),
		},
		{
			name: "aws/kms/import-token",
			run:  awsLeg(kmsImportWrite),
		},
		{name: "gcp/operation/datastream", run: gcpLeg(datastreamOpWrite)},
		{name: "gcp/operation/spanner", run: gcpLeg(spannerOpWrite)},
		{name: "gcp/operation/bigtable-grpc", run: gcpLeg(bigtableOpWrite)},
	}
}

// libraryFactory is a provider a cloudemu.New<Cloud> call returns.
type libraryFactory interface {
	SnapshotServices() (snapshot.Services, error)
}

// libraryRead reads on one factory what a row wrote on the source.
type libraryRead[P libraryFactory] func(t *testing.T, p P) error

// libraryWrite writes through the source's typed API and returns the read.
type libraryWrite[P libraryFactory] func(t *testing.T, src P) (libraryRead[P], error)

func awsLeg(w libraryWrite[*aws.Provider]) func(*testing.T, libraryRow) {
	return libraryLeg("aws", cloudemu.NewAWS, w)
}

func azureLeg(w libraryWrite[*azure.Provider]) func(*testing.T, libraryRow) {
	return libraryLeg("azure", cloudemu.NewAzure, w)
}

func gcpLeg(w libraryWrite[*gcp.Provider]) func(*testing.T, libraryRow) {
	return libraryLeg("gcp", func(opts ...config.Option) *gcp.Provider {
		return cloudemu.NewGCP(append(opts, config.WithGCPProjects(libProject))...)
	}, w)
}

func ociLeg(w libraryWrite[*oci.Provider]) func(*testing.T, libraryRow) {
	return libraryLeg("oci", cloudemu.NewOCI, w)
}

// libraryLeg runs one row: write on a fresh factory, carry its state into a
// second fresh factory, read on the source (the control), read on the copy.
func libraryLeg[P libraryFactory](
	cloud string, newFactory func(...config.Option) P, write libraryWrite[P],
) func(*testing.T, libraryRow) {
	return func(t *testing.T, row libraryRow) {
		src := newFactory()

		read, err := write(t, src)
		if err != nil {
			t.Fatalf("write: %v", err)
		}

		dst := newFactory()
		roundTripWith(t, cloud, snapServices(t, src), snapServices(t, dst), persist.Options{IncludeBodies: true})

		if err := read(t, src); err != nil {
			t.Fatalf("read on the source: %v", err)
		}

		servetest.Expect(t, row.gap, "read after the round trip", func() error { return read(t, dst) })
	}
}

// tableEntityWrite inserts a Table Storage entity; the read gets it back with
// the same properties and ETag.
func tableEntityWrite(t *testing.T, src *azure.Provider) (libraryRead[*azure.Provider], error) {
	const table, pk, rk = "libtable", "p1", "r1"

	if err := src.TableStorage.CreateTable(t.Context(), table); err != nil {
		return nil, err
	}

	etag, err := src.TableStorage.InsertEntity(t.Context(), table, pk, rk, tsdriver.Entity{"color": "blue"})
	if err != nil {
		return nil, err
	}

	return func(t *testing.T, p *azure.Provider) error {
		got, err := p.TableStorage.GetEntity(t.Context(), table, pk, rk)
		if err != nil {
			return err
		}

		if got["color"] != "blue" || got["odata.etag"] != etag {
			return fmt.Errorf("entity = %v, want color blue and ETag %s", got, etag)
		}

		return nil
	}, nil
}

// activityLogWrite records a management event; the read lists it.
func activityLogWrite(_ *testing.T, src *azure.Provider) (libraryRead[*azure.Provider], error) {
	const rg = "/subscriptions/00000000-0000-0000-0000-0000000000b1/resourceGroups/rg1"

	ev := &mondriver.ActivityLogEvent{
		OperationName: "Microsoft.Resources/subscriptions/resourceGroups/write", ResourceID: rg,
		ResourceProvider: "Microsoft.Resources", ResourceGroup: "rg1",
		SubscriptionID: "00000000-0000-0000-0000-0000000000b1", Caller: "library",
	}
	src.Monitor.RecordActivityLogEvent(ev)

	return func(t *testing.T, p *azure.Provider) error {
		events, err := p.Monitor.ListActivityLogEvents(t.Context(), mondriver.ActivityLogQuery{ResourceID: rg})
		if err != nil {
			return err
		}

		for _, e := range events {
			if e.EventID == ev.EventID && e.OperationName == ev.OperationName {
				return nil
			}
		}

		return fmt.Errorf("activity log event %s not found", ev.EventID)
	}, nil
}

// iscsiWrite attaches a volume over iSCSI; the read attaches a second volume
// to the same instance and requires a different portal address.
func iscsiWrite(t *testing.T, src *oci.Provider) (libraryRead[*oci.Provider], error) {
	ctx := t.Context()

	instanceID, err := ociInstance(ctx, src)
	if err != nil {
		return nil, err
	}

	first, err := iscsiAttach(ctx, src, instanceID)
	if err != nil {
		return nil, err
	}

	return func(t *testing.T, p *oci.Provider) error {
		next, err := iscsiAttach(t.Context(), p, instanceID)
		if err != nil {
			return err
		}

		if next.IPv4 == first.IPv4 {
			return fmt.Errorf("same portal %s for attachments %s and %s", next.IPv4, first.ID, next.ID)
		}

		return nil
	}, nil
}

// ociInstance launches one instance in a new VCN subnet.
func ociInstance(ctx context.Context, p *oci.Provider) (string, error) {
	c := p.Compute

	vcn, err := p.VCN.CreateVPC(ctx, netdriver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	if err != nil {
		return "", err
	}

	subnet, err := p.VCN.CreateSubnet(ctx, netdriver.SubnetConfig{VPCID: vcn.ID, CIDRBlock: "10.0.1.0/24"})
	if err != nil {
		return "", err
	}

	images, err := c.ListImages(ctx, p.CompartmentID, "", "")
	if err != nil || len(images) == 0 {
		return "", fmt.Errorf("list images = %d, %w", len(images), err)
	}

	out, err := c.RunInstances(ctx, computedriver.InstanceConfig{
		ImageID: images[0].ID, InstanceType: "VM.Standard.E4.Flex", SubnetID: subnet.ID,
	}, 1)
	if err != nil {
		return "", err
	}

	return out[0].ID, nil
}

// iscsiAttach creates a volume and attaches it to instanceID over iSCSI.
func iscsiAttach(ctx context.Context, p *oci.Provider, instanceID string) (*computedriver.OCIVolumeAttachment, error) {
	c := p.Compute

	vol, err := c.CreateVolume(ctx, computedriver.VolumeConfig{Size: 50})
	if err != nil {
		return nil, err
	}

	return c.AttachVolumeToInstance(ctx, computedriver.OCIVolumeAttachment{
		InstanceID: instanceID, VolumeID: vol.ID, AttachmentType: ocicompute.AttachmentISCSI,
	})
}

// transactTokenWrite commits a TransactWriteItems with a ClientRequestToken.
// The read overwrites the item and retries the transaction with the same
// token inside the 10-minute window: the retry must write nothing.
func transactTokenWrite(t *testing.T, src *aws.Provider) (libraryRead[*aws.Provider], error) {
	const table, token = "lib-transact", "lib-token-1"

	if err := src.DynamoDB.CreateTable(t.Context(), dbdriver.TableConfig{Name: table, PartitionKey: "pk"}); err != nil {
		return nil, err
	}

	ops := []dbdriver.TransactOp{{Kind: dbdriver.TransactPut, Table: table, Item: map[string]any{"pk": "k1", "v": "first"}}}
	if err := src.DynamoDB.TransactWrite(t.Context(), ops, token); err != nil {
		return nil, err
	}

	return func(t *testing.T, p *aws.Provider) error {
		ctx := t.Context()

		if err := p.DynamoDB.PutItem(ctx, table, map[string]any{"pk": "k1", "v": "changed"}); err != nil {
			return err
		}

		if err := p.DynamoDB.TransactWrite(ctx, ops, token); err != nil {
			return err
		}

		item, err := p.DynamoDB.GetItem(ctx, table, map[string]any{"pk": "k1"})
		if err != nil {
			return err
		}

		if item["v"] != "changed" {
			return fmt.Errorf("second write: the retried transaction set v to %v", item["v"])
		}

		return nil
	}, nil
}

// multipartWrite starts a multipart upload with one part through the portable
// storage driver; the read lists the part, completes the upload and reads the
// object.
func multipartWrite[P libraryFactory](bucket func(P) storagedriver.Bucket) libraryWrite[P] {
	return func(t *testing.T, src P) (libraryRead[P], error) {
		const name, key = "lib-multipart", "big/object.bin"

		data := []byte("the one part of a library multipart upload")

		up, err := startMultipart(t.Context(), bucket(src), name, key)
		if err != nil {
			return nil, err
		}

		part, err := bucket(src).UploadPart(t.Context(), name, key, up.UploadID, 1, data)
		if err != nil {
			return nil, err
		}

		return func(t *testing.T, p P) error {
			ctx := t.Context()
			b := bucket(p)

			parts, err := b.ListParts(ctx, name, key, up.UploadID)
			if err != nil {
				return fmt.Errorf("list parts: %w", err)
			}

			if len(parts) != 1 || parts[0].ETag != part.ETag {
				return fmt.Errorf("parts = %+v, want the one uploaded (%+v)", parts, *part)
			}

			if err := b.CompleteMultipartUpload(ctx, name, key, up.UploadID, parts); err != nil {
				return fmt.Errorf("complete: %w", err)
			}

			return objectHolds(ctx, b, name, key, data)
		}, nil
	}
}

func startMultipart(ctx context.Context, b storagedriver.Bucket, name, key string) (*storagedriver.MultipartUpload, error) {
	if err := b.CreateBucket(ctx, name); err != nil {
		return nil, err
	}

	return b.CreateMultipartUpload(ctx, name, key, "application/octet-stream")
}

func objectHolds(ctx context.Context, b storagedriver.Bucket, name, key string, want []byte) error {
	obj, err := b.GetObject(ctx, name, key)
	if err != nil {
		return fmt.Errorf("get object: %w", err)
	}

	if !bytes.Equal(obj.Data, want) {
		return fmt.Errorf("object holds %q, want %q", obj.Data, want)
	}

	return nil
}

// stagedBlocksWrite stages an uncommitted block; the read commits it and reads
// the blob.
func stagedBlocksWrite(t *testing.T, src *azure.Provider) (libraryRead[*azure.Provider], error) {
	const container, blob = "libblocks", "staged.txt"

	blockID := base64.StdEncoding.EncodeToString([]byte("block-000001"))
	data := []byte("one staged block")

	if err := src.BlobStorage.CreateBucket(t.Context(), container); err != nil {
		return nil, err
	}

	if err := src.BlobStorage.StageBlock(t.Context(), container, blob, blockID, data); err != nil {
		return nil, err
	}

	return func(t *testing.T, p *azure.Provider) error {
		blocks := []storagedriver.BlockListEntry{{ID: blockID, List: storagedriver.BlockListUncommitted}}
		if _, err := p.BlobStorage.CommitBlockList(t.Context(), container, blob, blocks, "text/plain", nil, nil); err != nil {
			return fmt.Errorf("commit block list: %w", err)
		}

		return objectHolds(t.Context(), p.BlobStorage, container, blob, data)
	}, nil
}

// ecrLayerWrite starts a layer upload and sends its first chunk; the read
// completes it with the last chunk and reads the layer.
func ecrLayerWrite(t *testing.T, src *aws.Provider) (libraryRead[*aws.Provider], error) {
	const repo = "lib-layers"

	first, last := []byte("first chunk of a layer;"), []byte(" last chunk")
	whole := append(append([]byte{}, first...), last...)
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256(whole))

	if _, err := src.ECR.CreateRepository(t.Context(), crdriver.RepositoryConfig{Name: repo}); err != nil {
		return nil, err
	}

	id, err := src.ECR.StartLayerUpload(t.Context(), repo)
	if err != nil {
		return nil, err
	}

	if _, err := src.ECR.UploadLayerPart(t.Context(), repo, id, 0, first); err != nil {
		return nil, err
	}

	return func(t *testing.T, p *aws.Provider) error {
		if _, err := p.ECR.CompleteLayerUpload(t.Context(), repo, id, digest, last); err != nil {
			return fmt.Errorf("complete layer upload: %w", err)
		}

		got, err := p.ECR.GetBlob(t.Context(), repo, digest)
		if err != nil {
			return fmt.Errorf("get layer: %w", err)
		}

		if !bytes.Equal(got, whole) {
			return fmt.Errorf("layer holds %q, want %q", got, whole)
		}

		return nil
	}, nil
}

// kmsImportWrite gets import parameters for an EXTERNAL key and wraps key
// material with them; the read imports the material with the token.
func kmsImportWrite(t *testing.T, src *aws.Provider) (libraryRead[*aws.Provider], error) {
	key, err := src.KMS.CreateKey(t.Context(), kmsdriver.CreateKeyInput{Origin: kmsdriver.OriginExternal, Description: "library import"})
	if err != nil {
		return nil, err
	}

	params, err := src.KMS.GetParametersForImport(t.Context(), kmsdriver.GetParametersForImportInput{
		KeyID: key.KeyID, WrappingAlgorithm: kmsdriver.WrapRSAESOAEPSHA256, WrappingKeySpec: kmsdriver.WrapKeySpecRSA2048,
	})
	if err != nil {
		return nil, err
	}

	wrapped, err := wrapKeyMaterial(params.PublicKey)
	if err != nil {
		return nil, err
	}

	return func(t *testing.T, p *aws.Provider) error {
		if err := p.KMS.ImportKeyMaterial(t.Context(), kmsdriver.ImportKeyMaterialInput{
			KeyID: key.KeyID, ImportToken: params.ImportToken, EncryptedKeyMaterial: wrapped,
			ExpirationModel: kmsdriver.ExpirationKeyMaterialDoesNotExpire,
		}); err != nil {
			return fmt.Errorf("import key material: %w", err)
		}

		meta, err := p.KMS.DescribeKey(t.Context(), key.KeyID)
		if err != nil {
			return err
		}

		if meta.KeyState != kmsdriver.StateEnabled {
			return fmt.Errorf("key state %s after the import, want %s", meta.KeyState, kmsdriver.StateEnabled)
		}

		return nil
	}, nil
}

// wrapKeyMaterial wraps 32 random bytes under the RSA public key (SPKI DER)
// with RSAES_OAEP_SHA_256.
func wrapKeyMaterial(publicKey []byte) ([]byte, error) {
	pub, err := x509.ParsePKIXPublicKey(publicKey)
	if err != nil {
		return nil, err
	}

	rsaPub, ok := pub.(*rsa.PublicKey)
	if !ok {
		return nil, fmt.Errorf("wrapping key is %T, want RSA", pub)
	}

	material := make([]byte, 32)
	if _, err := rand.Read(material); err != nil {
		return nil, err
	}

	return rsa.EncryptOAEP(sha256.New(), rand.Reader, rsaPub, material, nil)
}

const (
	libProject  = "lib-project"
	libLocation = "us-central1"
)

// datastreamOpWrite creates a connection profile; the read polls its create
// operation through the in-process GCP server.
func datastreamOpWrite(t *testing.T, src *gcp.Provider) (libraryRead[*gcp.Provider], error) {
	_, op, err := src.Datastream.CreateConnectionProfile(t.Context(), &dsdriver.Config{
		Project: libProject, Location: libLocation, ID: "lib-profile",
		Fields: map[string]json.RawMessage{"displayName": json.RawMessage(`"library profile"`)},
	})
	if err != nil {
		return nil, err
	}

	return pollGCPOperation(op.Name, "projects/"+libProject+"/locations/"+libLocation+"/connectionProfiles/lib-profile"), nil
}

// spannerOpWrite creates a Spanner instance; the read polls its create
// operation through the in-process GCP server.
func spannerOpWrite(t *testing.T, src *gcp.Provider) (libraryRead[*gcp.Provider], error) {
	const instance = "projects/" + libProject + "/instances/lib-spanner"

	_, op, err := src.Spanner.CreateInstance(t.Context(), spdriver.CreateInstanceConfig{
		Name: instance, Config: "projects/" + libProject + "/instanceConfigs/regional-" + libLocation,
		DisplayName: "library spanner", NodeCount: 1,
	})
	if err != nil {
		return nil, err
	}

	return pollGCPOperation(op.Name, instance), nil
}

// pollGCPOperation GETs the operation through an in-process GCP server and
// requires it done with target as its response.
func pollGCPOperation(name, target string) libraryRead[*gcp.Provider] {
	return func(t *testing.T, p *gcp.Provider) error {
		code, body := doWire(t, gcpserver.NewFromProvider(p), wireCall{method: http.MethodGet, path: "/v1/" + name})
		if code != http.StatusOK {
			return fmt.Errorf("GET %s = %d %s", name, code, body)
		}

		var op struct {
			Name     string `json:"name"`
			Done     bool   `json:"done"`
			Response struct {
				Name string `json:"name"`
			} `json:"response"`
		}

		if err := json.Unmarshal([]byte(body), &op); err != nil {
			return fmt.Errorf("decode operation: %w", err)
		}

		if op.Name != name || !op.Done || op.Response.Name != target {
			return fmt.Errorf("operation = %s, want %s done with response %s", body, name, target)
		}

		return nil
	}
}

// bigtableOpWrite creates a Bigtable instance; the read polls its create
// operation through the in-process Bigtable admin gRPC server.
func bigtableOpWrite(t *testing.T, src *gcp.Provider) (libraryRead[*gcp.Provider], error) {
	const instance = "projects/" + libProject + "/instances/lib-bt"

	_, op, err := src.Bigtable.CreateInstance(t.Context(), btdriver.CreateInstanceConfig{
		Name: instance, DisplayName: "library bigtable", Type: "PRODUCTION",
		Clusters: []btdriver.CreateClusterConfig{{
			Name: instance + "/clusters/lib-bt-c1", Location: "projects/" + libProject + "/locations/" + libLocation + "-a",
			ServeNodes: 1, DefaultStorageType: "SSD",
		}},
	})
	if err != nil {
		return nil, err
	}

	return func(t *testing.T, p *gcp.Provider) error {
		got, err := bigtableOperation(t, p.Bigtable, op.Name)
		if err != nil {
			return err
		}

		var inst adminpb.Instance
		if !got.GetDone() || got.GetResponse().UnmarshalTo(&inst) != nil || inst.GetName() != instance {
			return fmt.Errorf("operation = %v, want done with instance %s", got, instance)
		}

		return nil
	}, nil
}

// bigtableOperation serves the Bigtable admin gRPC surface over admin on an
// in-memory listener and calls google.longrunning GetOperation.
func bigtableOperation(t *testing.T, admin btdriver.Admin, name string) (*longrunningpb.Operation, error) {
	const bufSize = 1 << 20

	lis := bufconn.Listen(bufSize)
	gs := cgrpc.New()
	bigtableadmin.Register(gs, func() btdriver.Admin { return admin })

	served := make(chan error, 1)

	go func() { served <- gs.Serve(lis) }()

	defer func() {
		_ = gs.Shutdown(context.Background())

		if err := <-served; err != nil {
			t.Errorf("serve bigtable gRPC: %v", err)
		}
	}()

	conn, err := grpc.NewClient("passthrough:///bigtable",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, err
	}

	defer conn.Close()

	return longrunningpb.NewOperationsClient(conn).GetOperation(t.Context(), &longrunningpb.GetOperationRequest{Name: name})
}
