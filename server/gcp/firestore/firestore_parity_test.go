package firestore_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	gcpfirestore "cloud.google.com/go/firestore"
	admin "cloud.google.com/go/firestore/apiv1/admin"
	"cloud.google.com/go/firestore/apiv1/admin/adminpb"
	"google.golang.org/api/iterator"
	"google.golang.org/api/option"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

const parityDocs = "/v1/projects/par/databases/(default)/documents"

func newParityServer(t *testing.T, opts ...config.Option) *httptest.Server {
	t.Helper()

	p := cloudemu.NewGCP(opts...)
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{Firestore: p.Firestore, Storage: p.GCS, Clock: p.Clock, Operations: p.Operations}))
	t.Cleanup(ts.Close)

	if err := p.GCS.CreateBucket(context.Background(), "exports"); err != nil {
		t.Fatalf("CreateBucket: %v", err)
	}

	return ts
}

// rest sends a raw request and returns the status code and body.
func rest(t *testing.T, ts *httptest.Server, method, path, body string) (int, string) {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), method, ts.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}

	defer func() { _ = resp.Body.Close() }()

	out, _ := io.ReadAll(resp.Body)

	return resp.StatusCode, string(out)
}

func expectREST(t *testing.T, ts *httptest.Server, method, path, body string, code int, want string) string {
	t.Helper()

	got, out := rest(t, ts, method, path, body)
	if got != code || !strings.Contains(out, want) {
		t.Errorf("%s %s %s = %d %s, want %d containing %q", method, path, body, got, out, code, want)
	}

	return out
}

func TestParityRequestValidation(t *testing.T) {
	ts := newParityServer(t)
	coll := parityDocs + "/c"
	bad := "INVALID_ARGUMENT"

	for _, body := range []string{
		`{"fields":{"a":{"floatValue":1}}}`,
		`{"fields":{"a":{}}}`,
		`{"fields":{"a":{"arrayValue":{"values":[{"arrayValue":{}}]}}}}`,
	} {
		expectREST(t, ts, http.MethodPost, coll, body, http.StatusBadRequest, bad)
	}

	expectREST(t, ts, http.MethodPost, coll, `{"fields":{"a":{"nullValue":"NULL_VALUE"}}}`, http.StatusOK, `"nullValue":null`)
	expectREST(t, ts, http.MethodPost, coll+"?documentId=__bad__", `{}`, http.StatusBadRequest, "reserved")
	expectREST(t, ts, http.MethodPatch, coll+"/__bad__", `{}`, http.StatusBadRequest, "reserved")

	for _, id := range []string{"a/b", "a%2Fb", "/a", "a/"} {
		out := expectREST(t, ts, http.MethodPost, coll+"?documentId="+id, `{"fields":{}}`, http.StatusBadRequest, bad)
		if !strings.Contains(out, "forward slash") {
			t.Errorf("documentId %s error = %s, want it to name the slash", id, out)
		}
	}

	expectREST(t, ts, http.MethodPost, coll+"?documentId=a.b-c%20d", `{}`, http.StatusOK, "/c/a.b-c d")

	var doc struct{ Name string }
	_, out := rest(t, ts, http.MethodPost, coll, `{}`)

	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if id := doc.Name[strings.LastIndex(doc.Name, "/")+1:]; len(id) != 20 || strings.HasPrefix(id, "auto-") {
		t.Errorf("auto id = %q, want 20 random characters", id)
	}

	expectREST(t, ts, http.MethodPatch, coll+"/d?currentDocument.updateTime=", `{}`, http.StatusBadRequest, bad)

	commit := `{"writes":[{"update":{"name":"projects/par/databases/(default)/documents/c/tx"}}],"transaction":"Ym9ndXM="}`
	expectREST(t, ts, http.MethodPost, parityDocs+":commit", commit, http.StatusBadRequest, "transaction")
	expectREST(t, ts, http.MethodGet, coll+"/tx", "", http.StatusNotFound, "NOT_FOUND")
	expectREST(t, ts, http.MethodPost, parityDocs+":batchGet", `{"transaction":"Ym9ndXM="}`, http.StatusBadRequest, bad)
}

