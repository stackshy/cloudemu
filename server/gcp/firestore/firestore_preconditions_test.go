package firestore_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	gcpfirestore "cloud.google.com/go/firestore"
	"google.golang.org/api/option"
	"google.golang.org/grpc/codes"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
)

const precondDocs = "/v1/projects/" + dbProject + "/databases/(default)/documents/pc"

// precondEnv serves the emulator over httptest and offers raw REST helpers, so
// the currentDocument query-parameter form of a precondition is exercised
// exactly as a REST client sends it.
type precondEnv struct {
	t   *testing.T
	ts  *httptest.Server
	ctx context.Context
}

func newPrecondEnv(t *testing.T) (*precondEnv, *gcpfirestore.Client) {
	t.Helper()

	ctx := context.Background()
	cloudP := cloudemu.NewGCP(config.WithGCPProjects(dbProject))

	if err := cloudP.Firestore.CreateTable(ctx, dbdriver.TableConfig{Name: "pc", PartitionKey: "\x00id"}); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{Firestore: cloudP.Firestore}))
	t.Cleanup(ts.Close)

	client, err := gcpfirestore.NewRESTClient(ctx, dbProject,
		option.WithEndpoint(ts.URL), option.WithoutAuthentication(), option.WithHTTPClient(ts.Client()))
	if err != nil {
		t.Fatalf("NewRESTClient: %v", err)
	}

	t.Cleanup(func() { _ = client.Close() })

	return &precondEnv{t: t, ts: ts, ctx: ctx}, client
}

// do sends a raw request and returns the status, the decoded JSON body and the
// google.rpc status string from an error body.
func (e *precondEnv) do(method, path, query, body string) (int, map[string]any, string) {
	e.t.Helper()

	req, err := http.NewRequestWithContext(e.ctx, method, e.ts.URL+path+query, strings.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}

	resp, err := e.ts.Client().Do(req)
	if err != nil {
		e.t.Fatal(err)
	}

	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)

	rpc := ""
	if em, ok := out["error"].(map[string]any); ok {
		rpc, _ = em["status"].(string)
	}

	return resp.StatusCode, out, rpc
}

func (e *precondEnv) patch(id, query string) (int, map[string]any, string) {
	return e.do(http.MethodPatch, precondDocs+"/"+id, query, `{"fields":{"v":{"integerValue":"2"}}}`)
}

func (e *precondEnv) updateTime(id string) string {
	e.t.Helper()

	st, doc, _ := e.do(http.MethodGet, precondDocs+"/"+id, "", "")
	if st != http.StatusOK {
		e.t.Fatalf("GET %s: %d", id, st)
	}

	ut, _ := doc["updateTime"].(string)

	return ut
}

func expectStatus(t *testing.T, what string, st int, rpc string, wantSt int, wantRPC string) {
	t.Helper()

	if st != wantSt || rpc != wantRPC {
		t.Errorf("%s: got %d %q, want %d %q", what, st, rpc, wantSt, wantRPC)
	}
}

func TestFirestorePatchPreconditions(t *testing.T) {
	e, client := newPrecondEnv(t)

	// exists=true on a missing document: 404 NOT_FOUND, nothing written.
	st, _, rpc := e.patch("missing", "?currentDocument.exists=true")
	expectStatus(t, "PATCH exists=true missing", st, rpc, http.StatusNotFound, "NOT_FOUND")

	if _, err := client.Collection("pc").Doc("missing").Get(e.ctx); dbSDKCode(err) != codes.NotFound {
		t.Errorf("rejected PATCH created the document: %v", err)
	}

	// exists=false on a missing document creates it.
	st, _, rpc = e.patch("a", "?currentDocument.exists=false")
	expectStatus(t, "PATCH exists=false missing", st, rpc, http.StatusOK, "")

	// exists=false on an existing document: 409 ALREADY_EXISTS.
	st, _, rpc = e.patch("a", "?currentDocument.exists=false")
	expectStatus(t, "PATCH exists=false existing", st, rpc, http.StatusConflict, "ALREADY_EXISTS")

	// exists=true on an existing document succeeds.
	st, _, rpc = e.patch("a", "?currentDocument.exists=true")
	expectStatus(t, "PATCH exists=true existing", st, rpc, http.StatusOK, "")

	// Malformed exists is rejected.
	st, _, rpc = e.patch("a", "?currentDocument.exists=maybe")
	expectStatus(t, "PATCH exists=maybe", st, rpc, http.StatusBadRequest, "INVALID_ARGUMENT")
}

