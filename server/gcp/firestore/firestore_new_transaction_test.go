package firestore_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The Node client (@google-cloud/firestore) never calls :beginTransaction for
// a read-write transaction. Its first read carries newTransaction and it takes
// the transaction id from the first response entry, failing with "Transaction
// ID was missing from server response" when there is none. These tests send
// the REST bodies that client sends.

const ntxName = "projects/par/databases/(default)/documents/"

const newReadWrite = `"newTransaction":{"readWrite":{}}`

// readEntry is the union of the batchGet, runQuery and runAggregationQuery
// response entry fields these tests look at.
type readEntry struct {
	Transaction string `json:"transaction"`
	Found       any    `json:"found"`
	Missing     string `json:"missing"`
	Document    any    `json:"document"`
	Result      any    `json:"result"`
}

func readEntries(t *testing.T, ts *httptest.Server, action, body string) []readEntry {
	t.Helper()

	code, out := rest(t, ts, http.MethodPost, parityDocs+":"+action, body)
	if code != http.StatusOK {
		t.Fatalf("%s %s = %d %s", action, body, code, out)
	}

	var entries []readEntry
	if err := json.Unmarshal([]byte(out), &entries); err != nil {
		t.Fatalf("decode %s response: %v: %s", action, err, out)
	}

	return entries
}

// startedTxn checks that only the first entry carries a transaction id and
// returns it.
func startedTxn(t *testing.T, what string, entries []readEntry) string {
	t.Helper()

	if len(entries) == 0 || entries[0].Transaction == "" {
		t.Fatalf("%s: no transaction id in the first entry: %+v", what, entries)
	}

	for i, e := range entries[1:] {
		if e.Transaction != "" {
			t.Errorf("%s: entry %d also has a transaction id", what, i+1)
		}
	}

	return entries[0].Transaction
}

func setN(t *testing.T, ts *httptest.Server, doc string, n int) {
	t.Helper()

	body := fmt.Sprintf(`{"fields":{"n":{"integerValue":"%d"}}}`, n)
	expectREST(t, ts, http.MethodPatch, parityDocs+"/"+doc, body, http.StatusOK, `"integerValue"`)
}

// commitN commits a write of n to doc within txn and returns the HTTP status.
func commitN(t *testing.T, ts *httptest.Server, txn, doc string, n int) (int, string) {
	t.Helper()

	body := fmt.Sprintf(`{"transaction":%q,"writes":[{"update":{"name":%q,"fields":{"n":{"integerValue":"%d"}}}}]}`,
		txn, ntxName+doc, n)

	return rest(t, ts, http.MethodPost, parityDocs+":commit", body)
}

func expectAborted(t *testing.T, what string, code int, out string) {
	t.Helper()

	if code != http.StatusConflict || !strings.Contains(out, "ABORTED") {
		t.Errorf("%s: commit = %d %s, want 409 ABORTED", what, code, out)
	}
}

func TestBatchGetNewTransaction(t *testing.T) {
	ts := newParityServer(t)
	setN(t, ts, "acct/a", 1)

	body := fmt.Sprintf(`{"documents":[%q,%q],%s}`, ntxName+"acct/a", ntxName+"acct/none", newReadWrite)
	entries := readEntries(t, ts, "batchGet", body)

	if len(entries) != 2 || entries[0].Found == nil || entries[1].Missing == "" {
		t.Fatalf("batchGet entries = %+v, want acct/a found and acct/none missing", entries)
	}

	txn := startedTxn(t, "batchGet", entries)

	if code, out := commitN(t, ts, txn, "acct/a", 2); code != http.StatusOK {
		t.Fatalf("commit in the started transaction = %d %s", code, out)
	}

	expectREST(t, ts, http.MethodGet, parityDocs+"/acct/a", "", http.StatusOK, `"integerValue":"2"`)

	// The read is recorded, so a write that lands before the commit aborts it.
	txn = startedTxn(t, "batchGet", readEntries(t, ts, "batchGet", body))
	setN(t, ts, "acct/a", 50)
	code, out := commitN(t, ts, txn, "acct/a", 3)
	expectAborted(t, "batchGet newTransaction", code, out)

	// A transaction-less batchGet still returns no transaction id.
	plain := readEntries(t, ts, "batchGet", fmt.Sprintf(`{"documents":[%q]}`, ntxName+"acct/a"))
	if len(plain) != 1 || plain[0].Transaction != "" {
		t.Errorf("plain batchGet = %+v, want one entry without a transaction", plain)
	}
}

