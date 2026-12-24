package cosmosdb_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/data/azcosmos"

	"github.com/stackshy/cloudemu/v2"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// rawCosmos is a Cosmos-only server with an SDK client and a raw HTTP helper
// for requests the SDK has no method for.
type rawCosmos struct {
	ts     *httptest.Server
	client *azcosmos.Client
}

func newRawCosmos(t *testing.T) *rawCosmos {
	t.Helper()

	srv := azureserver.New(azureserver.Drivers{CosmosDB: cloudemu.NewAzure().CosmosDB})
	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	cred, err := azcosmos.NewKeyCredential(cosmosSuiteKey)
	if err != nil {
		t.Fatal(err)
	}

	client, err := azcosmos.NewClientWithKey(ts.URL, cred, &azcosmos.ClientOptions{
		ClientOptions: azcore.ClientOptions{Transport: ts.Client(), Retry: policy.RetryOptions{MaxRetries: -1}},
	})
	if err != nil {
		t.Fatal(err)
	}

	return &rawCosmos{ts: ts, client: client}
}

func (c *rawCosmos) do(t *testing.T, method, path, body string, headers map[string]string) (int, map[string]any) {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), method, c.ts.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}

	req.Header.Set("Content-Type", "application/json")

	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := c.ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)

	return resp.StatusCode, out
}

func (c *rawCosmos) container(ctx context.Context, t *testing.T) *azcosmos.ContainerClient {
	t.Helper()

	env := &cosmosEnv{client: c.client}

	return env.container(ctx, t, "semdb", "items")
}

var ridSelf = regexp.MustCompile(`^dbs/[A-Za-z0-9+=-]+/colls/[A-Za-z0-9+=-]+/docs/[A-Za-z0-9+=-]+/$`)

func TestSDKUpsertStatusAndSystemProperties(t *testing.T) {
	ctx := context.Background()
	c := newRawCosmos(t)
	cc := c.container(ctx, t)
	pk := azcosmos.NewPartitionKeyString("p1")

	doc, _ := json.Marshal(map[string]any{"id": "u1", "pk": "p1", "v": 1})

	created, err := cc.UpsertItem(ctx, pk, doc, nil)
	if err != nil {
		t.Fatalf("upsert create: %v", err)
	}

	if created.RawResponse.StatusCode != http.StatusCreated {
		t.Errorf("upsert of a new document: status %d, want 201", created.RawResponse.StatusCode)
	}

	replaced, err := cc.UpsertItem(ctx, pk, doc, nil)
	if err != nil {
		t.Fatalf("upsert replace: %v", err)
	}

	if replaced.RawResponse.StatusCode != http.StatusOK {
		t.Errorf("upsert of an existing document: status %d, want 200", replaced.RawResponse.StatusCode)
	}

	got := readDoc(ctx, t, cc, "p1", "u1")
	self, _ := got["_self"].(string)

	if !ridSelf.MatchString(self) {
		t.Errorf("_self = %q, want dbs/{rid}/colls/{rid}/docs/{rid}/", self)
	}

	if rid, _ := got["_rid"].(string); !strings.HasSuffix(self, "/docs/"+rid+"/") {
		t.Errorf("_self %q does not end with the document _rid %q", self, rid)
	}

	props, err := cc.Read(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}

	if !strings.HasPrefix(self, props.ContainerProperties.SelfLink) && props.ContainerProperties.SelfLink != "" {
		t.Errorf("document _self %q is not under the container _self %q", self, props.ContainerProperties.SelfLink)
	}
}

func TestSDKPartitionKeyMismatchAndSizeLimit(t *testing.T) {
	ctx := context.Background()
	c := newRawCosmos(t)
	cc := c.container(ctx, t)

	doc, _ := json.Marshal(map[string]any{"id": "m1", "pk": "a"})
	_, err := cc.CreateItem(ctx, azcosmos.NewPartitionKeyString("b"), doc, nil)
	wantRespErr(t, err, http.StatusBadRequest, "create with a header/body partition key mismatch")

	_, err = cc.ReadItem(ctx, azcosmos.NewPartitionKeyString("a"), "m1", nil)
	wantRespErr(t, err, http.StatusNotFound, "rejected create must not store the document")

	big, _ := json.Marshal(map[string]any{"id": "big", "pk": "a", "blob": strings.Repeat("x", 2<<20)})
	_, err = cc.CreateItem(ctx, azcosmos.NewPartitionKeyString("a"), big, nil)
	wantRespErr(t, err, http.StatusRequestEntityTooLarge, "create a document over 2 MB")
}