func TestFirestorePatchUpdateTimePrecondition(t *testing.T) {
	e, _ := newPrecondEnv(t)

	if st, _, _ := e.patch("b", ""); st != http.StatusOK {
		t.Fatalf("seed PATCH: %d", st)
	}

	ut := e.updateTime("b")

	// Firestore timestamps are microsecond precision.
	parsed, err := time.Parse(time.RFC3339Nano, ut)
	if err != nil {
		t.Fatalf("updateTime %q: %v", ut, err)
	}

	if parsed.Nanosecond()%1000 != 0 {
		t.Errorf("updateTime %q is finer than microseconds", ut)
	}

	stale := url.QueryEscape(parsed.Add(-time.Second).Format(time.RFC3339Nano))

	st, _, rpc := e.patch("b", "?currentDocument.updateTime="+stale)
	expectStatus(t, "PATCH stale updateTime", st, rpc, http.StatusBadRequest, "FAILED_PRECONDITION")

	// Echoing the exact value a client read back matches.
	st, _, rpc = e.patch("b", "?currentDocument.updateTime="+url.QueryEscape(ut))
	expectStatus(t, "PATCH matching updateTime", st, rpc, http.StatusOK, "")

	// The write advanced updateTime, so the old value is now stale.
	st, _, rpc = e.patch("b", "?currentDocument.updateTime="+url.QueryEscape(ut))
	expectStatus(t, "PATCH replayed updateTime", st, rpc, http.StatusBadRequest, "FAILED_PRECONDITION")

	// updateTime on a missing document is a failed precondition too.
	st, _, rpc = e.patch("nope", "?currentDocument.updateTime="+url.QueryEscape(ut))
	expectStatus(t, "PATCH updateTime missing", st, rpc, http.StatusBadRequest, "FAILED_PRECONDITION")
}

func TestFirestorePatchPreconditionWithUpdateMask(t *testing.T) {
	e, _ := newPrecondEnv(t)

	seed := `{"fields":{"a":{"integerValue":"1"},"b":{"integerValue":"1"}}}`
	if st, _, _ := e.do(http.MethodPatch, precondDocs+"/m", "", seed); st != http.StatusOK {
		t.Fatalf("seed: %d", st)
	}

	// A rejected masked update must leave the document untouched.
	q := "?updateMask.fieldPaths=a&currentDocument.exists=false"
	st, _, rpc := e.do(http.MethodPatch, precondDocs+"/m", q, `{"fields":{"a":{"integerValue":"9"}}}`)
	expectStatus(t, "masked PATCH exists=false existing", st, rpc, http.StatusConflict, "ALREADY_EXISTS")

	_, doc, _ := e.do(http.MethodGet, precondDocs+"/m", "", "")

	fields, _ := doc["fields"].(map[string]any)
	if a, _ := fields["a"].(map[string]any); a["integerValue"] != "1" {
		t.Errorf("rejected masked PATCH changed a: %v", fields)
	}

	// A passing masked update merges.
	q = "?updateMask.fieldPaths=a&currentDocument.exists=true"
	st, _, rpc = e.do(http.MethodPatch, precondDocs+"/m", q, `{"fields":{"a":{"integerValue":"9"}}}`)
	expectStatus(t, "masked PATCH exists=true", st, rpc, http.StatusOK, "")

	_, doc, _ = e.do(http.MethodGet, precondDocs+"/m", "", "")

	fields, _ = doc["fields"].(map[string]any)
	if b, _ := fields["b"].(map[string]any); b["integerValue"] != "1" {
		t.Errorf("masked PATCH dropped unmasked field b: %v", fields)
	}
}

func TestFirestoreDeletePreconditions(t *testing.T) {
	e, _ := newPrecondEnv(t)

	// exists=true on a missing document: 404; a plain DELETE stays idempotent.
	st, _, rpc := e.do(http.MethodDelete, precondDocs+"/d", "?currentDocument.exists=true", "")
	expectStatus(t, "DELETE exists=true missing", st, rpc, http.StatusNotFound, "NOT_FOUND")

	st, _, rpc = e.do(http.MethodDelete, precondDocs+"/d", "", "")
	expectStatus(t, "DELETE plain missing", st, rpc, http.StatusOK, "")

	if st, _, _ := e.patch("d", ""); st != http.StatusOK {
		t.Fatalf("seed: %d", st)
	}

	// exists=false on an existing document: 409; stale updateTime: 400.
	st, _, rpc = e.do(http.MethodDelete, precondDocs+"/d", "?currentDocument.exists=false", "")
	expectStatus(t, "DELETE exists=false existing", st, rpc, http.StatusConflict, "ALREADY_EXISTS")

	ut := e.updateTime("d")
	parsed, _ := time.Parse(time.RFC3339Nano, ut)
	stale := url.QueryEscape(parsed.Add(-time.Second).Format(time.RFC3339Nano))

	st, _, rpc = e.do(http.MethodDelete, precondDocs+"/d", "?currentDocument.updateTime="+stale, "")
	expectStatus(t, "DELETE stale updateTime", st, rpc, http.StatusBadRequest, "FAILED_PRECONDITION")

	if e.updateTime("d") != ut {
		t.Error("rejected DELETE removed or changed the document")
	}

	st, _, rpc = e.do(http.MethodDelete, precondDocs+"/d", "?currentDocument.updateTime="+url.QueryEscape(ut), "")
	expectStatus(t, "DELETE matching updateTime", st, rpc, http.StatusOK, "")

	st, _, _ = e.do(http.MethodGet, precondDocs+"/d", "", "")
	if st != http.StatusNotFound {
		t.Errorf("document still present after guarded DELETE: %d", st)
	}
}

