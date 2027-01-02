package firestore_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	gcpfirestore "cloud.google.com/go/firestore"
)

// TestFirestoreValueTypeFidelity drives the real Firestore SDK to prove that
// timestamp, bytes, reference, and integer-valued double fields round-trip with
// their Go type preserved (GCP audit fidelity findings), rather than decaying to
// string / nil / int64.
func TestFirestoreValueTypeFidelity(t *testing.T) {
	ctx, client, _ := newDBClient(t, "types")

	coll := client.Collection("types")
	doc := coll.Doc("d1")
	target := coll.Doc("target")

	ts := time.Date(2021, 5, 4, 3, 2, 1, 0, time.UTC)

	if _, err := doc.Set(ctx, map[string]any{
		"createdAt": ts,
		"blob":      []byte("hello"),
		"ref":       target,
		"score":     30.0, // integer-valued double
	}); err != nil {
		t.Fatalf("Set: %v", err)
	}

	snap, err := doc.Get(ctx)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	got := snap.Data()

	if gt, ok := got["createdAt"].(time.Time); !ok || !gt.Equal(ts) {
		t.Errorf("createdAt=%v (%T) want time.Time %v", got["createdAt"], got["createdAt"], ts)
	}

	if gb, ok := got["blob"].([]byte); !ok || string(gb) != "hello" {
		t.Errorf("blob=%v (%T) want []byte(hello)", got["blob"], got["blob"])
	}

	if gr, ok := got["ref"].(*gcpfirestore.DocumentRef); !ok || gr.ID != "target" {
		t.Errorf("ref=%v (%T) want *DocumentRef id=target", got["ref"], got["ref"])
	}

	if gs, ok := got["score"].(float64); !ok || gs != 30.0 {
		t.Errorf("score=%v (%T) want float64(30)", got["score"], got["score"])
	}
}

// TestFirestoreStableCommitTimestamps proves that createTime/updateTime are
// stable commit timestamps: two reads of an unchanged document agree, and an
// update preserves createTime (GCP audit finding: timestamps regenerated on
// every read).
func TestFirestoreStableCommitTimestamps(t *testing.T) {
	ctx, client, _ := newDBClient(t, "stamps")

	doc := client.Collection("stamps").Doc("d1")

	if _, err := doc.Set(ctx, map[string]any{"v": 1}); err != nil {
		t.Fatalf("Set: %v", err)
	}

	s1, err := doc.Get(ctx)
	if err != nil {
		t.Fatalf("Get 1: %v", err)
	}

	s2, err := doc.Get(ctx)
	if err != nil {
		t.Fatalf("Get 2: %v", err)
	}

	if !s1.CreateTime.Equal(s2.CreateTime) {
		t.Errorf("createTime unstable across reads: %v vs %v", s1.CreateTime, s2.CreateTime)
	}

	if !s1.UpdateTime.Equal(s2.UpdateTime) {
		t.Errorf("updateTime unstable across reads: %v vs %v", s1.UpdateTime, s2.UpdateTime)
	}

	// An update must preserve the original createTime.
	if _, err := doc.Set(ctx, map[string]any{"v": 2}); err != nil {
		t.Fatalf("Set (update): %v", err)
	}

	s3, err := doc.Get(ctx)
	if err != nil {
		t.Fatalf("Get 3: %v", err)
	}

	if !s3.CreateTime.Equal(s1.CreateTime) {
		t.Errorf("createTime not preserved after update: %v vs %v", s3.CreateTime, s1.CreateTime)
	}
}

