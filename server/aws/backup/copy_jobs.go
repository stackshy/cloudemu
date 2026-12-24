package backup

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/backup/driver"
)

func (h *Handler) startCopyJob(w http.ResponseWriter, r *http.Request, _ params) {
	var req struct {
		RecoveryPointArn          string         `json:"RecoveryPointArn"`
		SourceBackupVaultName     string         `json:"SourceBackupVaultName"`
		DestinationBackupVaultArn string         `json:"DestinationBackupVaultArn"`
		IamRoleArn                string         `json:"IamRoleArn"`
		IdempotencyToken          string         `json:"IdempotencyToken"`
		Lifecycle                 *lifecycleJSON `json:"Lifecycle"`
	}

	if !decodeBody(w, r, &req) {
		return
	}

	j, err := h.backup.StartCopyJob(r.Context(), &driver.StartCopyJobInput{
		RecoveryPointArn:          req.RecoveryPointArn,
		SourceBackupVaultName:     req.SourceBackupVaultName,
		DestinationBackupVaultArn: req.DestinationBackupVaultArn,
		IamRoleArn:                req.IamRoleArn,
		IdempotencyToken:          req.IdempotencyToken,
		Lifecycle:                 fromLifecycle(req.Lifecycle),
	})
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, map[string]any{fieldCopyJobID: j.CopyJobID, fieldCreationDate: epochSeconds(j.CreationDate), fieldIsParent: false})
}

func copyJobBody(j *driver.CopyJob) map[string]any {
	body := map[string]any{
		fieldAccountID:              accountOf(j.SourceBackupVaultArn),
		fieldCopyJobID:              j.CopyJobID,
		"SourceBackupVaultArn":      j.SourceBackupVaultArn,
		"SourceRecoveryPointArn":    j.SourceRecoveryPointArn,
		"DestinationBackupVaultArn": j.DestinationBackupVaultArn,
		"DestinationVaultType":      vaultTypeBackup,
		fieldResourceArn:            j.ResourceArn,
		fieldResourceType:           j.ResourceType,
		fieldIamRoleArn:             j.IamRoleArn,
		fieldBackupSizeInBytes:      j.BackupSizeInBytes,
		fieldState:                  j.State,
		fieldIsParent:               false,
		fieldCreationDate:           epochSeconds(j.CreationDate),
	}

	putString(body, "DestinationRecoveryPointArn", j.DestinationRecoveryPointArn)
	putString(body, "ResourceName", j.ResourceName)
	putString(body, "StatusMessage", j.StatusMessage)
	putTime(body, "CompletionDate", j.CompletionDate)
	putLifecycle(body, "DestinationRecoveryPointLifecycle", j.DestinationLifecycle)

	if j.State == driver.StateCompleted {
		body["MessageCategory"] = categorySuccess
	}

	return body
}

func (h *Handler) describeCopyJob(w http.ResponseWriter, r *http.Request, p params) {
	j, err := h.backup.DescribeCopyJob(r.Context(), p[0])
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, map[string]any{"CopyJob": copyJobBody(j)})
}

func (h *Handler) listCopyJobs(w http.ResponseWriter, r *http.Request, _ params) {
	f, ok := jobFilter(w, r, "state")
	if !ok {
		return
	}

	serveList(w, r, keyMaxResults, keyNextToken, func(page driver.Page) (map[string]any, string, error) {
		jobs, next, err := h.backup.ListCopyJobs(r.Context(), f, page)

		return wireList("CopyJobs", jobs, copyJobBody), next, err
	})
}