// TestFirestoreCommitPreconditionsViaSDK drives the SDK's batch, Create/Update/
// Delete preconditions and a transaction, which all travel as :commit writes
// carrying currentDocument.
func TestFirestoreCommitPreconditionsViaSDK(t *testing.T) {
	e, client := newPrecondEnv(t)
	ctx := e.ctx
	coll := client.Collection("pc")

	// Update of a missing document (exists=true): NotFound.
	if _, err := coll.Doc("x").Update(ctx, []gcpfirestore.Update{{Path: "v", Value: 1}}); dbSDKCode(err) != codes.NotFound {
		t.Errorf("Update missing: %v, want NotFound", err)
	}

	// Delete(Exists) of a missing document: NotFound.
	if _, err := coll.Doc("x").Delete(ctx, gcpfirestore.Exists); dbSDKCode(err) != codes.NotFound {
		t.Errorf("Delete(Exists) missing: %v, want NotFound", err)
	}

	snap0, err := coll.Doc("x").Create(ctx, map[string]any{"v": 1})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	// The commit-returned updateTime round-trips against the stored value.
	snap, err := coll.Doc("x").Get(ctx)
	if err != nil {
		t.Fatal(err)
	}

	if !snap.UpdateTime.Equal(snap0.UpdateTime) {
		t.Errorf("Create updateTime %v != read updateTime %v", snap0.UpdateTime, snap.UpdateTime)
	}

	if _, err := coll.Doc("x").Create(ctx, map[string]any{"v": 2}); dbSDKCode(err) != codes.AlreadyExists {
		t.Errorf("Create existing: %v, want AlreadyExists", err)
	}

	// Stale updateTime on Delete: FailedPrecondition, document survives.
	if _, err := coll.Doc("x").Delete(ctx, gcpfirestore.LastUpdateTime(snap.UpdateTime.Add(-time.Second))); dbSDKCode(err) != codes.FailedPrecondition {
		t.Errorf("Delete stale: %v, want FailedPrecondition", err)
	}

	// A batch whose second write fails its precondition rolls back entirely.
	b := client.Batch()
	b.Set(coll.Doc("y"), map[string]any{"v": 1})
	b.Update(coll.Doc("x"), []gcpfirestore.Update{{Path: "v", Value: 5}}, gcpfirestore.LastUpdateTime(snap.UpdateTime.Add(-time.Second)))

	if _, err := b.Commit(ctx); dbSDKCode(err) != codes.FailedPrecondition {
		t.Errorf("batch stale: %v, want FailedPrecondition", err)
	}

	if _, err := coll.Doc("y").Get(ctx); dbSDKCode(err) != codes.NotFound {
		t.Errorf("batch write y persisted despite failed precondition: %v", err)
	}

	// A transaction update guarded by the read updateTime succeeds, then a
	// second guarded by the now-stale time fails.
	err = client.RunTransaction(ctx, func(_ context.Context, tx *gcpfirestore.Transaction) error {
		return tx.Update(coll.Doc("x"), []gcpfirestore.Update{{Path: "v", Value: 7}},
			gcpfirestore.LastUpdateTime(snap.UpdateTime))
	})
	if err != nil {
		t.Fatalf("transaction guarded update: %v", err)
	}

	_, err = coll.Doc("x").Update(ctx, []gcpfirestore.Update{{Path: "v", Value: 8}}, gcpfirestore.LastUpdateTime(snap.UpdateTime))
	if dbSDKCode(err) != codes.FailedPrecondition {
		t.Errorf("update with stale time after txn: %v, want FailedPrecondition", err)
	}

	if _, err := coll.Doc("x").Delete(ctx, gcpfirestore.Exists); err != nil {
		t.Errorf("Delete(Exists) existing: %v", err)
	}
}
