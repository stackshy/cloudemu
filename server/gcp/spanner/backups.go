package spanner

import (
	"context"
	"net/http"
	"time"

	sp "google.golang.org/api/spanner/v1"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpiam"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	spdriver "github.com/stackshy/cloudemu/v2/services/spanner/driver"
)

// Path-tail lengths after ".../instances/{i}/backups".
const (
	restBackupItem = 1 // {b}
	restBackupOps  = 2 // {b}/operations
	restBackupOp   = 3 // {b}/operations/{op}
)

func backupName(instance, id string) string { return instance + "/" + segBackups + "/" + id }

func toWireBackup(in *spdriver.Backup) *sp.Backup {
	return &sp.Backup{
		Name:            in.Name,
		Database:        in.Database,
		DatabaseDialect: in.DatabaseDialect,
		State:           in.State,
		CreateTime:      formatTime(in.CreateTime),
		VersionTime:     formatTime(in.VersionTime),
		ExpireTime:      formatTime(in.ExpireTime),
		MaxExpireTime:   formatTime(in.MaxExpireTime),
		EncryptionInfo:  firstEncryption(in.KMSKeyName, in.KMSKeyNames),
	}
}

func firstEncryption(key string, keys []string) *sp.EncryptionInfo {
	if info := encryptionInfo(key, keys); len(info) > 0 {
		return info[0]
	}

	return nil
}

// parseTime reads an optional RFC 3339 request field.
func parseTime(w http.ResponseWriter, field, value string) (time.Time, bool) {
	if value == "" {
		return time.Time{}, true
	}

	t, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "invalid "+field+": "+value))
		return time.Time{}, false
	}

	return t, true
}

// serveBackups routes backup requests. rest is the path tail after
// ".../instances/{i}/backups".
func (h *Handler) serveBackups(w http.ResponseWriter, r *http.Request, instance string, rest []string) {
	switch {
	case len(rest) == 0:
		h.serveBackupCollection(w, r, instance)
	case len(rest) == restBackupItem:
		h.serveBackupItem(w, r, backupName(instance, rest[0]))
	case len(rest) == restBackupOps && rest[1] == segOperations:
		parent := backupName(instance, rest[0])
		h.listOperations(w, r, parent, ownOperations(parent))
	case len(rest) == restBackupOp && rest[1] == segOperations:
		h.serveOperation(w, r)
	default:
		writeUnrecognized(w)
	}
}

func (h *Handler) serveBackupCollection(w http.ResponseWriter, r *http.Request, instance string) {
	switch r.Method {
	case http.MethodPost:
		h.createBackup(w, r, instance)
	case http.MethodGet:
		h.listBackups(w, r, instance)
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *Handler) createBackup(w http.ResponseWriter, r *http.Request, instance string) {
	var body sp.Backup
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	expire, ok := parseTime(w, "expireTime", body.ExpireTime)
	if !ok {
		return
	}

	version, ok := parseTime(w, "versionTime", body.VersionTime)
	if !ok {
		return
	}

	_, op, err := h.db.CreateBackup(r.Context(), &spdriver.CreateBackupConfig{
		Name:        backupName(instance, r.URL.Query().Get("backupId")),
		Database:    body.Database,
		ExpireTime:  expire,
		VersionTime: version,
	})
	writeOperation(w, op, err)
}

func (h *Handler) copyBackup(w http.ResponseWriter, r *http.Request, instance string) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w)
		return
	}

	var body sp.CopyBackupRequest
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	expire, ok := parseTime(w, "expireTime", body.ExpireTime)
	if !ok {
		return
	}

	_, op, err := h.db.CopyBackup(r.Context(), spdriver.CopyBackupConfig{
		Name: backupName(instance, body.BackupId), SourceBackup: body.SourceBackup, ExpireTime: expire,
	})
	writeOperation(w, op, err)
}

func (h *Handler) listBackups(w http.ResponseWriter, r *http.Request, instance string) {
	all, err := h.db.ListBackups(r.Context(), instance)
	if err != nil {
		writeErr(w, err)
		return
	}

	filter, ok := parseFilter(w, r, fieldName, "database", "state",
		"create_time", "expire_time", "version_time", "size_bytes", "backup_schedules")
	if !ok {
		return
	}

	backups := make([]*sp.Backup, 0, len(all))

	for i := range all {
		if b := toWireBackup(&all[i]); filter.Match(b) {
			backups = append(backups, b)
		}
	}

	page, next, ok := paginate(w, r, backups, func(b *sp.Backup) string { return b.Name })
	if !ok {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, &sp.ListBackupsResponse{Backups: page, NextPageToken: next})
}

func (h *Handler) serveBackupItem(w http.ResponseWriter, r *http.Request, name string) {
	h.serveItem(w, r, name, itemOps{
		lookup: func(ctx context.Context, resource string) error {
			_, err := h.db.GetBackup(ctx, resource)
			return err
		},
		get: h.getBackup, patch: h.patchBackup, remove: h.deleteBackup,
	})
}

func (h *Handler) getBackup(w http.ResponseWriter, r *http.Request, name string) {
	b, err := h.db.GetBackup(r.Context(), name)
	if err != nil {
		writeErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toWireBackup(b))
}

func (h *Handler) patchBackup(w http.ResponseWriter, r *http.Request, name string) {
	var body sp.Backup
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	mask := normalizeMask(r.URL.Query().Get("updateMask"))
	if len(mask) != 1 || mask[0] != "expiretime" {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "updateMask must be expire_time"))
		return
	}

	expire, ok := parseTime(w, "expireTime", body.ExpireTime)
	if !ok {
		return
	}

	b, err := h.db.UpdateBackupExpireTime(r.Context(), name, expire)
	if err != nil {
		writeErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toWireBackup(b))
}

func (h *Handler) deleteBackup(w http.ResponseWriter, r *http.Request, name string) {
	if err := h.db.DeleteBackup(r.Context(), name); err != nil {
		writeErr(w, err)
		return
	}

	gcpiam.DeletePolicies(r.Context(), h.iam, name)

	gcprest.WriteJSON(w, http.StatusOK, struct{}{})
}
