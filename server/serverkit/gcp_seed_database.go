package serverkit

import (
	"context"
	"fmt"
	"maps"
	"sync"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/firestorevalue"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
)

type firestoreSeedStore interface {
	dbdriver.Database
	dbdriver.FirestoreDocuments
}

// gcpSeedDatabase adapts provider-agnostic table fixtures to the table keys and
// document IDs the Firestore REST handler uses. The handler namespaces every
// collection by project and database and keys documents on firestorevalue.KeyID;
// fixture tables carry a bare collection name and a user field for their key.
type gcpSeedDatabase struct {
	firestoreSeedStore
	project       string
	mu            sync.Mutex
	partitionKeys map[string]string
}

var _ dbdriver.Database = (*gcpSeedDatabase)(nil)

func newGCPSeedDatabase(database firestoreSeedStore, project string) *gcpSeedDatabase {
	return &gcpSeedDatabase{
		firestoreSeedStore: database,
		project:            project,
		partitionKeys:      make(map[string]string),
	}
}

func (d *gcpSeedDatabase) tableKey(name string) string {
	return d.project + "\x00" + dbdriver.FirestoreDefaultDatabase + "\x00" + name
}

func (d *gcpSeedDatabase) CreateTable(ctx context.Context, cfg dbdriver.TableConfig) error {
	if cfg.SortKey != "" {
		return fmt.Errorf(
			"firestore seed collection %q cannot use sort key %q: Firestore documents have a single document ID",
			cfg.Name, cfg.SortKey,
		)
	}

	table := cfg.Name
	partitionKey := cfg.PartitionKey
	cfg.Name = d.tableKey(cfg.Name)
	cfg.PartitionKey = firestorevalue.KeyID

	d.mu.Lock()
	defer d.mu.Unlock()

	err := d.firestoreSeedStore.CreateTable(ctx, cfg)
	if err == nil {
		d.partitionKeys[table] = partitionKey
	} else if cerrors.IsAlreadyExists(err) {
		if _, mapped := d.partitionKeys[table]; !mapped {
			d.partitionKeys[table] = partitionKey
		}
	}

	return err
}

func (d *gcpSeedDatabase) PutItem(ctx context.Context, table string, item map[string]any) error {
	d.mu.Lock()
	partitionKey, ok := d.partitionKeys[table]
	d.mu.Unlock()

	if !ok {
		return fmt.Errorf("firestore seed collection %q has not been created", table)
	}

	value, ok := item[partitionKey]
	if !ok || value == nil {
		return fmt.Errorf("firestore seed item in collection %q is missing partition key %q", table, partitionKey)
	}

	id := fmt.Sprint(value)
	if id == "" {
		return fmt.Errorf("firestore seed item in collection %q has an empty partition key %q", table, partitionKey)
	}
	if err := firestorevalue.ValidateID(id); err != nil {
		return fmt.Errorf(
			"firestore seed item in collection %q has invalid partition key %q: %w",
			table, partitionKey, err,
		)
	}

	item = maps.Clone(item)
	if item == nil {
		item = make(map[string]any)
	}

	_, err := d.Commit(ctx, dbdriver.FirestoreCommit{
		Project:  d.project,
		Database: dbdriver.FirestoreDefaultDatabase,
		Writes: []dbdriver.FirestoreWrite{{
			FirestoreDocument: dbdriver.FirestoreDocument{Collection: table, ID: id},
			Kind:              dbdriver.FirestoreUpdate,
			Fields:            item,
		}},
	})
	if err != nil {
		return fmt.Errorf("firestore seed item in collection %q: %w", table, err)
	}

	return nil
}