func TestParityTransformWriteAndMask(t *testing.T) {
	ts := newParityServer(t)
	name := "projects/par/databases/(default)/documents/c/t"

	expectREST(t, ts, http.MethodPatch, parityDocs+"/c/t",
		`{"fields":{"n":{"integerValue":"1"},"keep":{"stringValue":"k"}}}`, http.StatusOK, "keep")
	expectREST(t, ts, http.MethodPost, parityDocs+":commit",
		`{"writes":[{"transform":{"document":"`+name+`","fieldTransforms":[{"fieldPath":"n","increment":{"integerValue":"4"}}]}}]}`,
		http.StatusOK, `"transformResults":[{"integerValue":"5"}]`)

	out := expectREST(t, ts, http.MethodGet, parityDocs+"/c/t?mask.fieldPaths=n", "", http.StatusOK, `"integerValue":"5"`)
	if strings.Contains(out, "keep") {
		t.Errorf("masked get returned unmasked field: %s", out)
	}
}

func TestParityClockStampsWrites(t *testing.T) {
	at := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	ts := newParityServer(t, config.WithClock(config.NewFakeClock(at)))

	expectREST(t, ts, http.MethodPatch, parityDocs+"/c/d", `{}`, http.StatusOK, `"updateTime":"2030-01-02T03:04:05Z"`)
	// Commit times still advance under a frozen clock.
	expectREST(t, ts, http.MethodPatch, parityDocs+"/c/d", `{}`, http.StatusOK, `"updateTime":"2030-01-02T03:04:05.000001Z"`)
}

func TestParityDatabaseMustExist(t *testing.T) {
	ts := newParityServer(t)
	named := "/v1/projects/par/databases/other/documents/c"

	expectREST(t, ts, http.MethodGet, named+"/d", "", http.StatusNotFound, "The database other does not exist")
	expectREST(t, ts, http.MethodPost, named+"?documentId=d", `{}`, http.StatusNotFound, "NOT_FOUND")
	// (default) needs no creation, for documents or for index operations.
	expectREST(t, ts, http.MethodPost, "/v1/projects/par/databases/(default)/collectionGroups/c/indexes",
		`{"fields":[{"fieldPath":"a","order":"ASCENDING"},{"fieldPath":"b","order":"ASCENDING"}]}`, http.StatusOK, `"done":true`)

	expectREST(t, ts, http.MethodGet, "/v1/projects/par/databases/(default)/collectionGroups/-/indexes", "",
		http.StatusOK, "/collectionGroups/c/indexes/")

	expectREST(t, ts, http.MethodPost, "/v1/projects/par/databases?databaseId=other",
		`{"locationId":"us-central1"}`, http.StatusOK, `"done":true`)
	expectREST(t, ts, http.MethodPost, named+"?documentId=d", `{}`, http.StatusOK, "createTime")
	expectREST(t, ts, http.MethodDelete, "/v1/projects/par/databases/other", "", http.StatusOK, `"done":true`)
	expectREST(t, ts, http.MethodGet, named+"/d", "", http.StatusNotFound, "does not exist")

	// A recreated database starts empty.
	expectREST(t, ts, http.MethodPost, "/v1/projects/par/databases?databaseId=other",
		`{"locationId":"us-central1"}`, http.StatusOK, `"done":true`)
	expectREST(t, ts, http.MethodGet, named+"/d", "", http.StatusNotFound, "not found")
}

func TestParityDatabaseCreateUnspecifiedEnum(t *testing.T) {
	expectREST(t, newParityServer(t), http.MethodPost, "/v1/projects/par/databases?databaseId=gcdb",
		`{"locationId":"us-central1","pointInTimeRecoveryEnablement":"POINT_IN_TIME_RECOVERY_ENABLEMENT_UNSPECIFIED"}`,
		http.StatusOK, `"done":true`)
}

