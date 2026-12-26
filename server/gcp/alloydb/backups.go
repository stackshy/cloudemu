package alloydb

import (
	"net/http"

	alloydb "google.golang.org/api/alloydb/v1"

	"github.com/stackshy/cloudemu/v2/server/gcp/lro"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

const defaultBackupType = "ON_DEMAND"

func (h *Handler) serveBackups(w http.ResponseWriter, r *http.Request, p *alloyPath) {
	if p.backupID == "" {
		switch r.Method {
		case http.MethodPost:
			h.createBackup(w, r, p)
		case http.MethodGet:
			h.listBackups(w, r, p)
		default:
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", r.Method)
		}

		return
	}

	switch r.Method {
	case http.MethodGet:
		h.getBackup(w, r, p)
	case http.MethodPatch:
		h.patchBackup(w, r, p)
	case http.MethodDelete:
		h.deleteBackup(w, r, p)
	default:
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", r.Method)
	}
}

func (h *Handler) createBackup(w http.ResponseWriter, r *http.Request, p *alloyPath) {
	var body alloydb.Backup
	if !decodeJSON(w, r, &body) {
		return
	}

	snap, err := h.db.CreateClusterSnapshot(r.Context(), rdsdriver.ClusterSnapshotConfig{
		ID:          r.URL.Query().Get("backupId"),
		ClusterID:   lastSegment(body.ClusterName),
		Tags:        body.Labels,
		Description: body.Description,
		DisplayName: body.DisplayName,
	})
	if err != nil {
		writeCErr(w, err)
		return
	}

	p.backupID = snap.ID // the operation targets the created backup
	writeJSON(w, http.StatusOK, h.doneOperation(p, "create-backup", backupTypeURL, toWireBackup(snap, defaultBackupType)))
}

func (h *Handler) listBackups(w http.ResponseWriter, r *http.Request, _ *alloyPath) {
	snaps, err := h.db.DescribeClusterSnapshots(r.Context(), nil, "")
	if err != nil {
		writeCErr(w, err)
		return
	}

	out := &alloydb.ListBackupsResponse{Backups: make([]*alloydb.Backup, 0, len(snaps))}
	for i := range snaps {
		out.Backups = append(out.Backups, toWireBackup(&snaps[i], defaultBackupType))
	}

	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) getBackup(w http.ResponseWriter, r *http.Request, p *alloyPath) {
	snaps, err := h.db.DescribeClusterSnapshots(r.Context(), []string{p.backupID}, "")
	if err != nil {
		writeCErr(w, err)
		return
	}

	if len(snaps) == 0 {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "backup "+p.backupID+" not found")
		return
	}

	writeJSON(w, http.StatusOK, toWireBackup(&snaps[0], defaultBackupType))
}

func (h *Handler) patchBackup(w http.ResponseWriter, r *http.Request, p *alloyPath) {
	adb, ok := h.alloyCap()
	if !ok {
		writeError(w, http.StatusNotImplemented, "UNIMPLEMENTED", "AlloyDB capability not wired")
		return
	}

	var body alloydb.Backup
	if !decodeJSON(w, r, &body) {
		return
	}

	mask := r.URL.Query().Get("updateMask")

	snap, err := adb.UpdateAlloyDBBackup(r.Context(), p.backupID, rdsdriver.AlloyDBBackupUpdate{
		Description: maskedString(mask, "description", body.Description),
		DisplayName: maskedString(mask, "displayName", body.DisplayName),
		Tags:        maskedMap(mask, "labels", body.Labels),
	})
	if err != nil {
		writeCErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, h.doneOperation(p, "update-backup", backupTypeURL, toWireBackup(snap, defaultBackupType)))
}

func (h *Handler) deleteBackup(w http.ResponseWriter, r *http.Request, p *alloyPath) {
	if err := h.db.DeleteClusterSnapshot(r.Context(), p.backupID); err != nil {
		writeCErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, h.doneOperation(p, "delete-backup", "", nil))
}

func (h *Handler) serveOperation(w http.ResponseWriter, r *http.Request, p *alloyPath) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", r.Method)
		return
	}

	name := "projects/" + p.project + "/locations/" + p.location + "/operations/" + p.operationID
	lro.ServeGet(w, h.registry(), name)
}
