package tablestorage_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"slices"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/data/aztables"

	"github.com/stackshy/cloudemu/v2"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
	driver "github.com/stackshy/cloudemu/v2/services/tablestorage/driver"
)

func marshalEntity(t *testing.T, pk, rk string, extra map[string]any) []byte {
	t.Helper()

	e := map[string]any{"PartitionKey": pk, "RowKey": rk}
	for k, v := range extra {
		e[k] = v
	}

	b, err := json.Marshal(e)
	if err != nil {
		t.Fatalf("marshal entity: %v", err)
	}

	return b
}

// TestSubmitTransactionApplies covers finding #1: an entity group transaction
// ($batch) inserts and merges entities atomically and the changes are visible.
func TestSubmitTransactionApplies(t *testing.T) {
	ctx := context.Background()
	client, _ := newTableClient(t, "txn")

	// Seed an entity we will merge in the transaction.
	if _, err := client.AddEntity(ctx, marshalEntity(t, "p", "existing", map[string]any{"V": 1}), nil); err != nil {
		t.Fatalf("seed AddEntity: %v", err)
	}

	actions := []aztables.TransactionAction{
		{ActionType: aztables.TransactionTypeAdd, Entity: marshalEntity(t, "p", "a", map[string]any{"V": 10})},
		{ActionType: aztables.TransactionTypeAdd, Entity: marshalEntity(t, "p", "b", map[string]any{"V": 20})},
		{
			ActionType: aztables.TransactionTypeUpdateMerge,
			Entity:     marshalEntity(t, "p", "existing", map[string]any{"W": 2}),
		},
	}

	if _, err := client.SubmitTransaction(ctx, actions, nil); err != nil {
		t.Fatalf("SubmitTransaction: %v", err)
	}

	// The two inserts landed.
	for _, rk := range []string{"a", "b"} {
		if _, err := client.GetEntity(ctx, "p", rk, nil); err != nil {
			t.Errorf("GetEntity %q after batch: %v", rk, err)
		}
	}

	// The merge added W while keeping V.
	got, err := client.GetEntity(ctx, "p", "existing", nil)
	if err != nil {
		t.Fatalf("GetEntity existing: %v", err)
	}

	var props map[string]any
	if err := json.Unmarshal(got.Value, &props); err != nil {
		t.Fatalf("unmarshal existing: %v", err)
	}

	if props["V"] == nil || props["W"] == nil {
		t.Errorf("merged entity = %v, want both V and W present", props)
	}
}

// TestSubmitTransactionRollsBack covers finding #1's atomicity: a failing op
// (insert of an already-existing row) rolls the whole change set back.
func TestSubmitTransactionRollsBack(t *testing.T) {
	ctx := context.Background()
	client, _ := newTableClient(t, "txnrb")

	if _, err := client.AddEntity(ctx, marshalEntity(t, "p", "dup", nil), nil); err != nil {
		t.Fatalf("seed AddEntity: %v", err)
	}

	actions := []aztables.TransactionAction{
		{ActionType: aztables.TransactionTypeAdd, Entity: marshalEntity(t, "p", "fresh", nil)},
		// This insert conflicts with the seeded row and must fail the batch.
		{ActionType: aztables.TransactionTypeAdd, Entity: marshalEntity(t, "p", "dup", nil)},
	}

	if _, err := client.SubmitTransaction(ctx, actions, nil); err == nil {
		t.Fatal("SubmitTransaction with a conflicting insert succeeded, want an error")
	}

	// Because the batch failed atomically, the first insert must NOT have landed.
	if _, err := client.GetEntity(ctx, "p", "fresh", nil); err == nil {
		t.Error("entity 'fresh' exists after a rolled-back batch, want it absent")
	}
}

