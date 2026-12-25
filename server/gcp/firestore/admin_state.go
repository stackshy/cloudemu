package firestore

import (
	"encoding/json"
	"time"

	fsprovider "github.com/stackshy/cloudemu/v2/providers/gcp/firestore"
)

// adminStateHolder is implemented by a backing store that saves the admin
// records in its snapshots.
type adminStateHolder interface {
	RegisterAdminState(s fsprovider.AdminState)
}

type adminSnapshot struct {
	Databases []databaseState `json:"databases,omitempty"`
	Indexes   []indexState    `json:"indexes,omitempty"`
	Fields    []fieldState    `json:"fields,omitempty"`
}

type databaseState struct {
	Project             string    `json:"project"`
	DatabaseID          string    `json:"databaseId"`
	LocationID          string    `json:"locationId,omitempty"`
	Type                string    `json:"type"`
	ConcurrencyMode     string    `json:"concurrencyMode"`
	AppEngineMode       string    `json:"appEngineMode"`
	PointInTimeRecovery string    `json:"pointInTimeRecovery"`
	DeleteProtection    string    `json:"deleteProtection"`
	UID                 string    `json:"uid"`
	Etag                string    `json:"etag"`
	CreateTime          time.Time `json:"createTime"`
	UpdateTime          time.Time `json:"updateTime"`
	RealtimeUpdates     string    `json:"realtimeUpdates,omitempty"`
	FirestoreAccess     string    `json:"firestoreAccess,omitempty"`
	MongodbDataAccess   string    `json:"mongodbDataAccess,omitempty"`
}

type indexFieldState struct {
	FieldPath   string `json:"fieldPath"`
	Order       string `json:"order,omitempty"`
	ArrayConfig string `json:"arrayConfig,omitempty"`
}

type indexState struct {
	Project    string            `json:"project"`
	Database   string            `json:"database"`
	CollGroup  string            `json:"collectionGroup"`
	IndexID    string            `json:"indexId"`
	QueryScope string            `json:"queryScope"`
	APIScope   string            `json:"apiScope"`
	Fields     []indexFieldState `json:"fields,omitempty"`
}

type fieldIndexState struct {
	QueryScope string            `json:"queryScope"`
	Fields     []indexFieldState `json:"fields,omitempty"`
}

type fieldState struct {
	Project        string            `json:"project"`
	Database       string            `json:"database"`
	CollGroup      string            `json:"collectionGroup"`
	FieldPath      string            `json:"fieldPath"`
	HasIndexConfig bool              `json:"hasIndexConfig,omitempty"`
	Indexes        []fieldIndexState `json:"indexes,omitempty"`
	TTLEnabled     bool              `json:"ttlEnabled,omitempty"`
}

func indexFieldStates(in []indexFieldRec) []indexFieldState {
	out := make([]indexFieldState, len(in))
	for i, f := range in {
		out[i] = indexFieldState{f.fieldPath, f.order, f.arrayConfig}
	}

	return out
}

func indexFieldRecs(in []indexFieldState) []indexFieldRec {
	out := make([]indexFieldRec, len(in))
	for i, f := range in {
		out[i] = indexFieldRec{f.FieldPath, f.Order, f.ArrayConfig}
	}

	return out
}

// ExportState serializes the database, index and field records.
func (h *AdminHandler) ExportState() (json.RawMessage, error) {
	var snap adminSnapshot

	databases := h.databases.All()
	for key := range databases {
		r := databases[key]
		snap.Databases = append(snap.Databases, databaseState{
			r.project, r.databaseID, r.locationID, r.dbType, r.concurrencyMode, r.appEngineMode,
			r.pointInTimeRecovery, r.deleteProtection, r.uid, r.etag, r.createTime, r.updateTime,
			r.realtimeUpdates, r.firestoreAccess, r.mongodbDataAccess,
		})
	}

	for _, r := range h.indexes.All() {
		snap.Indexes = append(snap.Indexes, indexState{
			r.project, r.database, r.collGroup, r.indexID, r.queryScope, r.apiScope, indexFieldStates(r.fields),
		})
	}

	for _, r := range h.fields.All() {
		indexes := make([]fieldIndexState, len(r.indexes))
		for i, ix := range r.indexes {
			indexes[i] = fieldIndexState{ix.queryScope, indexFieldStates(ix.fields)}
		}

		snap.Fields = append(snap.Fields, fieldState{
			r.project, r.database, r.collGroup, r.fieldPath, r.hasIndexConfig, indexes, r.ttlEnabled,
		})
	}

	return json.Marshal(snap)
}

// ImportState restores records written by ExportState.
func (h *AdminHandler) ImportState(data json.RawMessage) error {
	var snap adminSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return err
	}

	for i := range snap.Databases {
		s := &snap.Databases[i]
		h.databases.Set(dbKey(s.Project, s.DatabaseID), dbRecord{
			s.Project, s.DatabaseID, s.LocationID, s.Type, s.ConcurrencyMode, s.AppEngineMode,
			s.PointInTimeRecovery, s.DeleteProtection, s.UID, s.Etag, s.CreateTime, s.UpdateTime,
			s.RealtimeUpdates, s.FirestoreAccess, s.MongodbDataAccess,
		})
	}

	for i := range snap.Indexes {
		s := &snap.Indexes[i]
		h.indexes.Set(indexKey(s.Project, s.Database, s.CollGroup, s.IndexID), indexRecord{
			s.Project, s.Database, s.CollGroup, s.IndexID, s.QueryScope, s.APIScope, indexFieldRecs(s.Fields),
		})
	}

	for i := range snap.Fields {
		h.importField(&snap.Fields[i])
	}

	return nil
}

func (h *AdminHandler) importField(s *fieldState) {
	indexes := make([]fieldIndexRec, len(s.Indexes))
	for i, ix := range s.Indexes {
		indexes[i] = fieldIndexRec{ix.QueryScope, indexFieldRecs(ix.Fields)}
	}

	h.fields.Set(fieldKey(s.Project, s.Database, s.CollGroup, s.FieldPath), fieldRecord{
		s.Project, s.Database, s.CollGroup, s.FieldPath, s.HasIndexConfig, indexes, s.TTLEnabled,
	})
}