func TestParityBulkWriter(t *testing.T) {
	ts := newParityServer(t)
	ctx := context.Background()
	client := newRESTClientForProject(t, ts, "par")

	if _, err := client.Doc("c/taken").Set(ctx, map[string]any{"a": 1}); err != nil {
		t.Fatalf("Set: %v", err)
	}

	bw := client.BulkWriter(ctx)

	ok, err := bw.Set(client.Doc("c/new"), map[string]any{"a": 1})
	if err != nil {
		t.Fatalf("queue Set: %v", err)
	}

	dup, err := bw.Create(client.Doc("c/taken"), map[string]any{"a": 2})
	if err != nil {
		t.Fatalf("queue Create: %v", err)
	}

	bw.End()

	if _, err := ok.Results(); err != nil {
		t.Errorf("independent write failed: %v", err)
	}

	if _, err := dup.Results(); status.Code(err) != codes.AlreadyExists {
		t.Errorf("create of existing document = %v, want AlreadyExists", err)
	}

	del := `{"delete":"projects/par/databases/(default)/documents/c/new"}`
	expectREST(t, ts, http.MethodPost, parityDocs+":batchWrite", `{"writes":[`+del+`,`+del+`]}`,
		http.StatusBadRequest, "same document")
}

func seedGroup(t *testing.T, client *gcpfirestore.Client) {
	t.Helper()

	for _, path := range []string{"a/1/g/x", "a/1/g/y", "a/2/g/z", "b/1/g/w", "g/top", "g/zed"} {
		if _, err := client.Doc(path).Set(context.Background(), map[string]any{"p": path}); err != nil {
			t.Fatalf("Set %s: %v", path, err)
		}
	}
}

func TestParityPartitionQuery(t *testing.T) {
	ts := newParityServer(t)
	ctx := context.Background()
	client := newRESTClientForProject(t, ts, "par")
	seedGroup(t, client)

	parts, err := client.CollectionGroup("g").GetPartitionedQueries(ctx, 3)
	if err != nil {
		t.Fatalf("GetPartitionedQueries: %v", err)
	}

	// Three partition points split the group into four queries.
	if len(parts) != 4 {
		t.Fatalf("partitions = %d, want 4", len(parts))
	}

	seen := map[string]int{}

	for _, q := range parts {
		docs, err := q.Documents(ctx).GetAll()
		if err != nil {
			t.Fatalf("partition read: %v", err)
		}

		for _, d := range docs {
			seen[d.Ref.Path]++
		}
	}

	if len(seen) != 6 {
		t.Errorf("partitions covered %d documents, want 6: %v", len(seen), seen)
	}

	for path, n := range seen {
		if n != 1 {
			t.Errorf("%s returned by %d partitions", path, n)
		}
	}

	expectREST(t, ts, http.MethodPost, parityDocs+":partitionQuery",
		`{"partitionCount":"2","structuredQuery":{"from":[{"collectionId":"g"}]}}`, http.StatusBadRequest, "collection group")
}

func queryIDs(t *testing.T, q gcpfirestore.Query) ([]string, error) {
	t.Helper()

	var ids []string

	it := q.Documents(context.Background())
	for {
		d, err := it.Next()
		if errors.Is(err, iterator.Done) {
			return ids, nil
		}

		if err != nil {
			return nil, err
		}

		ids = append(ids, d.Ref.ID)
	}
}

