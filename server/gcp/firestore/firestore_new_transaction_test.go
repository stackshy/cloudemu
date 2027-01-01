package firestore_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	gcpfirestore "cloud.google.com/go/firestore"
)

// The Node client (@google-cloud/firestore) never calls :beginTransaction for
// a read-write transaction. Its first read carries newTransaction and it takes
// the transaction id from the first response entry, failing with "Transaction
// ID was missing from server response" when there is none. These tests send
// the REST bodies that client sends.

const ntxName = "projects/par/databases/(default)/documents/"

const (
	newReadWrite = `"newTransaction":{"readWrite":{}}`
	newReadOnly  = `"newTransaction":{"readOnly":{}}`
)

// readEntry is the union of the batchGet, runQuery and runAggregationQuery
// response entry fields these tests look at.
type readEntry struct {
	Transaction string `json:"transaction"`
	Found       any    `json:"found"`
	Missing     string `json:"missing"`
	Document    any    `json:"document"`
	Result      any    `json:"result"`
	ReadTime    string `json:"readTime"`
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

// readsOfAcct returns, by action, a body that reads acct/a with the given
// consistency selector.
func readsOfAcct(selector string) map[string]string {
	return map[string]string{
		"batchGet": fmt.Sprintf(`{"documents":[%q],%s}`, ntxName+"acct/a", selector),
		"runQuery": `{"structuredQuery":{"from":[{"collectionId":"acct"}]},` + selector + `}`,
		"runAggregationQuery": `{"structuredAggregationQuery":{"structuredQuery":{"from":[{"collectionId":"acct"}]},` +
			`"aggregations":[{"count":{}}]},` + selector + `}`,
	}
}

func inTxn(txn string) string { return fmt.Sprintf(`"transaction":%q`, txn) }

func beginTxn(t *testing.T, ts *httptest.Server, body string) string {
	t.Helper()

	var begun struct {
		Transaction string `json:"transaction"`
	}

	_, out := rest(t, ts, http.MethodPost, parityDocs+":beginTransaction", body)
	if err := json.Unmarshal([]byte(out), &begun); err != nil || begun.Transaction == "" {
		t.Fatalf("beginTransaction %s = %s (%v)", body, out, err)
	}

	return begun.Transaction
}

// expectOnlyTxn checks that the first entry of a runQuery answer holds the
// transaction id and no other field.
func expectOnlyTxn(t *testing.T, ts *httptest.Server, body string) {
	t.Helper()

	_, out := rest(t, ts, http.MethodPost, parityDocs+":runQuery", body)

	var entries []map[string]any
	if err := json.Unmarshal([]byte(out), &entries); err != nil {
		t.Fatalf("decode runQuery response: %v: %s", err, out)
	}

	if len(entries) == 0 || len(entries[0]) != 1 || entries[0]["transaction"] == nil {
		t.Errorf("runQuery %s = %s, want a first entry with only the transaction", body, out)
	}

	for i := 1; i < len(entries); i++ {
		if entries[i]["readTime"] == nil {
			t.Errorf("runQuery entry %d = %v, want a readTime", i, entries[i])
		}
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

	// A batchGet of no documents still returns the id.
	startedTxn(t, "empty batchGet", readEntries(t, ts, "batchGet", `{`+newReadWrite+`}`))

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

		if len(entries) != 3 || entries[1].Document == nil || entries[2].Document == nil {
			t.Fatalf("runQuery from %s = %+v, want the transaction id and 2 documents", from, entries)
		}

		txn := startedTxn(t, "runQuery from "+from, entries)
		expectOnlyTxn(t, ts, body)

		// acct/b was only read by the query; changing it must abort a commit
		// that writes acct/a.
		setN(t, ts, "acct/b", 7)
		code, out := commitN(t, ts, txn, "acct/a", 2)
		expectAborted(t, "runQuery from "+from, code, out)
	}

	// A query that matches nothing returns the id, then an entry with only the
	// readTime, which the Node client needs to build a snapshot.
	none := `{"structuredQuery":{"from":[{"collectionId":"none"}]},` + newReadWrite + `}`
	expectOnlyTxn(t, ts, none)

	empty := readEntries(t, ts, "runQuery", none)
	if len(empty) != 2 || empty[1].Document != nil || empty[1].ReadTime == "" {
		t.Fatalf("empty runQuery = %+v, want the transaction id and then a readTime", empty)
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

	txn := beginTxn(t, ts, `{}`)
	body := readsOfAcct(inTxn(txn))["runQuery"]
	entries := readEntries(t, ts, "runQuery", body)

	if len(entries) != 2 || entries[0].Transaction != "" {
		t.Fatalf("runQuery in a begun transaction = %+v, want 2 documents and no transaction id", entries)
	}

	setN(t, ts, "acct/b", 7)
	code, out := commitN(t, ts, txn, "acct/a", 2)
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
	for action, body := range readsOfAcct(inTxn("Ym9ndXM=") + "," + newReadWrite) {
		expectREST(t, ts, http.MethodPost, parityDocs+":"+action, body, http.StatusBadRequest, "newTransaction")
	}
}

// TestSecondReadKeepsConflict reads a document, lets another client write it
// and reads it again in the same transaction: the commit is still aborted.
func TestSecondReadKeepsConflict(t *testing.T) {
	ts := newParityServer(t)
	setN(t, ts, "acct/a", 1)

	for action := range readsOfAcct("") {
		txn := beginTxn(t, ts, `{}`)
		reads := readsOfAcct(inTxn(txn))

		readEntries(t, ts, "batchGet", reads["batchGet"])
		setN(t, ts, "acct/a", 2)
		readEntries(t, ts, action, reads[action])

		code, out := commitN(t, ts, txn, "acct/a", 3)
		expectAborted(t, action+" after a conflicting write", code, out)
	}
}

func TestReadOnlyTransactionIsNotAborted(t *testing.T) {
	ts := newParityServer(t)
	setN(t, ts, "acct/a", 1)

	finish := func(txn string) {
		t.Helper()

		// A later read in the same transaction is not recorded either.
		readEntries(t, ts, "runQuery", readsOfAcct(inTxn(txn))["runQuery"])
		setN(t, ts, "acct/a", 2)
		expectREST(t, ts, http.MethodPost, parityDocs+":commit", "{"+inTxn(txn)+"}", http.StatusOK, "commitTime")
	}

	for action, body := range readsOfAcct(newReadOnly) {
		finish(startedTxn(t, action, readEntries(t, ts, action, body)))
	}

	for action := range readsOfAcct("") {
		txn := beginTxn(t, ts, `{"options":{"readOnly":{}}}`)
		readEntries(t, ts, action, readsOfAcct(inTxn(txn))[action])
		finish(txn)
	}

	// The read-write mode still records.
	txn := beginTxn(t, ts, `{"options":{"readWrite":{}}}`)
	readEntries(t, ts, "runQuery", readsOfAcct(inTxn(txn))["runQuery"])
	setN(t, ts, "acct/a", 3)
	code, out := commitN(t, ts, txn, "acct/a", 4)
	expectAborted(t, "read-write transaction", code, out)
}

// expectWriteRefused commits a write in a read-only transaction and checks that
// it is refused and leaves acct/a at n=1.
func expectWriteRefused(t *testing.T, ts *httptest.Server, what, txn string) {
	t.Helper()

	code, out := commitN(t, ts, txn, "acct/a", 9)
	if code != http.StatusBadRequest || !strings.Contains(out, "INVALID_ARGUMENT") ||
		!strings.Contains(out, "Cannot modify entities in a read-only transaction.") {
		t.Errorf("%s: commit of a write = %d %s, want 400 INVALID_ARGUMENT", what, code, out)
	}

	expectREST(t, ts, http.MethodGet, parityDocs+"/acct/a", "", http.StatusOK, `"integerValue":"1"`)
}

func TestReadOnlyTransactionRefusesWrites(t *testing.T) {
	ts := newParityServer(t)
	setN(t, ts, "acct/a", 1)

	begin := `{"options":{"readOnly":{}}}`
	expectWriteRefused(t, ts, "beginTransaction", beginTxn(t, ts, begin))
	expectREST(t, ts, http.MethodPost, parityDocs+":commit", "{"+inTxn(beginTxn(t, ts, begin))+"}",
		http.StatusOK, "commitTime")

	for action, body := range readsOfAcct(newReadOnly) {
		expectWriteRefused(t, ts, action, startedTxn(t, action, readEntries(t, ts, action, body)))
	}
}

// TestEmptyNewTransactionIsReadOnly starts a transaction with a newTransaction
// that selects no mode: another client's write does not abort it, and it may
// not write.
func TestEmptyNewTransactionIsReadOnly(t *testing.T) {
	for action, body := range readsOfAcct(`"newTransaction":{}`) {
		t.Run(action, func(t *testing.T) {
			ts := newParityServer(t)
			setN(t, ts, "acct/a", 0)

			empty := startedTxn(t, action, readEntries(t, ts, action, body))
			writing := startedTxn(t, action, readEntries(t, ts, action, body))

			setN(t, ts, "acct/a", 1)
			expectREST(t, ts, http.MethodPost, parityDocs+":commit", "{"+inTxn(empty)+"}", http.StatusOK, "commitTime")
			expectWriteRefused(t, ts, action, writing)
		})
	}
}

func TestReadWriteNewTransactionAborts(t *testing.T) {
	for action, body := range readsOfAcct(newReadWrite) {
		t.Run(action, func(t *testing.T) {
			ts := newParityServer(t)
			setN(t, ts, "acct/a", 1)

			txn := startedTxn(t, action, readEntries(t, ts, action, body))
			setN(t, ts, "acct/a", 2)

			code, out := commitN(t, ts, txn, "acct/a", 3)
			expectAborted(t, action, code, out)
		})
	}
}

// TestBeginTransactionDefaultsToReadWrite checks that, unlike newTransaction,
// :beginTransaction without a mode opens a read-write transaction.
func TestBeginTransactionDefaultsToReadWrite(t *testing.T) {
	for _, body := range []string{``, `{}`, `{"options":{}}`} {
		ts := newParityServer(t)
		setN(t, ts, "acct/a", 1)

		if code, out := commitN(t, ts, beginTxn(t, ts, body), "acct/a", 2); code != http.StatusOK {
			t.Errorf("begun with %q: commit of a write = %d %s, want 200", body, code, out)
		}

		txn := beginTxn(t, ts, body)
		readEntries(t, ts, "batchGet", readsOfAcct(inTxn(txn))["batchGet"])
		setN(t, ts, "acct/a", 3)

		code, out := commitN(t, ts, txn, "acct/a", 4)
		expectAborted(t, fmt.Sprintf("begun with %q", body), code, out)
	}
}

func TestReadOnlyReadTimeIsUnimplemented(t *testing.T) {
	ts := newParityServer(t)
	setN(t, ts, "acct/a", 1)

	const readOnlyAt = `{"readOnly":{"readTime":"2020-01-01T00:00:00Z"}}`

	bodies := readsOfAcct(`"newTransaction":` + readOnlyAt)
	bodies["beginTransaction"] = `{"options":` + readOnlyAt + `}`

	for action, body := range bodies {
		expectREST(t, ts, http.MethodPost, parityDocs+":"+action, body, http.StatusNotImplemented, "UNIMPLEMENTED")
	}
}

// TestFirestoreReadOnlyTransaction runs the Go client's read-only transaction,
// which begins with :beginTransaction and ends with an empty :commit.
func TestFirestoreReadOnlyTransaction(t *testing.T) {
	ctx, client, _ := newDBClient(t, "accounts")
	coll := client.Collection("accounts")

	if _, err := coll.Doc("a").Set(ctx, map[string]any{"n": 1}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	attempts := 0

	err := client.RunTransaction(ctx, func(ctx context.Context, tx *gcpfirestore.Transaction) error {
		attempts++

		if _, err := tx.Documents(coll).GetAll(); err != nil {
			return err
		}

		if _, err := tx.Get(coll.Doc("a")); err != nil {
			return err
		}

		_, err := coll.Doc("a").Set(ctx, map[string]any{"n": 2})

		return err
	}, gcpfirestore.ReadOnly, gcpfirestore.MaxAttempts(2))
	if err != nil || attempts != 1 {
		t.Errorf("read-only RunTransaction = %v after %d attempts, want success after 1", err, attempts)
	}
}