// buildRawBatch renders a raw multipart/mixed $batch body with one change set of
// insert operations, bypassing the aztables client-side partition-key check so
// the server's own validation can be exercised.
func buildRawBatch(t *testing.T, table string, entities [][]byte) (contentType string, body []byte) {
	t.Helper()

	requests := make([]string, 0, len(entities))

	for _, ent := range entities {
		var inner bytes.Buffer

		fmt.Fprintf(&inner, "POST /%s HTTP/1.1\r\n", table)
		inner.WriteString("Content-Type: application/json\r\n")
		fmt.Fprintf(&inner, "Content-Length: %d\r\n\r\n", len(ent))
		inner.Write(ent)

		requests = append(requests, inner.String())
	}

	return buildRawBatchRequests(t, requests...)
}

// buildRawBatchRequests renders a raw multipart/mixed $batch body from complete
// embedded HTTP requests.
func buildRawBatchRequests(t *testing.T, requests ...string) (contentType string, body []byte) {
	t.Helper()

	var changeset bytes.Buffer

	cw := multipart.NewWriter(&changeset)

	for _, req := range requests {
		part, err := cw.CreatePart(textproto.MIMEHeader{
			"Content-Type":              {"application/http"},
			"Content-Transfer-Encoding": {"binary"},
		})
		if err != nil {
			t.Fatalf("create change-set part: %v", err)
		}

		if _, err := part.Write([]byte(req)); err != nil {
			t.Fatalf("write inner request: %v", err)
		}
	}

	_ = cw.Close()

	var batch bytes.Buffer

	bw := multipart.NewWriter(&batch)

	part, err := bw.CreatePart(textproto.MIMEHeader{
		"Content-Type": {"multipart/mixed; boundary=" + cw.Boundary()},
	})
	if err != nil {
		t.Fatalf("create batch part: %v", err)
	}

	if _, err := part.Write(changeset.Bytes()); err != nil {
		t.Fatalf("write change set: %v", err)
	}

	_ = bw.Close()

	return "multipart/mixed; boundary=" + bw.Boundary(), batch.Bytes()
}

// postRawBatch submits a raw $batch body and returns the response body text.
func postRawBatch(t *testing.T, ts, contentType string, body []byte) string {
	t.Helper()

	req, err := http.NewRequest(http.MethodPost, ts+"/$batch", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("new batch request: %v", err)
	}

	req.Header.Set("Content-Type", contentType)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do batch request: %v", err)
	}
	defer resp.Body.Close()

	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read batch response: %v", err)
	}

	return string(out)
}

// TestBatchMixedPartitionKeysRejected covers the entity-group-transaction rule
// that all operations must share one PartitionKey; a mixed batch is rejected.
func TestBatchMixedPartitionKeysRejected(t *testing.T) {
	_, ts := newTableClient(t, "mixpk")

	contentType, body := buildRawBatch(t, "mixpk", [][]byte{
		marshalEntity(t, "p", "a", nil),
		marshalEntity(t, "q", "b", nil),
	})

	got := postRawBatch(t, ts.URL, contentType, body)
	if !strings.Contains(got, "CommandsInBatchActOnDifferentPartitions") {
		t.Fatalf("mixed-partition batch response = %q, want CommandsInBatchActOnDifferentPartitions", got)
	}
}

// TestBatchDuplicateEntityRejected covers the rule that an entity may appear only
// once in a transaction; a duplicate (PartitionKey, RowKey) is rejected.
func TestBatchDuplicateEntityRejected(t *testing.T) {
	_, ts := newTableClient(t, "dupent")

	contentType, body := buildRawBatch(t, "dupent", [][]byte{
		marshalEntity(t, "p", "a", nil),
		marshalEntity(t, "p", "a", nil),
	})

	got := postRawBatch(t, ts.URL, contentType, body)
	if !strings.Contains(got, "InvalidDuplicateRow") {
		t.Fatalf("duplicate-entity batch response = %q, want InvalidDuplicateRow", got)
	}
}

func TestBatchDeleteWithoutIfMatchRejected(t *testing.T) {
	ctx := context.Background()
	client, ts := newTableClient(t, "delbatch")
	addEntity(t, client, "p", "victim", nil)

	contentType, body := buildRawBatchRequests(
		t,
		"DELETE /delbatch(PartitionKey='p',RowKey='victim') HTTP/1.1\r\nContent-Length: 0\r\n\r\n",
	)

	got := postRawBatch(t, ts.URL, contentType, body)
	if !strings.Contains(got, "HTTP/1.1 400 Bad Request") || !strings.Contains(got, "InvalidInput") {
		t.Fatalf("batch delete without If-Match = %q, want embedded 400 InvalidInput", got)
	}

	if _, err := client.GetEntity(ctx, "p", "victim", nil); err != nil {
		t.Errorf("entity removed by rejected batch: %v", err)
	}
}

