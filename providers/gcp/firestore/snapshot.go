package firestore

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// snapshotVersion marks snapshots whose documents carry value kinds and that
// record the named databases.
const snapshotVersion = 2

// tableNameParts is the project, database and collection path of a table name.
const tableNameParts = 3

// AdminState is the admin API's resource records (databases, indexes, fields),
// saved and restored together with the documents.
type AdminState interface {
	ExportState() (json.RawMessage, error)
	ImportState(data json.RawMessage) error
}

// RegisterAdminState attaches the admin records to this store's snapshots. A
// blob restored before registration is applied now.
func (m *Mock) RegisterAdminState(s AdminState) {
	m.mu.Lock()
	m.admin = s
	pending := m.adminBlob
	m.mu.Unlock()

	if pending != nil {
		// A blob that cannot be applied leaves the admin records empty rather
		// than failing server construction.
		_ = s.ImportState(pending)
	}
}

// firestoreSnapshot is the full serialized state of the Firestore mock: every
// collection keyed by name, each with its config (including composite indexes),
// documents, TTL/listener configuration, snapshot records, sequence counter,
// and labels, plus the named databases and the admin records.
type firestoreSnapshot struct {
	Version     int                            `json:"version,omitempty"`
	Collections map[string]*collectionSnapshot `json:"collections,omitempty"`
	Databases   []string                       `json:"databases,omitempty"`
	Admin       json.RawMessage                `json:"admin,omitempty"`
}

type collectionSnapshot struct {
	Config    driver.TableConfig               `json:"config"`
	Documents map[string]map[string]typedValue `json:"documents,omitempty"`
	// Items is the untyped form older snapshots used; only read.
	Items         map[string]json.RawMessage `json:"items,omitempty"`
	TTLConfig     driver.TTLConfig           `json:"ttlConfig,omitempty"`
	StreamConfig  driver.StreamConfig        `json:"streamConfig,omitempty"`
	StreamRecords []driver.StreamRecord      `json:"streamRecords,omitempty"`
	SeqCounter    int64                      `json:"seqCounter,omitempty"`
	Labels        map[string]string          `json:"labels,omitempty"`
}

// adminExport returns the admin records, or the restored blob nothing has
// claimed yet. It takes no lock while calling into the admin API.
func (m *Mock) adminExport() (json.RawMessage, error) {
	m.mu.RLock()
	admin, blob := m.admin, m.adminBlob
	m.mu.RUnlock()

	if admin == nil {
		return blob, nil
	}

	return admin.ExportState()
}

// Snapshot captures every collection's full state as JSON. includeAssets is
// unused: Firestore documents are the resource, so they are always captured.
func (m *Mock) Snapshot(_ context.Context, _ bool) (json.RawMessage, error) {
	admin, err := m.adminExport()
	if err != nil {
		return nil, fmt.Errorf("firestore: admin state: %w", err)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	snap := firestoreSnapshot{
		Version:     snapshotVersion,
		Collections: make(map[string]*collectionSnapshot, len(m.collections)),
		Databases:   m.databaseList(),
		Admin:       admin,
	}

	for name, cd := range m.collections {
		docs := map[string]map[string]typedValue{}

		for key, item := range cd.items.All() {
			if docs[key], err = encodeItem(item); err != nil {
				return nil, fmt.Errorf("firestore: encode document: %w", err)
			}
		}

		snap.Collections[name] = &collectionSnapshot{
			Config:        cd.config,
			Documents:     docs,
			TTLConfig:     cd.ttlConfig,
			StreamConfig:  cd.streamConfig,
			StreamRecords: cd.streamRecords,
			SeqCounter:    cd.seqCounter.Load(),
			Labels:        cd.labels,
		}
	}

	return json.Marshal(snap)
}

// Restore rebuilds every collection under its original name and document keys,
// with every value in its original type.
func (m *Mock) Restore(_ context.Context, data json.RawMessage) error {
	var snap firestoreSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("firestore: parse snapshot: %w", err)
	}

	collections := make(map[string]*collectionData, len(snap.Collections))

	for name, cs := range snap.Collections {
		cd, err := cs.restore()
		if err != nil {
			return fmt.Errorf("firestore: restore documents: %w", err)
		}

		collections[name] = cd
	}

	admin := m.restoreState(&snap, collections)
	if admin != nil && snap.Admin != nil {
		if err := admin.ImportState(snap.Admin); err != nil {
			return fmt.Errorf("firestore: admin state: %w", err)
		}
	}

	return nil
}

// restoreState installs the restored collections and databases, returning the
// registered admin state.
func (m *Mock) restoreState(snap *firestoreSnapshot, collections map[string]*collectionData) AdminState {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.databases == nil {
		m.databases = make(map[string]bool, len(snap.Databases))
	}

	for _, key := range snap.Databases {
		m.databases[key] = true
	}

	for name, cd := range collections {
		m.collections[name] = cd

		// An older snapshot did not record databases; serve every one it has
		// documents for.
		parts := strings.SplitN(name, tableSep, tableNameParts)
		if snap.Version < snapshotVersion && len(parts) == tableNameParts && parts[1] != defaultDatabaseID {
			m.databases[databaseKey(parts[0], parts[1])] = true
		}
	}

	m.adminBlob = snap.Admin

	return m.admin
}

func (cs *collectionSnapshot) restore() (*collectionData, error) {
	cd := &collectionData{
		config:        cs.Config,
		items:         memstore.New[map[string]any](),
		ttlConfig:     cs.TTLConfig,
		streamConfig:  cs.StreamConfig,
		streamRecords: cs.StreamRecords,
		labels:        cs.Labels,
	}
	cd.seqCounter.Store(cs.SeqCounter)

	for key, raw := range cs.Items {
		item, err := decodeLegacyItem(raw)
		if err != nil {
			return nil, err
		}

		cd.items.Set(key, item)
	}

	for key, doc := range cs.Documents {
		item, err := decodeItem(doc)
		if err != nil {
			return nil, err
		}

		cd.items.Set(key, item)
	}

	return cd, nil
}
