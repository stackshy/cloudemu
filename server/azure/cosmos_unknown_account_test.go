package azure_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/data/azcosmos"
)

// TestCosmosUnknownAccountIsNotBlob checks that a Cosmos data-plane call for
// an account that was never created answers with a Cosmos 404, not a Blob
// "ContainerNotFound" XML body, while blob paths without the Cosmos auth
// scheme still reach Blob.
func TestCosmosUnknownAccountIsNotBlob(t *testing.T) {
	ctx := context.Background()
	stack := newSharedStack(t)

	client := stack.dataClient(t, stack.ts.URL+"/never-created/")

	db, err := client.NewDatabase("db1")
	if err != nil {
		t.Fatalf("NewDatabase: %v", err)
	}

	_, err = db.Read(ctx, nil)
	wantCosmosStatus(t, err, http.StatusNotFound)

	_, err = client.CreateDatabase(ctx, azcosmos.DatabaseProperties{ID: "db2"}, nil)
	wantCosmosStatus(t, err, http.StatusNotFound)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, stack.ts.URL+"/never-created/dbs/db1", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}

	req.Header.Set("Authorization", "type%3Dmaster%26ver%3D1.0%26sig%3Dabc")

	resp, err := stack.ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}

	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	if resp.StatusCode != http.StatusNotFound || !strings.Contains(string(body), "never-created") ||
		strings.Contains(string(body), "<Error>") {
		t.Errorf("raw Cosmos call: status %d body %s", resp.StatusCode, body)
	}

	// Without the Cosmos auth scheme the same shape stays a blob path.
	blobReq, err := http.NewRequestWithContext(ctx, http.MethodGet, stack.ts.URL+"/never-created/dbs/db1", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}

	blobResp, err := stack.ts.Client().Do(blobReq)
	if err != nil {
		t.Fatal(err)
	}

	_, _ = io.Copy(io.Discard, blobResp.Body)
	blobResp.Body.Close()

	if blobResp.Header.Get("X-Ms-Version") == "" {
		t.Errorf("unsigned blob path was not served by Blob (status %d)", blobResp.StatusCode)
	}
}

func wantCosmosStatus(t *testing.T, err error, status int) {
	t.Helper()

	if err == nil {
		t.Fatalf("expected status %d, got nil error", status)
	}

	// The SDK wraps the account-properties probe failure in a plain error, so
	// the status is matched on the rendered response line.
	var respErr *azcore.ResponseError
	if errors.As(err, &respErr) {
		if respErr.StatusCode != status {
			t.Errorf("status = %d, want %d (%v)", respErr.StatusCode, status, err)
		}

		return
	}

	if !strings.Contains(err.Error(), fmt.Sprintf("RESPONSE %d", status)) {
		t.Errorf("expected status %d, got %v", status, err)
	}
}
