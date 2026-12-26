package firestore_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
)

// The streaming endpoints (batchGet, runQuery) answer with one JSON array.
// SDK clients read it element by element, so the body must be a single valid
// JSON array whatever Go version is decoding it.
func TestStreamingEndpointsEmitValidJSONArray(t *testing.T) {
	ctx := context.Background()
	cloudP := cloudemu.NewGCP()

	if err := cloudP.Firestore.CreateTable(ctx, dbdriver.TableConfig{Name: "frame", PartitionKey: "\x00id"}); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{Firestore: cloudP.Firestore}))
	t.Cleanup(ts.Close)

	docs := "/v1/projects/p/databases/(default)/documents"
	docName := "projects/p/databases/(default)/documents/frame/"
	query := `{"structuredQuery":{"from":[{"collectionId":"frame"}]}}`

	post := func(path, body string) string {
		t.Helper()

		resp, err := http.Post(ts.URL+docs+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		defer resp.Body.Close()

		b, _ := io.ReadAll(resp.Body)

		return string(b)
	}

	check := func(name, body string, wantLen int) {
		t.Helper()

		if !json.Valid([]byte(body)) {
			t.Fatalf("%s: body is not valid JSON: %q", name, body)
		}

		var arr []json.RawMessage
		if err := json.Unmarshal([]byte(body), &arr); err != nil {
			t.Fatalf("%s: body is not a JSON array: %v (%q)", name, err, body)
		}

		if len(arr) != wantLen {
			t.Fatalf("%s: got %d entries, want %d (%q)", name, len(arr), wantLen, body)
		}
	}

	check("runQuery empty", post(":runQuery", query), 0)
	check("batchGet missing", post(":batchGet", `{"documents":["`+docName+`a","`+docName+`b"]}`), 2)

	for _, id := range []string{"a", "b", "c"} {
		resp, err := http.Post(ts.URL+docs+"/frame?documentId="+id, "application/json",
			strings.NewReader(`{"fields":{"n":{"integerValue":"1"}}}`))
		if err != nil {
			t.Fatalf("create %s: %v", id, err)
		}

		_ = resp.Body.Close()
	}

	check("runQuery populated", post(":runQuery", query), 3)
	check("batchGet found", post(":batchGet", `{"documents":["`+docName+`a","`+docName+`b"]}`), 2)
}
