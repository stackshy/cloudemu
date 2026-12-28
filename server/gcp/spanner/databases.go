package spanner

import (
	"context"
	"net/http"
	"strings"

	sp "google.golang.org/api/spanner/v1"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpiam"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	spdriver "github.com/stackshy/cloudemu/v2/services/spanner/driver"
)

func toWireDatabase(in *spdriver.Database) *sp.Database {
	out := &sp.Database{
		Name:                   in.Name,
		State:                  in.State,
		DatabaseDialect:        in.DatabaseDialect,
		VersionRetentionPeriod: in.VersionRetentionPeriod,
		EnableDropProtection:   in.EnableDropProtection,
		CreateTime:             formatTime(in.CreateTime),
		DefaultLeader:          in.DefaultLeader,
		EarliestVersionTime:    formatTime(in.EarliestVersionTime),
		EncryptionInfo:         encryptionInfo(in.KMSKeyName, in.KMSKeyNames),
	}

	if in.KMSKeyName != "" || len(in.KMSKeyNames) > 0 {
		out.EncryptionConfig = &sp.EncryptionConfig{KmsKeyName: in.KMSKeyName, KmsKeyNames: in.KMSKeyNames}
	}

	if info := in.RestoreInfo; info != nil {
		out.RestoreInfo = &sp.RestoreInfo{SourceType: sourceTypeBackup, BackupInfo: &sp.BackupInfo{
			Backup:         info.Backup,
			SourceDatabase: info.SourceDatabase,
			VersionTime:    formatTime(info.VersionTime),
			CreateTime:     formatTime(info.CreateTime),
		}}
	}

	return out
}

// encryptionInfo reports customer managed keys. Real Spanner leaves it empty for
// Google default encryption.
func encryptionInfo(key string, keys []string) []*sp.EncryptionInfo {
	if key != "" {
		keys = append([]string{key}, keys...)
	}

	out := make([]*sp.EncryptionInfo, 0, len(keys))
	for _, k := range keys {
		out = append(out, &sp.EncryptionInfo{
			EncryptionType: "CUSTOMER_MANAGED_ENCRYPTION", KmsKeyVersion: k + "/cryptoKeyVersions/1",
		})
	}

	return out
}

// Path-tail lengths after ".../instances/{i}/databases".
const (
	restDatabaseItem = 1 // {d}
	restDatabaseSub  = 2 // {d}/{ddl|operations|databaseRoles}
	restDatabaseOp   = 3 // {d}/operations/{op}
	idxRestSub       = 1 // rest[1] is the sub-segment
)

// serveDatabases routes database, DDL, role and database-operation requests.
// rest is the path tail after ".../instances/{i}/databases".
func (h *Handler) serveDatabases(w http.ResponseWriter, r *http.Request, instance string, rest []string) {
	switch {
	case len(rest) == 0:
		h.serveDatabaseCollection(w, r, instance)
	case len(rest) == restDatabaseItem:
		h.serveDatabaseItem(w, r, databaseName(instance, rest[0]))
	case len(rest) == restDatabaseSub:
		h.serveDatabaseSub(w, r, databaseName(instance, rest[0]), rest[idxRestSub])
	case len(rest) == restDatabaseOp && rest[idxRestSub] == segOperations:
		h.serveOperation(w, r)
	case rest[idxRestSub] == segSessions:
		writeDataPlane(w)
	default:
		writeUnrecognized(w)
	}
}

func (h *Handler) serveDatabaseSub(w http.ResponseWriter, r *http.Request, name, sub string) {
	switch {
	case sub == segDdl:
		h.serveDatabaseDdl(w, r, name)
	case sub == segOperations:
		h.listOperations(w, r, name, ownOperations(name))
	case sub == segRoles:
		h.listDatabaseRoles(w, r, name)
	case sub == segSessions || strings.HasPrefix(sub, segSessions+":"):
		writeDataPlane(w)
	default:
		writeUnrecognized(w)
	}
}

func (h *Handler) listDatabaseRoles(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	roles, err := h.db.ListDatabaseRoles(r.Context(), name)
	if err != nil {
		writeErr(w, err)
		return
	}

	page, next, ok := paginate(w, r, roles, func(role string) string { return role })
	if !ok {
		return
	}

	out := make([]*sp.DatabaseRole, 0, len(page))
	for _, role := range page {
		out = append(out, &sp.DatabaseRole{Name: name + "/" + segRoles + "/" + role})
	}

	gcprest.WriteJSON(w, http.StatusOK, &sp.ListDatabaseRolesResponse{DatabaseRoles: out, NextPageToken: next})
}

func (h *Handler) restoreDatabase(w http.ResponseWriter, r *http.Request, instance string) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w)
		return
	}

	var body sp.RestoreDatabaseRequest
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	if body.DatabaseId == "" {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "databaseId is required"))
		return
	}

	_, op, err := h.db.RestoreDatabase(r.Context(), databaseName(instance, body.DatabaseId), body.Backup)
	writeOperation(w, op, err)
}