func insertRequest(table, pk, rk string) string {
	ent := fmt.Sprintf(`{"PartitionKey":%q,"RowKey":%q}`, pk, rk)

	return fmt.Sprintf("POST /%s HTTP/1.1\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s", table, len(ent), ent)
}

func deleteRequest(table, pk, rk string) string {
	return fmt.Sprintf("DELETE /%s(PartitionKey='%s',RowKey='%s') HTTP/1.1\r\nIf-Match: *\r\nContent-Length: 0\r\n\r\n", table, pk, rk)
}

// TestBatchTables: a change set over two tables is refused and changes neither,
// one on a single table runs whatever the letter case of its name.
func TestBatchTables(t *testing.T) {
	const account = "batchacct"

	for _, prefix := range []string{"", account + "/"} {
		nums, people := prefix+"nums", prefix+"people"

		for _, tc := range []struct {
			name     string
			requests []string
			refused  bool
			wantNums []string
		}{
			{"insert into two tables", []string{insertRequest(nums, "p", "3"), insertRequest(people, "p", "4")}, true, []string{"1", "2"}},
			{"delete from two tables", []string{deleteRequest(nums, "p", "1"), deleteRequest(people, "p", "2")}, true, []string{"1", "2"}},
			{"one table", []string{insertRequest(nums, "p", "3"), deleteRequest(nums, "p", "1")}, false, []string{"2", "3"}},
			{"one table in two letter cases", []string{insertRequest(nums, "p", "3"), insertRequest(prefix+"Nums", "p", "4")}, false,
				[]string{"1", "2", "3", "4"}},
		} {
			t.Run(prefix+tc.name, func(t *testing.T) {
				ctx := context.Background()
				cloud := cloudemu.NewAzure()

				if _, err := cloud.BlobStorage.CreateStorageAccount(ctx, storagedriver.StorageAccountRef{Name: account}); err != nil {
					t.Fatalf("CreateStorageAccount: %v", err)
				}

				for _, table := range []string{nums, people} {
					if err := cloud.TableStorage.CreateTable(ctx, table); err != nil {
						t.Fatalf("CreateTable %s: %v", table, err)
					}

					for _, rk := range []string{"1", "2"} {
						ent := driver.Entity{"PartitionKey": "p", "RowKey": rk}
						if _, err := cloud.TableStorage.InsertEntity(ctx, table, "p", rk, ent); err != nil {
							t.Fatalf("InsertEntity %s/%s: %v", table, rk, err)
						}
					}
				}

				ts := httptest.NewServer(azureserver.New(azureserver.Drivers{TableStorage: cloud.TableStorage, BlobStorage: cloud.BlobStorage}))
				t.Cleanup(ts.Close)

				contentType, body := buildRawBatchRequests(t, tc.requests...)

				got := postRawBatch(t, strings.TrimSuffix(ts.URL+"/"+prefix, "/"), contentType, body)
				if refused := strings.Contains(got, `"code":"InvalidInput"`); refused != tc.refused {
					t.Errorf("batch response = %q, want refused = %v", got, tc.refused)
				}

				for table, want := range map[string][]string{nums: tc.wantNums, people: {"1", "2"}} {
					res, err := cloud.TableStorage.QueryEntities(ctx, table, driver.QueryOptions{})
					if err != nil {
						t.Fatalf("QueryEntities %s: %v", table, err)
					}

					var rows []string
					for _, e := range res.Entities {
						rows = append(rows, fmt.Sprint(e["RowKey"]))
					}

					if !slices.Equal(rows, want) {
						t.Errorf("rows of %s = %v, want %v", table, rows, want)
					}
				}
			})
		}
	}
}
