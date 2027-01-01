package firestore

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"slices"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/firestorevalue"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

// transactionIDBytes is the length of the random token BeginTransaction mints.
const transactionIDBytes = 16

// transactionTTL bounds how long a transaction stays open, so a client that
// never commits or rolls back leaks nothing.
const transactionTTL = 5 * time.Minute

// transactionRead is a document as a transaction saw it: whether it existed
// and, if so, its commit time.
type transactionRead struct {
	existed    bool
	updateTime time.Time
}

// transaction is an open transaction: its database, its mode and what it has
// read.
type transaction struct {
	database string // firestorevalue.DatabaseKey of the database it was begun on
	readOnly bool
	reads    map[driver.FirestoreDocument]transactionRead
	started  time.Time
}

// record keeps the state of a document as the transaction first saw it, so a
// later read cannot hide a change in between. A nil or read-only transaction
// records nothing.
func (tx *transaction) record(doc driver.FirestoreDocument, item map[string]any) {
	if tx == nil || tx.readOnly {
		return
	}

	if _, seen := tx.reads[doc]; !seen {
		tx.reads[doc] = transactionRead{existed: item != nil, updateTime: updateTime(item)}
	}
}

// BeginTransaction opens a transaction and sweeps the expired ones.
func (m *Mock) BeginTransaction(_ context.Context, project, database string) (string, error) {
	return m.beginTransaction(project, database, false)
}

// BeginReadOnlyTransaction opens a transaction that records no reads.
func (m *Mock) BeginReadOnlyTransaction(_ context.Context, project, database string) (string, error) {
	return m.beginTransaction(project, database, true)
}

func (m *Mock) beginTransaction(project, database string, readOnly bool) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.checkDatabase(project, database); err != nil {
		return "", err
	}

	id, _ := m.startTransaction(firestorevalue.DatabaseKey(project, database), readOnly)

	return id, nil
}

// startTransaction opens a transaction on a database that exists. Caller must
// hold m.mu.
func (m *Mock) startTransaction(database string, readOnly bool) (string, *transaction) {
	buf := make([]byte, transactionIDBytes)
	_, _ = rand.Read(buf) // crypto/rand.Read never fails

	id := base64.StdEncoding.EncodeToString(buf)
	now := m.opts.Clock.Now()

	for k, tx := range m.transactions {
		if now.Sub(tx.started) > transactionTTL {
			delete(m.transactions, k)
		}
	}

	if m.transactions == nil {
		m.transactions = make(map[string]*transaction)
	}

	tx := &transaction{
		database: database,
		readOnly: readOnly,
		reads:    make(map[driver.FirestoreDocument]transactionRead),
		started:  now,
	}
	m.transactions[id] = tx

	return id, tx
}

// RollbackTransaction drops a transaction. Writes are staged by the client
// until Commit, so there is nothing to undo.
func (m *Mock) RollbackTransaction(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	delete(m.transactions, id)

	return nil
}

// openTransaction returns the transaction behind a token, or nil for an empty
// token. A token that was never issued for the database, or whose transaction
// ended, expired or was open when the state was restored, is an error. Caller
// must hold m.mu.
func (m *Mock) openTransaction(id, database string) (*transaction, error) {
	if id == "" {
		return nil, nil
	}

	tx, ok := m.transactions[id]
	if !ok || tx.database != database || m.opts.Clock.Now().Sub(tx.started) > transactionTTL {
		return nil, cerrors.New(cerrors.InvalidArgument, "The referenced transaction has expired or is no longer valid.")
	}

	return tx, nil
}

// readTransaction returns the transaction a read belongs to: the open one
// behind id, a new one when start is set, or nil. started is the token of a
// new one. Call it once the read cannot fail, so no transaction is left
// behind. Caller must hold m.mu.
func (m *Mock) readTransaction(
	id string, start *driver.FirestoreTransactionOptions, database string,
) (tx *transaction, started string, err error) {
	switch {
	case start == nil:
		tx, err = m.openTransaction(id, database)

		return tx, "", err
	case id != "":
		return nil, "", cerrors.New(cerrors.InvalidArgument, "Only one of transaction and newTransaction may be set.")
	default:
		started, tx = m.startTransaction(database, start.ReadOnly)

		return tx, started, nil
	}
}