func TestPatchMoveOperation(t *testing.T) {
	ctx := context.Background()
	c := newRawCosmos(t)
	cc := c.container(ctx, t)

	createDoc(ctx, t, cc, "p1", map[string]any{"id": "d1", "pk": "p1", "a": map[string]any{"b": 1}, "list": []any{1, 2, 3}})

	pkHeader := map[string]string{"x-ms-documentdb-partitionkey": `["p1"]`}

	code, doc := c.do(t, http.MethodPatch, "/dbs/semdb/colls/items/docs/d1",
		`{"operations":[{"op":"move","from":"/a/b","path":"/moved"},{"op":"remove","path":"/list/0"}]}`, pkHeader)
	if code != http.StatusOK {
		t.Fatalf("move patch: status %d %v", code, doc)
	}

	list, _ := doc["list"].([]any)
	if doc["moved"] != float64(1) || len(list) != 2 || list[0] != float64(2) {
		t.Errorf("after move: %v", doc)
	}

	code, _ = c.do(t, http.MethodPatch, "/dbs/semdb/colls/items/docs/d1",
		`{"operations":[{"op":"move","from":"/gone","path":"/x"}]}`, pkHeader)
	if code != http.StatusBadRequest {
		t.Errorf("move from a missing path: status %d, want 400", code)
	}
}

func TestDataPlaneScripts(t *testing.T) {
	ctx := context.Background()
	c := newRawCosmos(t)
	cc := c.container(ctx, t)

	createDoc(ctx, t, cc, "p1", map[string]any{"id": "d1", "pk": "p1"})

	const base = "/dbs/semdb/colls/items"

	code, sp := c.do(t, http.MethodPost, base+"/sprocs", `{"id":"sp1","body":"function () {}"}`, nil)
	if code != http.StatusCreated || sp["id"] != "sp1" {
		t.Fatalf("create sproc: %d %v", code, sp)
	}

	if self, _ := sp["_self"].(string); !strings.Contains(self, "/sprocs/") {
		t.Errorf("sproc _self = %q", self)
	}

	if code, _ = c.do(t, http.MethodPost, base+"/sprocs", `{"id":"sp1","body":"x"}`, nil); code != http.StatusConflict {
		t.Errorf("duplicate sproc: %d, want 409", code)
	}

	code, list := c.do(t, http.MethodGet, base+"/sprocs", "", nil)
	if procs, _ := list["StoredProcedures"].([]any); code != http.StatusOK || len(procs) != 1 {
		t.Errorf("list sprocs: %d %v (documents must not leak into the list)", code, list)
	}

	if code, _ = c.do(t, http.MethodPut, base+"/sprocs/sp1", `{"id":"sp1","body":"function () { return 1; }"}`, nil); code != http.StatusOK {
		t.Errorf("replace sproc: %d", code)
	}

	if code, _ = c.do(t, http.MethodPost, base+"/sprocs/sp1", `[]`, nil); code != http.StatusNotImplemented {
		t.Errorf("execute sproc: %d, want 501", code)
	}

	trig := `{"id":"t1","body":"function () {}","triggerType":"Pre","triggerOperation":"Create"}`
	if code, _ = c.do(t, http.MethodPost, base+"/triggers", trig, nil); code != http.StatusCreated {
		t.Errorf("create trigger: %d", code)
	}

	if code, _ = c.do(t, http.MethodPost, base+"/triggers", `{"id":"t2","body":"x","triggerType":"Sometimes"}`, nil); code != http.StatusBadRequest {
		t.Errorf("trigger with a bad type: %d, want 400", code)
	}

	if code, _ = c.do(t, http.MethodPost, base+"/udfs", `{"id":"f1","body":"function (x) { return x; }"}`, nil); code != http.StatusCreated {
		t.Errorf("create udf: %d", code)
	}

	if code, _ = c.do(t, http.MethodDelete, base+"/sprocs/sp1", "", nil); code != http.StatusNoContent {
		t.Errorf("delete sproc: %d", code)
	}

	if code, _ = c.do(t, http.MethodGet, base+"/sprocs/sp1", "", nil); code != http.StatusNotFound {
		t.Errorf("get deleted sproc: %d, want 404", code)
	}

	if code, _ = c.do(t, http.MethodGet, base+"/whatever", "", nil); code != http.StatusNotFound {
		t.Errorf("unknown container child: %d, want 404", code)
	}

	if code, _ = c.do(t, http.MethodGet, "/dbs/semdb/colls/missing/sprocs", "", nil); code != http.StatusNotFound {
		t.Errorf("sprocs of a missing container: %d, want 404", code)
	}
}
