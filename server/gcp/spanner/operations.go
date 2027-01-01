package spanner

import (
	"net/http"
	"strings"

	"google.golang.org/api/googleapi"
	sp "google.golang.org/api/spanner/v1"

	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	spdriver "github.com/stackshy/cloudemu/v2/services/spanner/driver"
)

// Spanner Any type URL prefixes.
const (
	instanceTypePrefix = "type.googleapis.com/google.spanner.admin.instance.v1."
	databaseTypePrefix = "type.googleapis.com/google.spanner.admin.database.v1."

	sourceTypeBackup = "BACKUP"
	fieldName        = "name"
)

func typedAny(v any, typeURL string) googleapi.RawMessage {
	raw, err := gcprest.TypedAny(v, typeURL)
	if err != nil {
		return nil
	}

	return googleapi.RawMessage(raw)
}

// toWireOperation renders a finished operation with the typed metadata and
// response real Spanner returns for its kind.
func toWireOperation(op *spdriver.Operation) *sp.Operation {
	out := &sp.Operation{Name: op.Name, Done: op.Done}
	out.Metadata, out.Response = operationPayload(op)

	return out
}

func operationPayload(op *spdriver.Operation) (metadata, response googleapi.RawMessage) {
	switch op.Type {
	case spdriver.OpCreateInstance, spdriver.OpUpdateInstance:
		return instancePayload(op)
	case spdriver.OpCreateBackup, spdriver.OpCopyBackup:
		return backupPayload(op)
	case spdriver.OpUpdateDdl:
		return ddlMetadata(op), googleapi.RawMessage(gcprest.EmptyAny())
	default:
		return databasePayload(op)
	}
}

func instancePayload(op *spdriver.Operation) (metadata, response googleapi.RawMessage) {
	if op.Instance == nil {
		return nil, nil
	}

	inst := toWireInstance(op.Instance)
	start, end := formatTime(op.StartTime), formatTime(op.EndTime)

	if op.Type == spdriver.OpCreateInstance {
		metadata = typedAny(&sp.CreateInstanceMetadata{Instance: inst, StartTime: start, EndTime: end},
			instanceTypePrefix+"CreateInstanceMetadata")
	} else {
		metadata = typedAny(&sp.UpdateInstanceMetadata{Instance: inst, StartTime: start, EndTime: end},
			instanceTypePrefix+"UpdateInstanceMetadata")
	}

	return metadata, typedAny(inst, instanceTypePrefix+"Instance")
}

func progress(op *spdriver.Operation) *sp.OperationProgress {
	return &sp.OperationProgress{ProgressPercent: 100, StartTime: formatTime(op.StartTime), EndTime: formatTime(op.EndTime)}
}

func backupPayload(op *spdriver.Operation) (metadata, response googleapi.RawMessage) {
	if op.Backup == nil {
		return nil, nil
	}

	if op.Type == spdriver.OpCopyBackup {
		metadata = typedAny(&sp.CopyBackupMetadata{Name: op.TargetName, SourceBackup: op.SourceBackup, Progress: progress(op)},
			databaseTypePrefix+"CopyBackupMetadata")
	} else {
		metadata = typedAny(&sp.CreateBackupMetadata{Name: op.TargetName, Database: op.Backup.Database, Progress: progress(op)},
			databaseTypePrefix+"CreateBackupMetadata")
	}

	return metadata, typedAny(toWireBackup(op.Backup), databaseTypePrefix+"Backup")
}

func ddlMetadata(op *spdriver.Operation) googleapi.RawMessage {
	commits := make([]string, len(op.Statements))
	for i := range commits {
		commits[i] = formatTime(op.EndTime)
	}

	return typedAny(&sp.UpdateDatabaseDdlMetadata{
		Database: op.TargetName, Statements: op.Statements, CommitTimestamps: commits,
	}, databaseTypePrefix+"UpdateDatabaseDdlMetadata")
}

