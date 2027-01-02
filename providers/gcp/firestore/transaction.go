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

// transaction is an open transaction: its database and what it has read.
type transaction struct {
	database string // firestorevalue.DatabaseKey of the database it was begun on
	reads    map[driver.FirestoreDocument]transactionRead
	started  time.Time
}

// BeginTransaction opens a transaction and sweeps the expired ones.
func (m *Mock) BeginTransaction(_ context.Context, project, database string) (string, error) {
	buf := make([]byte, transactionIDBytes)
	_, _ = rand.Read(buf) // crypto/rand.Read never fails

	id := base64.StdEncoding.EncodeToString(buf)

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.checkDatabase(project, database); err != nil {
		return "", err
	}

	now := m.opts.Clock.Now()

	for k, tx := range m.transactions {
		if now.Sub(tx.started) > transactionTTL {
			delete(m.transactions, k)
		}
	}

	if m.transactions == nil {
		m.transactions = make(map[string]*transaction)
	}

	m.transactions[id] = &transaction{
		database: firestorevalue.DatabaseKey(project, database),
		reads:    make(map[driver.FirestoreDocument]transactionRead),
		started:  now,
	}

	return id, nil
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

// ReadDocuments reads documents at one point in time and records them in the
// transaction, when there is one.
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

	tx, err := m.openTransaction(read.Transaction, database)
	if err != nil {
		return nil, nil, err
	}

	res = &driver.FirestoreReadResult{Documents: docs, Items: make([]map[string]any, len(docs)), ReadTime: m.readTime()}
	found = map[string]int{}

	for i, doc := range docs {
		table := firestorevalue.CollectionKey(read.Project, read.Database, doc.Collection)
		item := m.document(table, doc.ID)

		if tx != nil {
			tx.reads[doc] = transactionRead{existed: item != nil, updateTime: updateTime(item)}
		}

		if item != nil {
			found[table]++
			res.Items[i] = copyItem(item)
		}
	}

	return res, found, nil
}

// endTransaction ends a commit's transaction and checks that every document it
// read is as it was: otherwise the commit would apply writes computed from
// stale data. Caller must hold m.mu.
func (m *Mock) endTransaction(commit *driver.FirestoreCommit, database string) error {
	tx, err := m.openTransaction(commit.Transaction, database)
	if tx == nil {
		return err
	}

	// A client retries a failed commit in a new transaction.
	delete(m.transactions, commit.Transaction)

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