func TestRunQueryNewTransaction(t *testing.T) {
	ts := newParityServer(t)
	setN(t, ts, "acct/a", 1)
	setN(t, ts, "acct/b", 1)

	for _, from := range []string{`{"collectionId":"acct"}`, `{"collectionId":"acct","allDescendants":true}`} {
		body := fmt.Sprintf(`{"structuredQuery":{"from":[%s]},%s}`, from, newReadWrite)
		entries := readEntries(t, ts, "runQuery", body)

		if len(entries) != 2 {
			t.Fatalf("runQuery from %s = %+v, want 2 documents", from, entries)
		}

		txn := startedTxn(t, "runQuery from "+from, entries)

		// acct/b was only read by the query; changing it must abort a commit
		// that writes acct/a.
		setN(t, ts, "acct/b", 7)
		code, out := commitN(t, ts, txn, "acct/a", 2)
		expectAborted(t, "runQuery from "+from, code, out)
	}

	// A query that matches nothing still returns the id, in an entry with no
	// document.
	empty := readEntries(t, ts, "runQuery", `{"structuredQuery":{"from":[{"collectionId":"none"}]},`+newReadWrite+`}`)
	if len(empty) != 1 || empty[0].Document != nil {
		t.Fatalf("empty runQuery = %+v, want one entry without a document", empty)
	}

	txn := startedTxn(t, "empty runQuery", empty)
	if code, out := commitN(t, ts, txn, "none/x", 1); code != http.StatusOK {
		t.Errorf("commit after an empty query = %d %s", code, out)
	}
}

func TestRunQueryInTransactionRecordsReads(t *testing.T) {
	ts := newParityServer(t)
	setN(t, ts, "acct/a", 1)
	setN(t, ts, "acct/b", 1)

	var begun struct {
		Transaction string `json:"transaction"`
	}

	_, out := rest(t, ts, http.MethodPost, parityDocs+":beginTransaction", `{}`)
	if err := json.Unmarshal([]byte(out), &begun); err != nil || begun.Transaction == "" {
		t.Fatalf("beginTransaction = %s (%v)", out, err)
	}

	body := fmt.Sprintf(`{"structuredQuery":{"from":[{"collectionId":"acct"}]},"transaction":%q}`, begun.Transaction)
	entries := readEntries(t, ts, "runQuery", body)

	if len(entries) != 2 || entries[0].Transaction != "" {
		t.Fatalf("runQuery in a begun transaction = %+v, want 2 documents and no transaction id", entries)
	}

	setN(t, ts, "acct/b", 7)
	code, out := commitN(t, ts, begun.Transaction, "acct/a", 2)
	expectAborted(t, "runQuery transaction", code, out)

	expectREST(t, ts, http.MethodPost, parityDocs+":runQuery",
		`{"structuredQuery":{"from":[{"collectionId":"acct"}]},"transaction":"Ym9ndXM="}`,
		http.StatusBadRequest, "transaction")
}

func TestRunAggregationQueryNewTransaction(t *testing.T) {
	ts := newParityServer(t)
	setN(t, ts, "acct/a", 1)

	body := `{"structuredAggregationQuery":{"structuredQuery":{"from":[{"collectionId":"acct"}]},` +
		`"aggregations":[{"alias":"c","count":{}}]},` + newReadWrite + `}`
	entries := readEntries(t, ts, "runAggregationQuery", body)

	if len(entries) != 1 || !strings.Contains(fmt.Sprint(entries[0].Result), "integerValue:1") {
		t.Fatalf("runAggregationQuery = %+v, want a count of 1", entries)
	}

	txn := startedTxn(t, "runAggregationQuery", entries)

	setN(t, ts, "acct/a", 5)
	code, out := commitN(t, ts, txn, "stats/acct", 1)
	expectAborted(t, "runAggregationQuery newTransaction", code, out)
}

func TestReadRejectsTransactionWithNewTransaction(t *testing.T) {
	ts := newParityServer(t)
	both := `"transaction":"Ym9ndXM=",` + newReadWrite

	for action, body := range map[string]string{
		"batchGet": fmt.Sprintf(`{"documents":[%q],%s}`, ntxName+"acct/a", both),
		"runQuery": `{"structuredQuery":{"from":[{"collectionId":"acct"}]},` + both + `}`,
		"runAggregationQuery": `{"structuredAggregationQuery":{"structuredQuery":{"from":[{"collectionId":"acct"}]},` +
			`"aggregations":[{"count":{}}]},` + both + `}`,
	} {
		expectREST(t, ts, http.MethodPost, parityDocs+":"+action, body, http.StatusBadRequest, "newTransaction")
	}
}