func databasePayload(op *spdriver.Operation) (metadata, response googleapi.RawMessage) {
	if op.Database == nil {
		return nil, nil
	}

	db := toWireDatabase(op.Database)

	switch op.Type {
	case spdriver.OpRestoreDatabase:
		meta := &sp.RestoreDatabaseMetadata{Name: op.TargetName, SourceType: sourceTypeBackup, Progress: progress(op)}
		if db.RestoreInfo != nil {
			meta.BackupInfo = db.RestoreInfo.BackupInfo
		}

		metadata = typedAny(meta, databaseTypePrefix+"RestoreDatabaseMetadata")
	case spdriver.OpUpdateDatabase:
		metadata = typedAny(&sp.UpdateDatabaseMetadata{
			Request: &sp.UpdateDatabaseRequest{
				Database:   &sp.Database{Name: db.Name, EnableDropProtection: db.EnableDropProtection},
				UpdateMask: wireFieldMask(op.UpdateMask),
			},
			Progress: progress(op),
		}, databaseTypePrefix+"UpdateDatabaseMetadata")
	default:
		metadata = typedAny(&sp.CreateDatabaseMetadata{Database: op.TargetName},
			databaseTypePrefix+"CreateDatabaseMetadata")
	}

	return metadata, typedAny(db, databaseTypePrefix+"Database")
}

// wireFieldMask renders proto field paths as a proto3 JSON FieldMask, whose
// paths are lowerCamelCase. protojson rejects snake_case.
func wireFieldMask(paths []string) string {
	out := make([]string, len(paths))

	for i, path := range paths {
		words := strings.Split(path, "_")
		for j := 1; j < len(words); j++ {
			if words[j] != "" {
				words[j] = strings.ToUpper(words[j][:1]) + words[j][1:]
			}
		}

		out[i] = strings.Join(words, "")
	}

	return strings.Join(out, ",")
}

// serveOperation resolves a long-running operation poll. The operation resource
// name is the request path without the /v1/ version prefix.
func (h *Handler) serveOperation(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	op, err := h.db.GetOperation(r.Context(), strings.TrimPrefix(r.URL.Path, "/v1/"))
	if err != nil {
		writeErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toWireOperation(op))
}

// listOperations serves an operations collection. parent is the resource whose
// operations are asked for and keep narrows them to the collection's kind.
func (h *Handler) listOperations(w http.ResponseWriter, r *http.Request, parent string, keep func(*spdriver.Operation) bool) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	all, err := h.db.ListOperations(r.Context(), parent)
	if err != nil {
		writeErr(w, err)
		return
	}

	filter, ok := parseFilter(w, r, fieldName, "done", "error", "metadata", "response")
	if !ok {
		return
	}

	ops := make([]spdriver.Operation, 0, len(all))

	for i := range all {
		if keep(&all[i]) && filter.Match(toWireOperation(&all[i])) {
			ops = append(ops, all[i])
		}
	}

	// Newest first.
	page, next, ok := paginate(w, r, ops, func(op spdriver.Operation) string {
		return pagination.IntPosition(^int64(op.Seq)) //nolint:gosec // a counter, far below the limit
	})
	if !ok {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, &sp.ListOperationsResponse{Operations: mapWire(page, toWireOperation), NextPageToken: next})
}

// listPartitionOperations answers an existing instance with an empty list:
// instance partitions are not emulated, so there are no operations on them.
func (h *Handler) listPartitionOperations(w http.ResponseWriter, r *http.Request, instance string) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	if _, err := h.db.GetInstance(r.Context(), instance); err != nil {
		writeErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, &sp.ListInstancePartitionOperationsResponse{})
}

// ownOperations keeps the operations on parent itself, not on its children.
func ownOperations(parent string) func(*spdriver.Operation) bool {
	return func(op *spdriver.Operation) bool { return op.TargetName == parent }
}

// childOperations keeps the operations on resources in one collection of parent.
func childOperations(parent, collection string) func(*spdriver.Operation) bool {
	return func(op *spdriver.Operation) bool { return strings.HasPrefix(op.TargetName, parent+"/"+collection+"/") }
}
