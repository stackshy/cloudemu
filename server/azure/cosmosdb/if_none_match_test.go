package cosmosdb_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/data/azcosmos"
)

func TestReadItemIfNoneMatch(t *testing.T) {
	ctx := context.Background()
	c := newRawCosmos(t)
	cc := c.container(ctx, t)
	pk := azcosmos.NewPartitionKeyString("p1")

	doc, _ := json.Marshal(map[string]any{"id": "d1", "pk": "p1", "rev": 1})

	created, err := cc.CreateItem(ctx, pk, doc, nil)
	if err != nil {
		t.Fatalf("CreateItem: %v", err)
	}

	read := func(id, ifNoneMatch string) (int, string, string) {
		t.Helper()

		url := c.ts.URL + "/dbs/semdb/colls/items/docs/" + id

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
		if err != nil {
			t.Fatal(err)
		}

		req.Header.Set("X-Ms-Documentdb-Partitionkey", `["p1"]`)

		if ifNoneMatch != "" {
			req.Header.Set("If-None-Match", ifNoneMatch)
		}

		resp, err := c.ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()

		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}

		return resp.StatusCode, resp.Header.Get("ETag"), string(body)
	}

	expect := func(name, id, ifNoneMatch string, wantStatus int, wantETag azcore.ETag) {
		t.Helper()

		status, etag, body := read(id, ifNoneMatch)
		if status != wantStatus || etag != string(wantETag) {
			t.Errorf("%s: status %d, ETag %q; want %d, %q", name, status, etag, wantStatus, wantETag)
		}

		if empty := body == ""; empty != (wantStatus == http.StatusNotModified) {
			t.Errorf("%s: status %d with body %q", name, status, body)
		}
	}

	first := created.ETag

	expect("matching", "d1", string(first), http.StatusNotModified, first)
	expect("stale", "d1", `"stale"`, http.StatusOK, first)
	expect("no header", "d1", "", http.StatusOK, first)
	expect("missing item", "nope", string(first), http.StatusNotFound, "")

	replaced, err := cc.ReplaceItem(ctx, pk, "d1", doc, nil)
	if err != nil {
		t.Fatalf("ReplaceItem: %v", err)
	}

	expect("old etag after replace", "d1", string(first), http.StatusOK, replaced.ETag)
	expect("new etag after replace", "d1", string(replaced.ETag), http.StatusNotModified, replaced.ETag)
}

func TestSDKReadItemIfNoneMatch(t *testing.T) {
	ctx := context.Background()
	cc := newRawCosmos(t).container(ctx, t)
	pk := azcosmos.NewPartitionKeyString("p1")

	doc, _ := json.Marshal(map[string]any{"id": "d1", "pk": "p1"})

	created, err := cc.CreateItem(ctx, pk, doc, nil)
	if err != nil {
		t.Fatalf("CreateItem: %v", err)
	}

	// azcosmos has no If-None-Match option for items, so the header goes in through the context.
	cond := policy.WithHTTPHeader(ctx, http.Header{"If-None-Match": {string(created.ETag)}})

	got, err := cc.ReadItem(cond, pk, "d1", nil)
	if err != nil {
		t.Fatalf("ReadItem: %v", err)
	}

	if got.RawResponse.StatusCode != http.StatusNotModified || got.ETag != created.ETag || len(got.Value) != 0 {
		t.Errorf("ReadItem: status %d, ETag %q, value %q; want 304, %q and no value",
			got.RawResponse.StatusCode, got.ETag, got.Value, created.ETag)
	}
}