func databaseName(instance, id string) string {
	return instance + "/databases/" + id
}

func (h *Handler) serveDatabaseCollection(w http.ResponseWriter, r *http.Request, instance string) {
	switch r.Method {
	case http.MethodPost:
		h.createDatabase(w, r, instance)
	case http.MethodGet:
		h.listDatabases(w, r, instance)
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *Handler) createDatabase(w http.ResponseWriter, r *http.Request, instance string) {
	var body sp.CreateDatabaseRequest
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	dbID := databaseIDFromStatement(body.CreateStatement)
	if dbID == "" {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "createStatement must be of the form CREATE DATABASE `name`"))

		return
	}

	cfg := spdriver.CreateDatabaseConfig{
		Parent:          instance,
		Name:            databaseName(instance, dbID),
		DatabaseDialect: body.DatabaseDialect,
		ExtraStatements: body.ExtraStatements,
	}
	if enc := body.EncryptionConfig; enc != nil {
		cfg.KMSKeyName, cfg.KMSKeyNames = enc.KmsKeyName, enc.KmsKeyNames
	}

	_, op, err := h.db.CreateDatabase(r.Context(), cfg)
	writeOperation(w, op, err)
}

func (h *Handler) listDatabases(w http.ResponseWriter, r *http.Request, instance string) {
	dbs, err := h.db.ListDatabases(r.Context(), instance)
	if err != nil {
		writeErr(w, err)
		return
	}

	page, next, ok := paginate(w, r, mapWire(dbs, toWireDatabase), func(d *sp.Database) string { return d.Name })
	if !ok {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, &sp.ListDatabasesResponse{Databases: page, NextPageToken: next})
}

func (h *Handler) serveDatabaseItem(w http.ResponseWriter, r *http.Request, name string) {
	h.serveItem(w, r, name, itemOps{
		lookup: func(ctx context.Context, resource string) error {
			_, err := h.db.GetDatabase(ctx, resource)
			return err
		},
		get: h.getDatabase, patch: h.patchDatabase, remove: h.dropDatabase,
	})
}

func (h *Handler) getDatabase(w http.ResponseWriter, r *http.Request, name string) {
	db, err := h.db.GetDatabase(r.Context(), name)
	if err != nil {
		writeErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toWireDatabase(db))
}

func (h *Handler) patchDatabase(w http.ResponseWriter, r *http.Request, name string) {
	var body sp.Database
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	_, op, err := h.db.UpdateDatabase(r.Context(), name, spdriver.UpdateDatabaseConfig{
		EnableDropProtection: body.EnableDropProtection,
		FieldMask:            normalizeMask(r.URL.Query().Get("updateMask")),
	})
	writeOperation(w, op, err)
}

func (h *Handler) dropDatabase(w http.ResponseWriter, r *http.Request, name string) {
	if err := h.db.DropDatabase(r.Context(), name); err != nil {
		writeErr(w, err)
		return
	}

	gcpiam.DeletePolicies(r.Context(), h.iam, name)

	gcprest.WriteJSON(w, http.StatusOK, struct{}{})
}

func (h *Handler) serveDatabaseDdl(w http.ResponseWriter, r *http.Request, name string) {
	switch r.Method {
	case http.MethodGet:
		h.getDatabaseDdl(w, r, name)
	case http.MethodPatch:
		h.updateDatabaseDdl(w, r, name)
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *Handler) getDatabaseDdl(w http.ResponseWriter, r *http.Request, name string) {
	stmts, err := h.db.GetDatabaseDdl(r.Context(), name)
	if err != nil {
		writeErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, &sp.GetDatabaseDdlResponse{Statements: stmts})
}

func (h *Handler) updateDatabaseDdl(w http.ResponseWriter, r *http.Request, name string) {
	var body sp.UpdateDatabaseDdlRequest
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	_, op, err := h.db.ApplyDatabaseDdl(r.Context(), name, spdriver.UpdateDdlConfig{
		Statements: body.Statements, OperationID: body.OperationId,
	})
	writeOperation(w, op, err)
}

// databaseIDFromStatement extracts the database id from a
// "CREATE DATABASE `name`" statement, tolerating GoogleSQL backticks and
// PostgreSQL double quotes. It returns "" when the statement is not a recognized
// CREATE DATABASE.
func databaseIDFromStatement(stmt string) string {
	fields := strings.Fields(stmt)

	const wantPrefix = 3 // CREATE DATABASE <name>
	if len(fields) < wantPrefix {
		return ""
	}

	if !strings.EqualFold(fields[0], "create") || !strings.EqualFold(fields[1], "database") {
		return ""
	}

	// A hyphenated id has to be quoted.
	id := strings.Trim(fields[2], "`\"")
	if strings.Contains(id, "-") && id == fields[2] {
		return ""
	}

	return id
}
