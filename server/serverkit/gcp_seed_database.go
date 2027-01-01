package serverkit

import (
	"context"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"unicode/utf8"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/firestorevalue"
	"github.com/stackshy/cloudemu/v2/seed"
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
	project string
}

var (
	_ dbdriver.Database = (*gcpSeedDatabase)(nil)
	_ seed.TableSeeder  = (*gcpSeedDatabase)(nil)
)

func newGCPSeedDatabase(database firestoreSeedStore, project string) *gcpSeedDatabase {
	return &gcpSeedDatabase{
		firestoreSeedStore: database,
		project:            project,
	}
}

// SeedTable maps one provider-agnostic fixture table onto a namespaced
// Firestore collection and commits each document through the provider path.
func (d *gcpSeedDatabase) SeedTable(ctx context.Context, table seed.Table, ignoreExisting bool) error {
	collection := firestorevalue.CollectionKey(
		d.project, dbdriver.FirestoreDefaultDatabase, table.Name,
	)
	cfg := dbdriver.TableConfig{Name: collection, PartitionKey: firestorevalue.KeyID}

	if err := d.firestoreSeedStore.CreateTable(ctx, cfg); err != nil &&
		(!ignoreExisting || !cerrors.IsAlreadyExists(err)) {
		return err
	}

	for i, item := range table.Items {
		id, err := firestoreSeedDocumentID(table, item)
		if err != nil {
			return err
		}

		_, err = d.firestoreSeedStore.Commit(ctx, dbdriver.FirestoreCommit{
			Project:  d.project,
			Database: dbdriver.FirestoreDefaultDatabase,
			Writes: []dbdriver.FirestoreWrite{{
				FirestoreDocument: dbdriver.FirestoreDocument{Collection: table.Name, ID: id},
				Kind:              dbdriver.FirestoreUpdate,
				Fields:            maps.Clone(item),
			}},
		})
		if err != nil {
			return fmt.Errorf("firestore seed collection %q item %d: %w", table.Name, i, err)
		}
	}

	return nil
}

func firestoreSeedDocumentID(table seed.Table, item map[string]any) (string, error) {
	partition, err := firestoreSeedKey(table, item, table.PartitionKey, "partition")
	if err != nil {
		return "", err
	}

	if table.SortKey == "" {
		if validateErr := firestorevalue.ValidateID(partition); validateErr != nil {
			return "", cerrors.Newf(cerrors.InvalidArgument,
				"firestore seed item in collection %q has invalid partition key %q: %s",
				table.Name, table.PartitionKey, cerrors.Message(validateErr))
		}

		return partition, nil
	}

	sort, err := firestoreSeedKey(table, item, table.SortKey, "sort")
	if err != nil {
		return "", err
	}

	id := "k:" + escapeFirestoreSeedKey(partition) + "." + escapeFirestoreSeedKey(sort)
	if err := firestorevalue.ValidateID(id); err != nil {
		return "", cerrors.Newf(cerrors.InvalidArgument,
			"firestore seed item in collection %q has invalid composite document ID: %s",
			table.Name, cerrors.Message(err))
	}

	return id, nil
}

func firestoreSeedKey(table seed.Table, item map[string]any, key, role string) (string, error) {
	value, ok := item[key]
	if !ok || value == nil {
		return "", cerrors.Newf(cerrors.InvalidArgument,
			"firestore seed item in collection %q is missing %s key %q", table.Name, role, key)
	}

	encoded, err := firestoreSeedScalar(value)
	if err != nil {
		return "", cerrors.Newf(cerrors.InvalidArgument,
			"firestore seed item in collection %q has unsupported %s key %q: %s",
			table.Name, role, key, cerrors.Message(err))
	}

	if encoded == "" {
		return "", cerrors.Newf(cerrors.InvalidArgument,
			"firestore seed item in collection %q has an empty %s key %q", table.Name, role, key)
	}

	if !utf8.ValidString(encoded) {
		return "", cerrors.Newf(cerrors.InvalidArgument,
			"firestore seed item in collection %q has a %s key %q that is not valid UTF-8",
			table.Name, role, key)
	}

	return encoded, nil
}

func firestoreSeedScalar(value any) (string, error) {
	switch v := value.(type) {
	case string:
		return v, nil
	case bool:
		return strconv.FormatBool(v), nil
	case float32:
		return strconv.FormatFloat(float64(v), 'f', -1, 32), nil
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64), nil
	}

	if encoded, ok := firestoreSeedSignedInteger(value); ok {
		return encoded, nil
	}

	if encoded, ok := firestoreSeedUnsignedInteger(value); ok {
		return encoded, nil
	}

	return "", cerrors.Newf(cerrors.InvalidArgument, "got %T", value)
}

func firestoreSeedSignedInteger(value any) (string, bool) {
	switch v := value.(type) {
	case int:
		return strconv.FormatInt(int64(v), 10), true
	case int8:
		return strconv.FormatInt(int64(v), 10), true
	case int16:
		return strconv.FormatInt(int64(v), 10), true
	case int32:
		return strconv.FormatInt(int64(v), 10), true
	case int64:
		return strconv.FormatInt(v, 10), true
	default:
		return "", false
	}
}

func firestoreSeedUnsignedInteger(value any) (string, bool) {
	switch v := value.(type) {
	case uint:
		return strconv.FormatUint(uint64(v), 10), true
	case uint8:
		return strconv.FormatUint(uint64(v), 10), true
	case uint16:
		return strconv.FormatUint(uint64(v), 10), true
	case uint32:
		return strconv.FormatUint(uint64(v), 10), true
	case uint64:
		return strconv.FormatUint(v, 10), true
	case uintptr:
		return strconv.FormatUint(uint64(v), 10), true
	default:
		return "", false
	}
}

func escapeFirestoreSeedKey(value string) string {
	const hex = "0123456789ABCDEF"

	var out strings.Builder

	out.Grow(len(value))

	for i := 0; i < len(value); i++ {
		c := value[i]

		if isFirestoreSeedUnreserved(c) {
			out.WriteByte(c)

			continue
		}

		out.WriteByte('%')
		out.WriteByte(hex[c>>4])
		out.WriteByte(hex[c&0x0f])
	}

	return out.String()
}

func isFirestoreSeedUnreserved(c byte) bool {
	return c == '-' || c == '_' || c == '~' ||
		(c >= '0' && c <= '9') ||
		(c >= 'A' && c <= 'Z') ||
		(c >= 'a' && c <= 'z')
}