func TestParityQueryRules(t *testing.T) {
	ts := newParityServer(t)
	ctx := context.Background()
	client := newRESTClientForProject(t, ts, "par")
	coll := client.Collection("q")

	for id, n := range map[string]int{"a": 3, "b": 1, "c": 2} {
		if _, err := coll.Doc(id).Set(ctx, map[string]any{"n": n}); err != nil {
			t.Fatalf("Set: %v", err)
		}
	}

	expect := func(name string, q gcpfirestore.Query, want string) {
		ids, err := queryIDs(t, q)
		if err != nil || strings.Join(ids, "") != want {
			t.Errorf("%s = %v, %v; want %s", name, ids, err, want)
		}
	}

	expect("inequality orders by its field", coll.Where("n", ">", 0), "bca")
	expect("name cursor", coll.OrderBy(gcpfirestore.DocumentID, gcpfirestore.Asc).StartAfter("a"), "bc")
	expect("name filter", coll.Where(gcpfirestore.DocumentID, "==", coll.Doc("b")), "b")

	tooMany := make([]int, 31)

	for name, q := range map[string]gcpfirestore.Query{
		"in over 30":     coll.Where("n", "in", tooMany),
		"not-in over 10": coll.Where("n", "not-in", tooMany[:11]),
		"two negations":  coll.Where("n", "!=", 1).Where("m", "!=", 2),
		"not-in with in": coll.Where("n", "not-in", []int{1}).Where("m", "in", []int{2}),
	} {
		if _, err := queryIDs(t, q); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s = %v, want InvalidArgument", name, err)
		}
	}
}

func TestParityExportImport(t *testing.T) {
	ts := newParityServer(t)
	ctx := context.Background()
	client := newRESTClientForProject(t, ts, "par")

	ac, err := admin.NewFirestoreAdminRESTClient(ctx, option.WithEndpoint(ts.URL),
		option.WithoutAuthentication(), option.WithHTTPClient(ts.Client()))
	if err != nil {
		t.Fatalf("admin client: %v", err)
	}

	t.Cleanup(func() { _ = ac.Close() })

	when := time.Date(2020, 5, 6, 7, 8, 9, 0, time.UTC)
	ref := client.Doc("keep/1/sub/2")

	if _, err := ref.Set(ctx, map[string]any{"at": when, "raw": []byte{1, 2}, "n": 7}); err != nil {
		t.Fatalf("Set: %v", err)
	}

	db := "projects/par/databases/(default)"

	op, err := ac.ExportDocuments(ctx, &adminpb.ExportDocumentsRequest{Name: db, OutputUriPrefix: "gs://exports/run1"})
	if err != nil {
		t.Fatalf("ExportDocuments: %v", err)
	}

	res, err := op.Wait(ctx)
	if err != nil || res.GetOutputUriPrefix() != "gs://exports/run1" {
		t.Fatalf("export result = %v, %v", res, err)
	}

	if _, err := ref.Delete(ctx); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	imp, err := ac.ImportDocuments(ctx, &adminpb.ImportDocumentsRequest{Name: db, InputUriPrefix: res.GetOutputUriPrefix()})
	if err != nil {
		t.Fatalf("ImportDocuments: %v", err)
	}

	if err := imp.Wait(ctx); err != nil {
		t.Fatalf("import wait: %v", err)
	}

	snap, err := ref.Get(ctx)
	if err != nil {
		t.Fatalf("Get after import: %v", err)
	}

	got := snap.Data()
	if got["at"] != when || got["n"] != int64(7) {
		t.Errorf("imported data = %v", got)
	}

	for name, req := range map[string]*adminpb.ExportDocumentsRequest{
		"missing bucket": {Name: db, OutputUriPrefix: "gs://absent/x"},
		"bad scheme":     {Name: db, OutputUriPrefix: "s3://exports"},
		"no database":    {Name: "projects/par/databases/none", OutputUriPrefix: "gs://exports"},
	} {
		if _, err := ac.ExportDocuments(ctx, req); err == nil {
			t.Errorf("%s export succeeded", name)
		}
	}

	expectREST(t, ts, http.MethodPost, "/v1/"+db+":importDocuments", `{"inputUriPrefix":"gs://exports/nothing"}`,
		http.StatusNotFound, "no export found")
}