// TestDocumentWriteValidation asserts that every document write refuses field
// names Firestore reserves or cannot store and geo points off the globe, at any
// depth, and that nothing is stored.
func TestDocumentWriteValidation(t *testing.T) {
	ts := newParityServer(t)

	geo := func(lat, lng string) string {
		return `{"geoPointValue":{"latitude":` + lat + `,"longitude":` + lng + `}}`
	}

	for _, tc := range []struct{ fields, want string }{
		{`"__bad__":{"stringValue":"x"}`, "__bad__"},
		{`"__type__":{"stringValue":"__vector__"}`, "__type__"},
		{`"":{"stringValue":"x"}`, "empty"},
		{`"` + strings.Repeat("f", 1501) + `":{"stringValue":"x"}`, "1500 bytes"},
		{`"m":{"mapValue":{"fields":{"__bad__":{"stringValue":"x"}}}}`, "__bad__"},
		{`"m":{"mapValue":{"fields":{"__type__":{"stringValue":"other"}}}}`, "__type__"},
		{`"l":{"arrayValue":{"values":[{"mapValue":{"fields":{"":{"stringValue":"x"}}}}]}}`, "empty"},
		{`"geo":` + geo("999", "0"), "latitude"},
		{`"geo":` + geo("-90.1", "0"), "latitude"},
		{`"geo":` + geo("0", "180.5"), "longitude"},
		{`"l":{"arrayValue":{"values":[` + geo("0", "-999") + `]}}`, "longitude"},
	} {
		doc := `{"fields":{` + tc.fields + `}}`
		write := `{"writes":[{"update":{"name":"projects/par/databases/(default)/documents/w/d","fields":{` + tc.fields + `}}}]}`

		for _, req := range []struct{ method, path, body string }{
			{http.MethodPost, "/w?documentId=d", doc},
			{http.MethodPatch, "/w/d", doc},
			{http.MethodPost, ":commit", write},
		} {
			out := expectREST(t, ts, req.method, parityDocs+req.path, req.body, http.StatusBadRequest, "INVALID_ARGUMENT")
			if !strings.Contains(out, tc.want) {
				t.Errorf("%s %s with %.60s error = %s, want it to contain %q", req.method, req.path, tc.fields, out, tc.want)
			}
		}

		expectREST(t, ts, http.MethodPost, parityDocs+":batchWrite", write, http.StatusOK, `"code":3`)
	}

	expectREST(t, ts, http.MethodGet, parityDocs+"/w/d", "", http.StatusNotFound, "NOT_FOUND")

	valid := `{"fields":{"geo":` + geo("-90", "180") + `,"_a":{"stringValue":"x"},"__b":{"stringValue":"x"},"my-field":{"stringValue":"x"},` +
		`"` + strings.Repeat("f", 1500) + `":{"nullValue":null},` +
		`"vec":{"mapValue":{"fields":{"__type__":{"stringValue":"__vector__"},"value":{"arrayValue":{"values":[{"doubleValue":1}]}}}}}}}`
	expectREST(t, ts, http.MethodPost, parityDocs+"/w?documentId=d", valid, http.StatusOK, "__vector__")
}

// TestDocumentWriteResponseMask asserts that mask.fieldPaths limits the fields a
// create or patch returns, not the fields it stores.
func TestDocumentWriteResponseMask(t *testing.T) {
	ts := newParityServer(t)
	doc := `{"fields":{"a":{"stringValue":"k"},"b":{"stringValue":"h"}}}`

	for _, req := range []struct{ method, path string }{
		{http.MethodPost, "/rm?documentId=d&mask.fieldPaths=a"},
		{http.MethodPatch, "/rm/d?mask.fieldPaths=a"},
	} {
		out := expectREST(t, ts, req.method, parityDocs+req.path, doc, http.StatusOK, `"a":{"stringValue":"k"}`)
		if strings.Contains(out, `"b"`) {
			t.Errorf("%s %s = %s, want only field a", req.method, req.path, out)
		}

		expectREST(t, ts, http.MethodGet, parityDocs+"/rm/d", "", http.StatusOK, `"b":{"stringValue":"h"}`)
	}
}

// TestVectorRoundTripSDK asserts the reserved __type__ key of a vector is kept.
func TestVectorRoundTripSDK(t *testing.T) {
	ctx, client, _ := newDBClient(t)
	doc := client.Collection("vectors").Doc("v")

	if _, err := doc.Create(ctx, map[string]any{"v": gcpfirestore.Vector64{1, 2.5}}); err != nil {
		t.Fatalf("Create: %v", err)
	}

	snap, err := doc.Get(ctx)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	var got struct {
		V gcpfirestore.Vector64 `firestore:"v"`
	}
	if err := snap.DataTo(&got); err != nil || len(got.V) != 2 || got.V[1] != 2.5 {
		t.Errorf("vector = %v, err %v, want [1 2.5]", got.V, err)
	}
}