// recordQuery adds the documents a query selected to its transaction and
// returns the token of the transaction it opened. items are the copies the
// query worked on, so a write since then is a conflict. A document that starts
// matching the query later is not tracked.
func (m *Mock) recordQuery(q *driver.FirestoreQuery, items []map[string]any) (string, error) {
	if q.Transaction == "" && q.NewTransaction == nil {
		return "", nil
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.checkDatabase(q.Project, q.Database); err != nil {
		return "", err
	}

	tx, started, err := m.readTransaction(q.Transaction, q.NewTransaction, firestorevalue.DatabaseKey(q.Project, q.Database))
	if err != nil {
		return "", err
	}

	for _, item := range items {
		tx.record(matchedDocument(item), item)
	}

	return started, nil
}

// ReadDocuments reads documents at one point in time and records them in the
// transaction, when there is one.
//
//nolint:gocritic // hugeParam: the read is a value like every other driver input.
func (m *Mock) ReadDocuments(ctx context.Context, read driver.FirestoreRead) (*driver.FirestoreReadResult, error) {
	res, found, err := m.readDocuments(&read)
	if err != nil {
		return nil, err
	}

	for table, n := range found {
		m.emitMetric(ctx, metricReads, float64(n), map[string]string{labelCollection: table})
	}

	return res, nil
}

// readDocuments also counts the documents found per collection.
func (m *Mock) readDocuments(read *driver.FirestoreRead) (res *driver.FirestoreReadResult, found map[string]int, err error) {
	database := firestorevalue.DatabaseKey(read.Project, read.Database)

	m.mu.Lock() // the reads are recorded with the state they saw
	defer m.mu.Unlock()

	docs, err := m.documentsToRead(read)
	if err != nil {
		return nil, nil, err
	}

	tx, started, err := m.readTransaction(read.Transaction, read.NewTransaction, database)
	if err != nil {
		return nil, nil, err
	}

	res = &driver.FirestoreReadResult{
		Documents: docs, Items: make([]map[string]any, len(docs)), ReadTime: m.readTime(), Transaction: started,
	}
	found = map[string]int{}

	for i, doc := range docs {
		table := firestorevalue.CollectionKey(read.Project, read.Database, doc.Collection)
		item := m.document(table, doc.ID)

		tx.record(doc, item)

		if item != nil {
			found[table]++
			res.Items[i] = copyItem(item)
		}
	}

	return res, found, nil
}

// endTransaction ends a commit's transaction. It refuses writes in a read-only
// one and checks that every document it read is as it was: otherwise the commit
// would apply writes computed from stale data. Caller must hold m.mu.
func (m *Mock) endTransaction(commit *driver.FirestoreCommit, database string) error {
	tx, err := m.openTransaction(commit.Transaction, database)
	if tx == nil {
		return err
	}

	// A client retries a failed commit in a new transaction.
	delete(m.transactions, commit.Transaction)

	if tx.readOnly && len(commit.Writes) > 0 {
		return cerrors.New(cerrors.InvalidArgument, "Cannot modify entities in a read-only transaction.")
	}

	for doc, seen := range tx.reads {
		item := m.document(firestorevalue.CollectionKey(commit.Project, commit.Database, doc.Collection), doc.ID)
		if (item != nil) != seen.existed || !updateTime(item).Equal(seen.updateTime) {
			return cerrors.New(cerrors.Aborted,
				"transaction aborted: document changed since it was read in this transaction: "+
					documentName(commit.Project, commit.Database, doc))
		}
	}

	return nil
}

// updateTime is the commit time of a stored document, or the zero time for a
// missing one and for one written without a commit.
func updateTime(item map[string]any) time.Time {
	t, _ := item[firestorevalue.KeyUpdateTime].(time.Time)

	return t
}

// documentsToRead checks the database and the names of a read and returns its
// documents. Caller must hold m.mu.
func (m *Mock) documentsToRead(read *driver.FirestoreRead) ([]driver.FirestoreDocument, error) {
	if err := m.checkDatabase(read.Project, read.Database); err != nil {
		return nil, err
	}

	if len(read.Names) > 0 {
		return documentsNamed(read.Project, read.Database, read.Names...)
	}

	return slices.Clone(read.Documents), nil
}
